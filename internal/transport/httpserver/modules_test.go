package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
)

func TestRegisteredModuleRoutesAreServedWithDeps(t *testing.T) {
	saved := moduleRegistry
	t.Cleanup(func() { moduleRegistry = saved })

	bus := events.NewBus()
	var sawBus atomic.Bool
	RegisterModule(func(s *Server) {
		sawBus.Store(s.deps.Events == bus)
		s.handle("GET /api/v1/test-module/ping", func(w http.ResponseWriter, r *http.Request) {
			errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"pong": true})
		})
	})
	srv := New(Deps{Governance: governance.NewService(governance.ServiceConfig{Mode: "local"}), Events: bus})
	if !sawBus.Load() {
		t.Fatal("module registrar must receive the server deps")
	}

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/test-module/ping", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("module route not served: %d %s", rr.Code, rr.Body.String())
	}
	// Core routes still win over the SPA fallback and modules do not shadow them.
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("core route broken by module registration: %d", rr.Code)
	}
}

func TestBackgroundJobRunsOnLeaseHolderOnly(t *testing.T) {
	bundle, err := db.Open(context.Background(), db.Config{Driver: "sqlite", FilePath: filepath.Join(t.TempDir(), "bg.db"), AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bundle.Close() }()

	var runs atomic.Int32
	job := BackgroundJob{Name: "test.exclusive", Interval: time.Hour, Run: func(ctx context.Context, s *Server) error {
		if s.deps.DB != bundle {
			t.Error("job must receive the server")
		}
		runs.Add(1)
		return nil
	}}
	nodeA := &Server{deps: Deps{DB: bundle}}
	nodeB := &Server{deps: Deps{DB: bundle}}
	ctx := context.Background()

	if !nodeA.runJobOnce(ctx, job, "node-a") {
		t.Fatal("first instance must take the lease and run")
	}
	if nodeB.runJobOnce(ctx, job, "node-b") {
		t.Fatal("second instance must not run while the lease is held")
	}
	if !nodeA.runJobOnce(ctx, job, "node-a") {
		t.Fatal("holder must keep running the job on later ticks")
	}
	if runs.Load() != 2 {
		t.Fatalf("expected 2 runs, got %d", runs.Load())
	}

	// A stopped loop releases its lease so another instance takes over without waiting for expiry.
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		nodeA.runJobLoop(loopCtx, job, "node-a")
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for runs.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if !nodeB.runJobOnce(ctx, job, "node-b") {
		t.Fatal("other instance must take over after the holder stops")
	}
	if runs.Load() != 4 {
		t.Fatalf("expected 4 runs, got %d", runs.Load())
	}
}

func TestRegisterBackgroundJobRejectsDuplicates(t *testing.T) {
	jobRegistryMu.Lock()
	saved := jobRegistry
	jobRegistryMu.Unlock()
	t.Cleanup(func() {
		jobRegistryMu.Lock()
		jobRegistry = saved
		jobRegistryMu.Unlock()
	})
	noop := func(context.Context, *Server) error { return nil }
	RegisterBackgroundJob("test.dup", time.Minute, noop)
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate job name must panic at registration")
		}
	}()
	RegisterBackgroundJob("test.dup", time.Minute, noop)
}
