package notify

import (
	"context"
	"sync"
)

// Delivery worker pool limits. Sends never run on the event-bus subscriber: HandleEvent only inserts
// delivery rows and hands their IDs to this pool. A tenant with a slow or blackholed endpoint can
// occupy at most deliveryWorkersPerTenant workers, so other tenants keep flowing.
const (
	deliveryMaxWorkers       = 16
	deliveryWorkersPerTenant = 4
	// In-memory backlog caps. Jobs beyond them are not lost: their rows already carry a
	// next_retry_at_ms lease, so the leased retry job picks them up from the database.
	deliveryMaxQueuedPerTenant = 500
	deliveryMaxQueued          = 5000
	// deliveryLeaseMs is how long a pending row stays reserved for its current sender. After it
	// expires the retry job may claim the row, which also recovers rows abandoned by a crash.
	deliveryLeaseMs = 60_000
)

// deliveryJob identifies one pending delivery row. expectedNextRetryMs is the lease value the row
// carried when the job was created; the worker claims the row only if it still holds that value,
// so the event path and the retry job can never send the same attempt twice.
type deliveryJob struct {
	tenantID            string
	deliveryID          string
	expectedNextRetryMs int64

	done     chan struct{}
	executed bool // written before done is closed
}

type deliveryDispatcher struct {
	run func(*deliveryJob) bool

	mu             sync.Mutex
	active         int
	activeByTenant map[string]int
	queues         map[string][]*deliveryJob
	ring           []string // tenants with queued jobs, in round-robin order
	queued         int
	byID           map[string]*deliveryJob // queued or running jobs, for de-duplication
	idleCh         chan struct{}           // closed while nothing is queued or running
}

func newDeliveryDispatcher(run func(*deliveryJob) bool) *deliveryDispatcher {
	idle := make(chan struct{})
	close(idle)
	return &deliveryDispatcher{
		run:            run,
		activeByTenant: make(map[string]int),
		queues:         make(map[string][]*deliveryJob),
		byID:           make(map[string]*deliveryJob),
		idleCh:         idle,
	}
}

// submit queues a delivery without blocking. It returns the job's done channel; when the job is
// already queued or running, the existing job's channel is returned. When the backlog is full the
// job is dropped (the returned channel is already closed) and the retry job sends it later.
func (d *deliveryDispatcher) submit(tenantID, deliveryID string, expectedNextRetryMs int64) *deliveryJob {
	d.mu.Lock()
	defer d.mu.Unlock()
	if j, ok := d.byID[deliveryID]; ok {
		return j
	}
	job := &deliveryJob{
		tenantID:            tenantID,
		deliveryID:          deliveryID,
		expectedNextRetryMs: expectedNextRetryMs,
		done:                make(chan struct{}),
	}
	q := d.queues[tenantID]
	if d.queued >= deliveryMaxQueued || len(q) >= deliveryMaxQueuedPerTenant {
		close(job.done)
		return job
	}
	if d.queued == 0 && d.active == 0 {
		d.idleCh = make(chan struct{})
	}
	if len(q) == 0 {
		d.ring = append(d.ring, tenantID)
	}
	d.queues[tenantID] = append(q, job)
	d.queued++
	d.byID[deliveryID] = job
	d.pumpLocked()
	return job
}

// pumpLocked starts workers for queued jobs, rotating across tenants and honouring both caps.
func (d *deliveryDispatcher) pumpLocked() {
	for d.active < deliveryMaxWorkers {
		idx := -1
		for i, t := range d.ring {
			if d.activeByTenant[t] < deliveryWorkersPerTenant {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		tenantID := d.ring[idx]
		q := d.queues[tenantID]
		job := q[0]
		q[0] = nil
		q = q[1:]
		d.ring = append(d.ring[:idx], d.ring[idx+1:]...)
		if len(q) == 0 {
			delete(d.queues, tenantID)
		} else {
			d.queues[tenantID] = q
			d.ring = append(d.ring, tenantID)
		}
		d.queued--
		d.active++
		d.activeByTenant[tenantID]++
		go d.work(job)
	}
}

func (d *deliveryDispatcher) work(job *deliveryJob) {
	defer func() {
		d.mu.Lock()
		d.active--
		if n := d.activeByTenant[job.tenantID] - 1; n > 0 {
			d.activeByTenant[job.tenantID] = n
		} else {
			delete(d.activeByTenant, job.tenantID)
		}
		delete(d.byID, job.deliveryID)
		d.pumpLocked()
		if d.queued == 0 && d.active == 0 {
			close(d.idleCh)
		}
		d.mu.Unlock()
		close(job.done)
	}()
	job.executed = d.run(job)
}

// drain blocks until no delivery is queued or running, or ctx ends.
func (d *deliveryDispatcher) drain(ctx context.Context) error {
	d.mu.Lock()
	ch := d.idleCh
	d.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// DrainDeliveries blocks until every queued or in-flight webhook delivery has finished, or ctx ends.
// Use it on graceful shutdown and in tests.
func (s *Service) DrainDeliveries(ctx context.Context) error {
	return s.dispatcher.drain(ctx)
}
