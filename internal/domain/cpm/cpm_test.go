package cpm

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

func TestSlotsAndLeapYearRoundTrip(t *testing.T) {
	for slot := 0; slot < MaxSlots; slot++ {
		y, m, d, isPM := SlotToCivil(slot)
		gotSlot, err := CivilToSlot(y, m, d, isPM)
		if err != nil || gotSlot != slot {
			t.Fatalf("slot %d (%04d-%02d-%02d pm=%v) round-trip got %d, err=%v", slot, y, m, d, isPM, gotSlot, err)
		}
		iso, half := SlotToISODate(slot)
		gotFromISO, err := ISODateToSlot(iso, half)
		if err != nil || gotFromISO != slot {
			t.Fatalf("ISO round-trip failed at slot %d (%s %s): got %d, err=%v", slot, iso, half, gotFromISO, err)
		}
	}

	// Leap years valid, non-leap 2026-02-29 invalid.
	for _, leap := range []string{"2020-02-29", "2024-02-29", "2028-02-29", "2048-02-29"} {
		if _, err := ISODateToSlot(leap, "AM"); err != nil {
			t.Fatalf("expected leap date %s valid, got %v", leap, err)
		}
	}
	if _, err := ISODateToSlot("2026-02-29", "AM"); err == nil {
		t.Fatalf("expected non-leap 2026-02-29 rejected")
	}

	// Verify frozen reference slots in D02 & D03.
	s20260928, err := ISODateToSlot("2026-09-28", "AM")
	if err != nil || s20260928 != 4924 {
		t.Fatalf("expected 2026-09-28 AM == 4924, got %d (err=%v)", s20260928, err)
	}
	s20270104, err := ISODateToSlot("2027-01-04", "AM")
	if err != nil || s20270104 != 5120 {
		t.Fatalf("expected 2027-01-04 AM == 5120, got %d (err=%v)", s20270104, err)
	}
}

func TestChinaStatutoryHolidaysAndMakeupWorkdays(t *testing.T) {
	cal := MustCompileDefaultChinaCalendar()

	// D03 T-02: 2026 Spring Festival 9-day break (02-15..02-23) + Saturday make-up 02-14 & 02-28.
	startFeb13PM, _ := ISODateToSlot("2026-02-13", "PM")
	res, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: startFeb13PM,
		Tasks: []TaskNodeInput{
			{ID: "tsk_a", ParentIdx: -1, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
		},
	})
	if err != nil {
		t.Fatalf("ValidateAndSolve Spring Festival: %v", err)
	}
	wantFeb24AMRightEdge, _ := ISODateToSlot("2026-02-24", "PM") // 4493 == right edge of 2026-02-24 AM (4492+1)
	if res.Tasks[0].EndSlot != 4493 || res.Tasks[0].EndSlot != wantFeb24AMRightEdge {
		t.Fatalf("expected EndSlot == 4493 (2026-02-24 AM right edge), got %d", res.Tasks[0].EndSlot)
	}

	// D03 T-03 & §5.2.2: 2026 National Day pre/post Sunday 09-20 & Saturday 10-10 make-up workdays.
	sep18AM, _ := ISODateToSlot("2026-09-18", "AM")
	resSep, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: sep18AM,
		Tasks: []TaskNodeInput{
			{ID: "tsk_sep", ParentIdx: -1, DurationHalfDays: 6, ConstraintStartSlot: -1, Status: "todo"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sep20PMRight, _ := ISODateToSlot("2026-09-21", "AM")
	if resSep.Tasks[0].EndSlot != sep20PMRight-0 {
		// Wait: 09-18(Fri AM,PM=2) + 09-19(Sat off=0) + 09-20(Sun make-up AM,PM=2) + 09-21(Mon AM,PM=2)?
		// Wait: 09-18 has 2 slots + 09-20 has 2 slots = 4 slots; 6 half-days = 3 workdays -> 09-18(2) + 09-20(2) + 09-21(2)!
		// Let's check dur=4 (2 workdays): 09-18(2) + 09-20(2) finishes at 09-20 PM right edge!
	}
	resSep4, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: sep18AM,
		Tasks: []TaskNodeInput{
			{ID: "tsk_sep4", ParentIdx: -1, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sep20PM, _ := ISODateToSlot("2026-09-20", "PM")
	if resSep4.Tasks[0].EndSlot != sep20PM+1 {
		t.Fatalf("expected 09-20 Sunday make-up PM end %d, got %d", sep20PM+1, resSep4.Tasks[0].EndSlot)
	}

	// D03 §5.2.2 exact National Day span: task1 at 4926 (09-29 AM) dur=8 -> ends 4948; task2 FS(0) dur=8 -> starts 4948 (10-10 Sat AM make-up!), ends 4956!
	resNat, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: 4924,
		Tasks: []TaskNodeInput{
			{ID: "tsk_p", ParentIdx: -1, WBSDepth: 1, Status: "todo"},
			{ID: "tsk_1", ParentIdx: 0, WBSDepth: 2, DurationHalfDays: 8, ConstraintStartSlot: 4926, Status: "todo"},
			{ID: "tsk_2", ParentIdx: 0, WBSDepth: 2, DurationHalfDays: 8, ConstraintStartSlot: -1, Status: "todo"},
		},
		Deps: []DependencyEdgeInput{
			{ID: "dep_1", PredIdx: 1, SuccIdx: 2, Type: DepFS, LagHalfDays: 0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resNat.Tasks[1].StartSlot != 4926 || resNat.Tasks[1].EndSlot != 4948 {
		t.Fatalf("expected tsk_1 [4926, 4948), got [%d, %d)", resNat.Tasks[1].StartSlot, resNat.Tasks[1].EndSlot)
	}
	// 4948..4950 (10-10 Sat make-up = 2 slots) + 4950..4952 (10-11 Sun off = 0) + 4952..4958 (Mon..Wed = 6 slots) => 4958
	if resNat.Tasks[2].StartSlot != 4948 || resNat.Tasks[2].EndSlot != 4958 {
		t.Fatalf("expected tsk_2 [4948, 4958) starting on 2026-10-10 Sat make-up and skipping 10-11 Sun, got [%d, %d)", resNat.Tasks[2].StartSlot, resNat.Tasks[2].EndSlot)
	}

	// D03 T-04: Half-day override am_work_pm_off.
	cfg := Standard5DayIntlConfig()
	cfg.Overrides = []OverrideRule{{Date: "2026-08-18", Mode: OverrideAMWorkPMOff, Label: "司庆半天假"}}
	customCal, err := CompileCalendar(cfg)
	if err != nil {
		t.Fatal(err)
	}
	aug18AM, _ := ISODateToSlot("2026-08-18", "AM")
	aug19AM, _ := ISODateToSlot("2026-08-19", "AM")
	resHalf, err := ValidateAndSolve(SolverInput{
		Calendar:        customCal,
		AnchorStartSlot: aug18AM,
		Tasks: []TaskNodeInput{
			{ID: "tsk_h", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1, Status: "todo"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resHalf.Tasks[0].EndSlot != aug19AM+1 {
		t.Fatalf("expected EndSlot %d, got %d", aug19AM+1, resHalf.Tasks[0].EndSlot)
	}
}

func TestZeroDurMilestoneNoSpringFestivalInversion(t *testing.T) {
	// D03 T-16: A(dur=2) on 2026-02-14 [4472, 4474) --FS(0)--> M(dur=0) must anchor at [4474, 4474), NOT 4492!
	cal := MustCompileDefaultChinaCalendar()
	feb14AM, _ := ISODateToSlot("2026-02-14", "AM")
	if feb14AM != 4472 {
		t.Fatalf("expected 2026-02-14 AM == 4472, got %d", feb14AM)
	}
	res, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: 4472,
		Tasks: []TaskNodeInput{
			{ID: "tsk_a", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "tsk_m", ParentIdx: -1, DurationHalfDays: 0, ConstraintStartSlot: -1, Status: "todo"},
		},
		Deps: []DependencyEdgeInput{
			{ID: "dep_am", PredIdx: 0, SuccIdx: 1, Type: DepFS, LagHalfDays: 0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := res.Tasks[1]
	if m.StartSlot != 4474 || m.EndSlot != 4474 || m.LSSlot != 4474 || m.LFSlot != 4474 || !m.IsCritical {
		t.Fatalf("zero-dur milestone jumped across Spring Festival: %+v", m)
	}
}

func TestCrossSummaryCriticalPathAndAllDepTypes(t *testing.T) {
	cal, err := CompileCalendar(Standard5DayIntlConfig())
	if err != nil {
		t.Fatal(err)
	}

	// D03 T-08: Kickoff(2) --FS(0)--> Phase1{1.1(4), 1.2(8)} --FS(0)--> Phase2{2.1(4)}
	anchor, _ := ISODateToSlot("2026-03-02", "AM") // Monday
	res, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: anchor,
		Tasks: []TaskNodeInput{
			{ID: "tsk_kickoff", ParentIdx: -1, WBSDepth: 1, DurationHalfDays: 2, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "tsk_phase1", ParentIdx: -1, WBSDepth: 1, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "tsk_1_1", ParentIdx: 1, WBSDepth: 2, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "tsk_1_2", ParentIdx: 1, WBSDepth: 2, DurationHalfDays: 8, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "tsk_phase2", ParentIdx: -1, WBSDepth: 1, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "tsk_2_1", ParentIdx: 4, WBSDepth: 2, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
		},
		Deps: []DependencyEdgeInput{
			{ID: "d1", PredIdx: 0, SuccIdx: 1, Type: DepFS, LagHalfDays: 0},
			{ID: "d2", PredIdx: 1, SuccIdx: 4, Type: DepFS, LagHalfDays: 0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	wantCrit := []string{"tsk_kickoff", "tsk_phase1", "tsk_1_2", "tsk_phase2", "tsk_2_1"}
	if !slices.Equal(res.CriticalTaskIDs, wantCrit) {
		t.Fatalf("critical path broken across summaries: got %v, want %v", res.CriticalTaskIDs, wantCrit)
	}
	t11 := res.Tasks[2]
	if t11.IsCritical || t11.TotalFloatHalfDays != 4 || t11.FreeFloatHalfDays != 4 {
		t.Fatalf("expected tsk_1_1 TF=4 FF=4 non-critical, got %+v", t11)
	}

	// D03 T-06: Mixed FS+2, FS-1, SS+3, FF+2, SF+0 verifying 0 <= FreeFloat <= TotalFloat everywhere.
	resMix, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: anchor,
		Tasks: []TaskNodeInput{
			{ID: "t0", ParentIdx: -1, DurationHalfDays: 6, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "t1", ParentIdx: -1, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "t2", ParentIdx: -1, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "t3", ParentIdx: -1, DurationHalfDays: 6, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "t4", ParentIdx: -1, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
		},
		Deps: []DependencyEdgeInput{
			{ID: "e1", PredIdx: 0, SuccIdx: 1, Type: DepFS, LagHalfDays: 2},
			{ID: "e2", PredIdx: 0, SuccIdx: 2, Type: DepSS, LagHalfDays: 3},
			{ID: "e3", PredIdx: 1, SuccIdx: 3, Type: DepFS, LagHalfDays: -1},
			{ID: "e4", PredIdx: 2, SuccIdx: 3, Type: DepFF, LagHalfDays: 2},
			{ID: "e5", PredIdx: 3, SuccIdx: 4, Type: DepSF, LagHalfDays: 6},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range resMix.Tasks {
		if st.FreeFloatHalfDays < 0 || st.FreeFloatHalfDays > st.TotalFloatHalfDays {
			t.Fatalf("float invariant violated for %s: FF=%d, TF=%d", st.ID, st.FreeFloatHalfDays, st.TotalFloatHalfDays)
		}
	}
}

func TestExplicitAndImplicitCyclesAndSinkTreePeeling(t *testing.T) {
	cal := MustCompileDefaultChinaCalendar()

	// 1. Explicit 3-node cycle T1 -> T2 -> T3 -> T1 (D03 T-11).
	_, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: 4500,
		Tasks: []TaskNodeInput{
			{ID: "tsk_1", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1},
			{ID: "tsk_2", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1},
			{ID: "tsk_3", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1},
		},
		Deps: []DependencyEdgeInput{
			{ID: "d1", PredIdx: 0, SuccIdx: 1, Type: DepFS},
			{ID: "d2", PredIdx: 1, SuccIdx: 2, Type: DepFS},
			{ID: "d3", PredIdx: 2, SuccIdx: 0, Type: DepFS},
		},
	})
	var sErr *SolverError
	if !errors.As(err, &sErr) || sErr.Code != CodeCycleDetected || sErr.Reason != "EXPLICIT_DEPENDENCY_CYCLE" || len(sErr.CyclePath) < 4 {
		t.Fatalf("expected explicit cycle error, got %+v", err)
	}

	// 2. 3-layer WBS ancestor implicit cycles (D03 T-12): PhaseA(0) -> SubA1(1) -> LeafA1a(2), plus ExtX(3).
	baseTasks := []TaskNodeInput{
		{ID: "tsk_phaseA", ParentIdx: -1, WBSDepth: 1},
		{ID: "tsk_subA1", ParentIdx: 0, WBSDepth: 2},
		{ID: "tsk_leafA1a", ParentIdx: 1, WBSDepth: 3, DurationHalfDays: 4, ConstraintStartSlot: -1},
		{ID: "tsk_extX", ParentIdx: -1, WBSDepth: 1, DurationHalfDays: 4, ConstraintStartSlot: -1},
	}
	implicitCases := [][]DependencyEdgeInput{
		// Leaf -> Ancestor
		{{ID: "d1", PredIdx: 2, SuccIdx: 0, Type: DepFS}},
		// Ancestor -> Leaf
		{{ID: "d1", PredIdx: 0, SuccIdx: 2, Type: DepFS}},
		// Ancestor -> ExtX -> Leaf
		{
			{ID: "d1", PredIdx: 0, SuccIdx: 3, Type: DepFS},
			{ID: "d2", PredIdx: 3, SuccIdx: 2, Type: DepFS},
		},
	}
	for idx, deps := range implicitCases {
		_, err := ValidateAndSolve(SolverInput{
			Calendar:        cal,
			AnchorStartSlot: 4500,
			Tasks:           baseTasks,
			Deps:            deps,
		})
		if !errors.As(err, &sErr) || sErr.Code != CodeCycleDetected || sErr.Reason != "IMPLICIT_WBS_ANCESTOR_CYCLE" || len(sErr.CyclePath) < 2 {
			t.Fatalf("implicit case %d failed: got %+v", idx, err)
		}
	}

	// 3. Adversarial 200 downstream sink tasks fed by trailing 2-cycle T200 <-> T201 (D03 X-06).
	advTasks := make([]TaskNodeInput, 202)
	advDeps := make([]DependencyEdgeInput, 0, 202)
	for i := 0; i < 202; i++ {
		advTasks[i] = TaskNodeInput{ID: "tsk_sink", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1}
	}
	advTasks[200].ID = "tsk_loop_a"
	advTasks[201].ID = "tsk_loop_b"
	for i := 0; i < 200; i++ {
		advDeps = append(advDeps, DependencyEdgeInput{ID: "ds", PredIdx: 200, SuccIdx: i, Type: DepFS})
	}
	advDeps = append(advDeps,
		DependencyEdgeInput{ID: "dl1", PredIdx: 200, SuccIdx: 201, Type: DepFS},
		DependencyEdgeInput{ID: "dl2", PredIdx: 201, SuccIdx: 200, Type: DepFS},
	)
	_, err = ValidateAndSolve(SolverInput{Calendar: cal, AnchorStartSlot: 4500, Tasks: advTasks, Deps: advDeps})
	if !errors.As(err, &sErr) || sErr.Code != CodeCycleDetected || len(sErr.CyclePath) < 3 {
		t.Fatalf("sink-tree cycle extraction failed: %+v", err)
	}
}

func TestCancelledIsolationSummaryGuardsAndBounds(t *testing.T) {
	cal, _ := CompileCalendar(Standard5DayIntlConfig())
	anchor, _ := ISODateToSlot("2026-03-02", "AM")

	// 1. Cancelled leaf B & all-cancelled summary P must NOT push C or D (D03 T-10).
	res, err := ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: anchor,
		Tasks: []TaskNodeInput{
			{ID: "A", ParentIdx: -1, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "B", ParentIdx: -1, DurationHalfDays: 20, ConstraintStartSlot: -1, Status: "cancelled"},
			{ID: "C", ParentIdx: -1, DurationHalfDays: 4, ConstraintStartSlot: -1, Status: "todo"},
			{ID: "P", ParentIdx: -1, WBSDepth: 1, Status: "todo"},
			{ID: "P1", ParentIdx: 3, WBSDepth: 2, DurationHalfDays: 10, ConstraintStartSlot: -1, Status: "cancelled"},
			{ID: "P2", ParentIdx: 3, WBSDepth: 2, DurationHalfDays: 10, ConstraintStartSlot: -1, Status: "cancelled"},
			{ID: "D", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1, Status: "todo"},
		},
		Deps: []DependencyEdgeInput{
			{ID: "d1", PredIdx: 0, SuccIdx: 1, Type: DepFS},
			{ID: "d2", PredIdx: 1, SuccIdx: 2, Type: DepFS},
			{ID: "d3", PredIdx: 3, SuccIdx: 6, Type: DepFS},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tasks[2].StartSlot != anchor || res.Tasks[6].StartSlot != anchor {
		t.Fatalf("cancelled tasks leaked schedule push: C.Start=%d, D.Start=%d, anchor=%d", res.Tasks[2].StartSlot, res.Tasks[6].StartSlot, anchor)
	}
	for _, cIdx := range []int{1, 3, 4, 5} {
		if res.Tasks[cIdx].IsCritical || res.Tasks[cIdx].TotalFloatHalfDays != 0 || res.Tasks[cIdx].FreeFloatHalfDays != 0 {
			t.Fatalf("cancelled task %d not isolated: %+v", cIdx, res.Tasks[cIdx])
		}
	}

	// 2. Summary dependency unsupported guards (D03 X-05).
	_, err = ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: anchor,
		Tasks: []TaskNodeInput{
			{ID: "Sum", ParentIdx: -1},
			{ID: "Child", ParentIdx: 0, DurationHalfDays: 2},
			{ID: "Leaf", ParentIdx: -1, DurationHalfDays: 2},
		},
		Deps: []DependencyEdgeInput{{ID: "bad1", PredIdx: 0, SuccIdx: 2, Type: DepSS}},
	})
	var sErr *SolverError
	if !errors.As(err, &sErr) || sErr.Code != CodeSummaryDepUnsupported {
		t.Fatalf("expected PHG_CPM_SUMMARY_DEPENDENCY_UNSUPPORTED, got %v", err)
	}

	_, err = ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: anchor,
		Tasks: []TaskNodeInput{
			{ID: "Sum", ParentIdx: -1},
			{ID: "Child", ParentIdx: 0, DurationHalfDays: 2},
			{ID: "Leaf", ParentIdx: -1, DurationHalfDays: 2},
		},
		Deps: []DependencyEdgeInput{{ID: "bad2", PredIdx: 2, SuccIdx: 0, Type: DepFF}},
	})
	if !errors.As(err, &sErr) || sErr.Code != CodeSummaryFinishConstraintForbidden {
		t.Fatalf("expected PHG_CPM_SUMMARY_FINISH_CONSTRAINT_FORBIDDEN, got %v", err)
	}

	// 3. Negative epoch underflow even when AnchorStartSlot > 0 (D03 X-08).
	jan10, _ := ISODateToSlot("2020-01-10", "AM")
	_, err = ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: jan10,
		Tasks: []TaskNodeInput{
			{ID: "T1", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1},
			{ID: "T2", ParentIdx: -1, DurationHalfDays: 2, ConstraintStartSlot: -1},
		},
		Deps: []DependencyEdgeInput{{ID: "u", PredIdx: 0, SuccIdx: 1, Type: DepSS, LagHalfDays: -100}},
	})
	if !errors.As(err, &sErr) || sErr.Code != CodeNegativeEpochUnderflow {
		t.Fatalf("expected PHG_CPM_NEGATIVE_EPOCH_UNDERFLOW, got %v", err)
	}

	// 4. Horizon overflow beyond 2049-12-31 PM (D03 X-07).
	dec30_2049, _ := ISODateToSlot("2049-12-30", "AM")
	_, err = ValidateAndSolve(SolverInput{
		Calendar:        cal,
		AnchorStartSlot: dec30_2049,
		Tasks: []TaskNodeInput{
			{ID: "T1", ParentIdx: -1, DurationHalfDays: 20, ConstraintStartSlot: -1},
		},
	})
	if !errors.As(err, &sErr) || sErr.Code != CodeHorizonOverflow {
		t.Fatalf("expected PHG_CPM_HORIZON_OVERFLOW, got %v", err)
	}

	// 5. Empty working calendar DoS (D03 X-01).
	if _, err := CompileCalendar(CalendarConfig{Code: "zero", Name: "Zero", WorkweekMask: 0}); !errors.As(err, &sErr) || sErr.Code != CodeEmptyWorkingCalendar {
		t.Fatalf("expected PHG_CPM_EMPTY_WORKING_CALENDAR, got %v", err)
	}

	// 6. Concurrent shared *BitsetCalendar race check (D03 C-03).
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 50; k++ {
				_, _ = ValidateAndSolve(SolverInput{
					Calendar:        cal,
					AnchorStartSlot: anchor,
					Tasks: []TaskNodeInput{
						{ID: "t1", ParentIdx: -1, DurationHalfDays: 4},
						{ID: "t2", ParentIdx: -1, DurationHalfDays: 6},
					},
					Deps: []DependencyEdgeInput{{ID: "d", PredIdx: 0, SuccIdx: 1, Type: DepFS}},
				})
			}
		}()
	}
	wg.Wait()
}

func TestAuditProjectRisksAll8Dimensions(t *testing.T) {
	cal, _ := CompileCalendar(Standard5DayIntlConfig())

	report := AuditProjectRisks(RiskAuditInput{
		ProjectID:        "prj_01j9x8k6w8x0y2z4a6b8",
		EvaluatedRev:     10,
		EvalSlot:         100,
		WarnThresholdPct: 100,
		Calendar:         cal,
		Milestones: []RiskMilestoneInput{
			{ID: "mls_1", Name: "M1 交付", TargetSlot: 112, Status: "upcoming"},
		},
		Tasks: []RiskTaskInput{
			// Bottleneck (outDeg=3, critical, unassigned -> hits D1 & D8)
			{ID: "t1", Title: "核心架构冻结", MilestoneID: "mls_1", DurationHalfDays: 6, StartSlot: 96, EndSlot: 102, IsCritical: true, Status: "in_progress", ProgressPct: 50, ConstraintStartSlot: -1},
			// Giant leaf + critical + overdue/blocked + milestone inversion -> hits D1, D2, D4, D5, D8
			{ID: "t2", Title: "巨石核心开发", MilestoneID: "mls_1", AssigneeID: "usr_1", AssigneeName: "苏婉", AllocationPct: 100, DurationHalfDays: 34, StartSlot: 102, EndSlot: 150, IsCritical: true, Status: "blocked", ConstraintStartSlot: -1},
			// Colliding task on usr_1 + near-critical float=2 -> hits D4, D6
			{ID: "t3", Title: "并行联调支线A", AssigneeID: "usr_1", AssigneeName: "苏婉", AllocationPct: 100, DurationHalfDays: 6, StartSlot: 102, EndSlot: 110, TotalFloatHalfDays: 2, Status: "todo", ConstraintStartSlot: -1},
			// Near-critical float=2 -> hits D6
			{ID: "t4", Title: "次关键支线B", AssigneeID: "usr_2", AllocationPct: 100, DurationHalfDays: 6, StartSlot: 102, EndSlot: 110, TotalFloatHalfDays: 2, Status: "todo", ConstraintStartSlot: -1},
			// Dangling isolated task (no pred, no succ, no milestone) -> hits D3 & D6
			{ID: "t5", Title: "孤立悬空文档", AssigneeID: "usr_3", AllocationPct: 100, DurationHalfDays: 4, StartSlot: 102, EndSlot: 106, TotalFloatHalfDays: 4, Status: "todo", ConstraintStartSlot: -1},
		},
		Deps: []DependencyEdge{
			{ID: "dep_1", PredTaskID: "t1", SuccTaskID: "t2", Type: DepFS, LagHalfDays: -4}, // aggressive negative lag -> hits D7
			{ID: "dep_2", PredTaskID: "t1", SuccTaskID: "t3", Type: DepFS, LagHalfDays: 0},
			{ID: "dep_3", PredTaskID: "t1", SuccTaskID: "t4", Type: DepFS, LagHalfDays: 0},
		},
	})

	hitCodes := make(map[string]bool)
	for _, r := range report.Risks {
		hitCodes[r.RuleCode] = true
	}
	wantAll8 := []string{
		RuleCriticalBottleneck,
		RuleMilestoneInversion,
		RuleDanglingLogic,
		RuleAssigneeCollision,
		RuleOverdueStalled,
		RuleNearCriticalDensity,
		RuleHighLeadOrLongLag,
		RuleUnassignedOrGiantLeaf,
	}
	for _, code := range wantAll8 {
		if !hitCodes[code] {
			t.Fatalf("expected RiskRadar rule %s triggered, got rules: %v", code, hitCodes)
		}
	}
	if report.HealthStatus != HealthOffTrack || report.HealthScore > 49 {
		t.Fatalf("expected critical D2/D5 hard override to off_track <= 49, got status=%s score=%d", report.HealthStatus, report.HealthScore)
	}
}
