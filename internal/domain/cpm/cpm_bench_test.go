package cpm

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"
)

// buildPOC2Fixture2000Tasks3000Edges constructs a deterministic 4-layer WBS project with
// exactly 2,000 tasks (200 summary nodes + 1,800 leaf nodes) and 3,000 mixed FS/SS/FF/SF edges
// governed by the 2026-2027 Chinese statutory holiday calendar (POC-2 / D03 C-01).
func buildPOC2Fixture2000Tasks3000Edges() SolverInput {
	cal := MustCompileDefaultChinaCalendar()
	anchor, _ := ISODateToSlot("2026-01-05", "AM")

	const totalTasks = 2000
	tasks := make([]TaskNodeInput, 0, totalTasks)
	leafIndices := make([]int, 0, 1800)

	// 20 Level-1 phases + 60 Level-2 modules + 120 Level-3 groups = 200 summary tasks.
	for l1 := 0; l1 < 20; l1++ {
		tasks = append(tasks, TaskNodeInput{
			ID:                  fmt.Sprintf("tsk_l1_%04d", l1),
			ParentIdx:           -1,
			WBSDepth:            1,
			ConstraintStartSlot: -1,
			Status:              "in_progress",
		})
	}
	for l2 := 0; l2 < 60; l2++ {
		tasks = append(tasks, TaskNodeInput{
			ID:                  fmt.Sprintf("tsk_l2_%04d", l2),
			ParentIdx:           l2 / 3,
			WBSDepth:            2,
			ConstraintStartSlot: -1,
			Status:              "in_progress",
		})
	}
	for l3 := 0; l3 < 120; l3++ {
		tasks = append(tasks, TaskNodeInput{
			ID:                  fmt.Sprintf("tsk_l3_%04d", l3),
			ParentIdx:           20 + (l3 / 2),
			WBSDepth:            3,
			ConstraintStartSlot: -1,
			Status:              "todo",
		})
	}
	// 1,800 Level-4 leaf tasks (15 per Level-3 summary group => total 200 + 1,800 = 2,000 tasks).
	for leaf := 0; leaf < 1800; leaf++ {
		parentIdx := 80 + (leaf / 15)
		idx := len(tasks)
		dur := 1 + (leaf % 6) // 1..6 half-days
		if leaf%97 == 0 {
			dur = 0 // include zero-duration milestone checkpoints
		}
		tasks = append(tasks, TaskNodeInput{
			ID:                  fmt.Sprintf("tsk_lf_%04d", leaf),
			ParentIdx:           parentIdx,
			WBSDepth:            4,
			DurationHalfDays:    dur,
			ConstraintStartSlot: -1,
			Status:              "todo",
		})
		leafIndices = append(leafIndices, idx)
	}

	// Build 3,000 deterministic acyclic edges (intra-group chains, cross-group DAG fan-outs, and phase FS links).
	deps := make([]DependencyEdgeInput, 0, 3000)
	depTypes := []DepType{DepFS, DepFS, DepSS, DepFF, DepSF}

	// 19 Phase-level summary FS handoffs: L1[p] --FS(0)--> L1[p+1] (only connect first 8 phases sequentially so total horizon stays well within 2026-2027).
	for p := 0; p < 8; p++ {
		deps = append(deps, DependencyEdgeInput{
			ID:          fmt.Sprintf("dep_ph_%04d", p),
			PredIdx:     p,
			SuccIdx:     p + 1,
			Type:        DepFS,
			LagHalfDays: 0,
		})
	}

	// Leaf-to-leaf DAG edges up to 3,000 total edges.
	edgeSeq := 0
	for pos := 0; pos < len(leafIndices)-1 && len(deps) < 3000; pos++ {
		u := leafIndices[pos]
		v1 := leafIndices[pos+1]
		dt := depTypes[edgeSeq%len(depTypes)]
		lag := 0
		if dt == DepSS {
			lag = 1
		} else if dt == DepSF {
			lag = 2
		}
		deps = append(deps, DependencyEdgeInput{
			ID:          fmt.Sprintf("dep_e_%04d", edgeSeq),
			PredIdx:     u,
			SuccIdx:     v1,
			Type:        dt,
			LagHalfDays: lag,
		})
		edgeSeq++

		if len(deps) < 3000 && pos+7 < len(leafIndices) {
			v2 := leafIndices[pos+7]
			deps = append(deps, DependencyEdgeInput{
				ID:          fmt.Sprintf("dep_e_%04d", edgeSeq),
				PredIdx:     u,
				SuccIdx:     v2,
				Type:        DepFS,
				LagHalfDays: edgeSeq % 3,
			})
			edgeSeq++
		}
	}

	return SolverInput{
		Calendar:        cal,
		AnchorStartSlot: anchor,
		Tasks:           tasks,
		Deps:            deps,
	}
}

func BenchmarkCPM2000Tasks(b *testing.B) {
	input := buildPOC2Fixture2000Tasks3000Edges()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := ValidateAndSolve(input)
		if err != nil || len(res.Tasks) != 2000 {
			b.Fatalf("solve failed: %v", err)
		}
	}
}

func TestCPM2000TasksLatencyGateP99Under2ms(t *testing.T) {
	input := buildPOC2Fixture2000Tasks3000Edges()
	if len(input.Tasks) != 2000 || len(input.Deps) != 3000 {
		t.Fatalf("fixture size mismatch: tasks=%d, deps=%d", len(input.Tasks), len(input.Deps))
	}

	// Warm up CPU caches & allocator.
	var lastRes *ScheduleResult
	for i := 0; i < 100; i++ {
		var err error
		lastRes, err = ValidateAndSolve(input)
		if err != nil {
			t.Fatalf("warm-up ValidateAndSolve failed: %v", err)
		}
	}

	// Verify invariants on 2,000 solved tasks.
	if len(lastRes.CriticalTaskIDs) == 0 {
		t.Fatalf("expected non-empty critical path")
	}
	for _, st := range lastRes.Tasks {
		if st.FreeFloatHalfDays < 0 || st.FreeFloatHalfDays > st.TotalFloatHalfDays {
			t.Fatalf("task %s float invariant violated: FF=%d, TF=%d", st.ID, st.FreeFloatHalfDays, st.TotalFloatHalfDays)
		}
	}

	runtime.GC()
	const samples = 2000
	durations := make([]time.Duration, samples)
	for i := 0; i < samples; i++ {
		start := time.Now()
		res, err := ValidateAndSolve(input)
		durations[i] = time.Since(start)
		if err != nil || res.ProjectEndSlot <= res.ProjectStartSlot {
			t.Fatalf("sample %d failed: %v", i, err)
		}
	}

	slices.Sort(durations)
	p50 := durations[samples*50/100]
	p95 := durations[samples*95/100]
	p99 := durations[samples*99/100]

	// On Windows where single-call time.Since resolution can quantize ~0.36ms to 0s at P50,
	// also sample 200 x 10-call micro-batches to obtain sub-microsecond true P50 resolution.
	if p50 == 0 {
		const batchCount = 200
		const batchSize = 10
		batchSamples := make([]time.Duration, batchCount)
		for b := 0; b < batchCount; b++ {
			start := time.Now()
			for k := 0; k < batchSize; k++ {
				_, _ = ValidateAndSolve(input)
			}
			batchSamples[b] = time.Since(start) / batchSize
		}
		slices.Sort(batchSamples)
		p50 = batchSamples[batchCount*50/100]
	}

	t.Logf("POC-2 2000 Tasks + 3000 Deps Latency: P50=%v (%.3f ms), P95=%v (%.3f ms), P99=%v (%.3f ms)",
		p50, float64(p50.Nanoseconds())/1e6,
		p95, float64(p95.Nanoseconds())/1e6,
		p99, float64(p99.Nanoseconds())/1e6,
	)

	limit := 2 * time.Millisecond
	if os.Getenv("CI") == "true" {
		limit = 10 * time.Millisecond
	}
	if p99 >= limit {
		t.Fatalf("R3 / POC-2 gate failed: P99=%v exceeds %v limit", p99, limit)
	}
}
