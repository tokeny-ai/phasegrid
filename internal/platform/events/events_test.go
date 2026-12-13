package events

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
)

type recorder struct {
	mu   sync.Mutex
	seen []Event
}

func (r *recorder) handle(_ context.Context, ev Event) {
	r.mu.Lock()
	r.seen = append(r.seen, ev)
	r.mu.Unlock()
}

func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.seen))
	for i, ev := range r.seen {
		out[i] = ev.Type + ":" + ev.TargetID
	}
	return out
}

func drain(t *testing.T, b *Bus) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.Drain(ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}
}

func TestPublishDeliversOnceAfterCommitAndDropsOnRollback(t *testing.T) {
	ctx := context.Background()
	bundle, err := db.Open(ctx, db.Config{Driver: "sqlite", FilePath: filepath.Join(t.TempDir(), "ev.db"), AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bundle.Close() }()

	bus := NewBus()
	rec := &recorder{}
	bus.Subscribe(rec.handle)

	err = bundle.WithTx(ctx, func(txCtx context.Context, _ db.Tx) error {
		bus.Publish(txCtx, Event{Type: TaskCreated, TargetID: "t1"})
		// Nested service call sharing the transaction.
		return bundle.WithTx(txCtx, func(inner context.Context, _ db.Tx) error {
			bus.Publish(inner, Event{Type: TaskUpdated, TargetID: "t1"})
			drain(t, bus)
			if got := rec.types(); len(got) != 0 {
				t.Fatalf("events delivered before commit: %v", got)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	drain(t, bus)
	if got := rec.types(); len(got) != 2 || got[0] != "task.created:t1" || got[1] != "task.updated:t1" {
		t.Fatalf("expected exactly two ordered deliveries after commit, got %v", got)
	}
	if rec.seen[0].AtMs == 0 {
		t.Fatal("AtMs must be stamped on publish")
	}

	sentinel := errors.New("boom")
	err = bundle.WithTx(ctx, func(txCtx context.Context, _ db.Tx) error {
		bus.Publish(txCtx, Event{Type: TaskDeleted, TargetID: "t2"})
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	drain(t, bus)
	if got := rec.types(); len(got) != 2 {
		t.Fatalf("rolled-back event must not be delivered, got %v", got)
	}

	// Outside a transaction the event is delivered immediately (asynchronously).
	bus.Publish(ctx, Event{Type: ProjectUpdated, TargetID: "p1"})
	drain(t, bus)
	if got := rec.types(); len(got) != 3 || got[2] != "project.updated:p1" {
		t.Fatalf("expected direct publish delivery, got %v", got)
	}
}

func TestSubscribersAreIsolatedOrderedAndPanicSafe(t *testing.T) {
	bus := NewBus()
	slowRelease := make(chan struct{})
	var slowSeen []string
	var slowMu sync.Mutex
	bus.Subscribe(func(_ context.Context, ev Event) {
		<-slowRelease
		slowMu.Lock()
		slowSeen = append(slowSeen, ev.TargetID)
		slowMu.Unlock()
	})
	fast := &recorder{}
	bus.Subscribe(fast.handle)
	unsubscribePanicky := bus.Subscribe(func(context.Context, Event) { panic("subscriber bug") })

	for _, id := range []string{"a", "b", "c"} {
		bus.Publish(context.Background(), Event{Type: TaskUpdated, TargetID: id})
	}
	// The fast subscriber is not blocked by the slow one.
	deadline := time.Now().Add(5 * time.Second)
	for len(fast.types()) < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := fast.types(); len(got) != 3 {
		t.Fatalf("fast subscriber starved: %v", got)
	}
	close(slowRelease)
	drain(t, bus)
	if len(slowSeen) != 3 || slowSeen[0] != "a" || slowSeen[2] != "c" {
		t.Fatalf("slow subscriber must see FIFO order, got %v", slowSeen)
	}

	unsubscribePanicky()
	bus.Publish(context.Background(), Event{Type: TaskUpdated, TargetID: "d"})
	drain(t, bus)
	if got := fast.types(); len(got) != 4 {
		t.Fatalf("expected delivery after unsubscribe of another handler, got %v", got)
	}

	var nilBus *Bus
	nilBus.Publish(context.Background(), Event{Type: TaskUpdated}) // must not panic
}
