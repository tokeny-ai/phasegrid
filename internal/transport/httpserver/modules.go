package httpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"sync"
	"time"
)

// Feature module extension points (D09 §2.1-3).
//
// Each module adds ONE file to this package whose init() registers its routes and background jobs:
//
//	func init() {
//		RegisterModule(func(s *Server) {
//			s.handle("GET /api/v1/projects/{projectId}/attachments", s.requireAuth("task:read", s.handleListAttachments))
//		})
//		RegisterBackgroundJob("notify.reminder_scan", 15*time.Minute, func(ctx context.Context, s *Server) error {
//			return scanReminders(ctx, s.deps.DB, s.deps.Events)
//		})
//	}
//
// Module funcs run inside New() after the core routes, in registration order (Go runs init() of a
// package's files in file-name order). They must only bind routes and subscribe to s.deps.Events: some
// tests build a Server with a partial Deps, so handlers dereference dependencies at request time.

var (
	moduleRegistry []func(s *Server)

	jobRegistryMu sync.Mutex
	jobRegistry   []BackgroundJob
)

// RegisterModule adds a route/subscription registrar invoked once per Server in New(). Call from init().
func RegisterModule(register func(s *Server)) {
	moduleRegistry = append(moduleRegistry, register)
}

// BackgroundJob is a periodic task run by exactly one PhaseGrid instance at a time.
type BackgroundJob struct {
	Name     string
	Interval time.Duration
	Run      func(ctx context.Context, s *Server) error
}

// RegisterBackgroundJob adds a periodic job (call from init()). Names must be unique; the job runs once
// right after StartBackground and then every interval while this instance holds its lease.
func RegisterBackgroundJob(name string, interval time.Duration, run func(ctx context.Context, s *Server) error) {
	if name == "" || interval <= 0 || run == nil {
		panic("httpserver: background job requires a name, positive interval and run func")
	}
	jobRegistryMu.Lock()
	defer jobRegistryMu.Unlock()
	for _, j := range jobRegistry {
		if j.Name == name {
			panic("httpserver: duplicate background job " + name)
		}
	}
	jobRegistry = append(jobRegistry, BackgroundJob{Name: name, Interval: interval, Run: run})
}

// handle binds a route on the server mux (thin helper so module files read like core registrations).
func (s *Server) handle(pattern string, h http.HandlerFunc) {
	s.mux.HandleFunc(pattern, h)
}

// Deps returns the dependencies the server was built with (DB, Events and services for module code).
func (s *Server) Deps() Deps { return s.deps }

// StartBackground starts every registered background job; cmd/phasegrid/main.go calls it once. Jobs
// stop when ctx is cancelled, releasing their leases so another instance can take over immediately.
func (s *Server) StartBackground(ctx context.Context) {
	s.bgOnce.Do(func() {
		jobRegistryMu.Lock()
		jobs := append([]BackgroundJob(nil), jobRegistry...)
		jobRegistryMu.Unlock()
		s.startJobs(ctx, jobs, newLeaseHolderID())
	})
}

func newLeaseHolderID() string {
	host, _ := os.Hostname()
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s:%d:%s", host, os.Getpid(), hex.EncodeToString(b[:]))
}

func (s *Server) startJobs(ctx context.Context, jobs []BackgroundJob, holder string) {
	if len(jobs) == 0 {
		return
	}
	if s.deps.DB == nil {
		log.Printf("phasegrid: %d background jobs not started: Deps.DB is nil", len(jobs))
		return
	}
	for _, job := range jobs {
		go s.runJobLoop(ctx, job, holder)
	}
}

func (s *Server) runJobLoop(ctx context.Context, job BackgroundJob, holder string) {
	ticker := time.NewTicker(job.Interval)
	defer ticker.Stop()
	defer func() {
		// Use a fresh context: ctx is already cancelled during shutdown.
		relCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.deps.DB.ReleaseLease(relCtx, jobLeaseName(job.Name), holder)
	}()
	for {
		s.runJobOnce(ctx, job, holder)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func jobLeaseName(name string) string { return "job:" + name }

// runJobOnce claims (or renews) the job lease and runs the job if this instance holds it. The lease
// lasts two intervals and is renewed on every tick, so the current holder keeps the job across runs
// and a crashed holder is replaced within two intervals. It reports whether the job ran.
func (s *Server) runJobOnce(ctx context.Context, job BackgroundJob, holder string) bool {
	ok, err := s.deps.DB.TryAcquireLease(ctx, jobLeaseName(job.Name), holder, 2*job.Interval)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("phasegrid: background job %s lease error: %v", job.Name, err)
		}
		return false
	}
	if !ok {
		return false
	}
	runCtx, cancel := context.WithTimeout(ctx, job.Interval)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			log.Printf("phasegrid: background job %s panic: %v\n%s", job.Name, p, debug.Stack())
		}
	}()
	if err := job.Run(runCtx, s); err != nil && ctx.Err() == nil {
		log.Printf("phasegrid: background job %s failed: %v", job.Name, err)
	}
	return true
}
