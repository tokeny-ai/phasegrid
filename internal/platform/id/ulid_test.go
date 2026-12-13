package id

import (
	"bytes"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestAll14PrefixesAndPack16RoundTrip(t *testing.T) {
	prefixes := []string{
		PrefixTenant, PrefixUser, PrefixWorkspace, PrefixProject,
		PrefixCalendar, PrefixMilestone, PrefixTask, PrefixDep,
		PrefixBaseline, PrefixShareLink, PrefixAPIKey, PrefixTemplate,
		PrefixProposal, PrefixAuditLog,
	}

	gen := NewGenerator()
	var simulatedMs uint64 = 1796515200000
	gen.nowFunc = func() uint64 { return simulatedMs }

	for _, p := range prefixes {
		var prevID string
		var prevPacked [16]byte
		for step := 0; step < 200; step++ {
			if step%40 == 0 {
				simulatedMs++
			}
			got, err := gen.New(p)
			if err != nil {
				t.Fatalf("New(%s): %v", p, err)
			}
			if !ValidIDRegex.MatchString(got) || !IsValidWithPrefix(got, p) {
				t.Fatalf("generated ID %q violates ValidIDRegex", got)
			}
			packed, err := Pack16Bytes(got)
			if err != nil {
				t.Fatalf("Pack16Bytes(%q): %v", got, err)
			}
			// Top 28 bits of 16B Big-Endian representation must be zero.
			if packed[0] != 0 || packed[1] != 0 || packed[2] != 0 || (packed[3]&0xF0) != 0 {
				t.Fatalf("expected top 28 bits zeroed, got %x", packed[0:4])
			}
			unpacked := Unpack16Bytes(p, packed)
			if unpacked != got {
				t.Fatalf("round-trip mismatch: got %q, want %q", unpacked, got)
			}
			tsMs, err := ExtractTimestampMs(got)
			if err != nil || uint64(tsMs) != simulatedMs {
				t.Fatalf("timestamp mismatch: got %d, want %d", tsMs, simulatedMs)
			}
			if prevID != "" {
				if got <= prevID {
					t.Fatalf("non-monotonic ID: prev=%q >= curr=%q", prevID, got)
				}
				if bytes.Compare(packed[:], prevPacked[:]) <= 0 {
					t.Fatalf("packed 16B order mismatch with string order")
				}
			}
			prevID = got
			prevPacked = packed
		}
	}

	if _, err := gen.New("bad"); err == nil {
		t.Fatalf("expected invalid prefix error")
	}
	if _, err := Pack16Bytes("tsk_INVALID_UPPERCASE_00"); err == nil {
		t.Fatalf("expected Pack16Bytes error on invalid characters")
	}
}

func TestClockRollbackAndConcurrentUniqueness(t *testing.T) {
	gen := NewGenerator()
	var clockMs atomic.Uint64
	clockMs.Store(1796515500000)
	gen.nowFunc = func() uint64 { return clockMs.Load() }

	first, err := gen.New(PrefixTask)
	if err != nil {
		t.Fatal(err)
	}
	// Inject -500ms NTP rollback: must remain strictly > first.
	clockMs.Store(1796515499500)
	second, err := gen.New(PrefixTask)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Compare(second, first) <= 0 {
		t.Fatalf("expected monotonic progression across -500ms rollback: %q <= %q", second, first)
	}

	// Concurrent stress test (32 goroutines * 1,000 IDs = 32,000 IDs).
	const workers = 32
	const perWorker = 1000
	results := make([][]string, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(idx int) {
			defer wg.Done()
			local := make([]string, perWorker)
			for i := 0; i < perWorker; i++ {
				if i == 500 && idx == 0 {
					clockMs.Add(1)
				}
				v, err := gen.New(PrefixTask)
				if err != nil {
					t.Errorf("concurrent New: %v", err)
					return
				}
				local[i] = v
			}
			results[idx] = local
		}(w)
	}
	wg.Wait()

	seen := make(map[string]struct{}, workers*perWorker)
	for _, slice := range results {
		for _, idStr := range slice {
			if _, dup := seen[idStr]; dup {
				t.Fatalf("duplicate ID detected: %s", idStr)
			}
			seen[idStr] = struct{}{}
		}
	}
}
