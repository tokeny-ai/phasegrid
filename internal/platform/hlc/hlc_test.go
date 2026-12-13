package hlc

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestHLCMonotonicityEncodingAndDriftGuard(t *testing.T) {
	var physMs atomic.Int64
	physMs.Store(1765008120045)

	clk := NewClock(1)
	clk.nowFunc = func() int64 { return physMs.Load() }

	t1 := clk.Now()
	t2 := clk.Now()
	if len(t1.String()) != 23 || t1.String() != "1765008120045:0000:0001" {
		t.Fatalf("unexpected HLC format: %q", t1.String())
	}
	if t2.String() != "1765008120045:0001:0001" || t1.Compare(t2) >= 0 || t1.String() >= t2.String() {
		t.Fatalf("expected t1 < t2, got %q vs %q", t1.String(), t2.String())
	}

	parsed, err := Parse(t2.String())
	if err != nil || parsed.Compare(t2) != 0 {
		t.Fatalf("Parse round-trip failed: %v, %+v", err, parsed)
	}

	// Simulate -500ms NTP rollback: WallTimeMs must NOT regress.
	physMs.Store(1765008119545)
	t3 := clk.Now()
	if t3.WallTimeMs != 1765008120045 || t3.Logical != 2 {
		t.Fatalf("expected monotonic HLC across rollback, got %+v", t3)
	}

	// Simulate Logical == 65535 overflow rollover.
	clk.last = Timestamp{WallTimeMs: 1765008120045, Logical: 65535, NodeID: 1}
	t4 := clk.Now()
	if t4.WallTimeMs != 1765008120046 || t4.Logical != 0 {
		t.Fatalf("expected rollover to +1ms logical 0, got %+v", t4)
	}

	// Remote clock +90s (> 60,000ms) must return ErrClockDriftExceeded.
	_, err = clk.Update(Timestamp{WallTimeMs: physMs.Load() + 90_000, Logical: 0, NodeID: 2})
	if !errors.Is(err, ErrClockDriftExceeded) {
		t.Fatalf("expected ErrClockDriftExceeded, got %v", err)
	}

	// Remote clock within +30s merges cleanly.
	merged, err := clk.Update(Timestamp{WallTimeMs: physMs.Load() + 30_000, Logical: 7, NodeID: 2})
	if err != nil || merged.Logical != 8 {
		t.Fatalf("unexpected Update result: %+v, err=%v", merged, err)
	}

	// Client timestamp +120s is clamped to physMs (never pushes HLC to +120s).
	clamped := clk.ObserveClientTs(physMs.Load() + 120_000)
	if clamped.WallTimeMs > merged.WallTimeMs+1 {
		t.Fatalf("client clock skew was not clamped: %+v", clamped)
	}

	// Concurrent race check.
	var wg sync.WaitGroup
	wg.Add(16)
	for i := 0; i < 16; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				_ = clk.Now()
			}
		}()
	}
	wg.Wait()
}
