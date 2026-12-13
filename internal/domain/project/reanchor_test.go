package project

import (
	"context"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
)

const reanchorTodayISO = "2026-12-09"

const reanchorTemplateID = "tpl_01j9x8m4a1b2c3d4e5f6" // rd-agile-release

func intPtr(v int) *int { return &v }

func mustSlot(t *testing.T, iso string) int {
	t.Helper()
	slot, err := cpm.ISODateToSlot(iso, "")
	if err != nil {
		t.Fatalf("ISODateToSlot(%s): %v", iso, err)
	}
	return slot
}

func loadProjectState(t *testing.T, env *testEnv, projectID string) (ProjectDTO, []*Task) {
	t.Helper()
	var prj ProjectDTO
	var tasks []*Task
	err := env.bundle.WithTx(env.ctx, func(ctx context.Context, tx db.Tx) error {
		var err error
		prj, err = env.svc.loadProjectInTx(ctx, tx, env.tenantID, projectID)
		if err != nil {
			return err
		}
		tasks, err = env.svc.loadTasksInTx(ctx, tx, env.tenantID, projectID)
		return err
	})
	if err != nil {
		t.Fatalf("load project state: %v", err)
	}
	return prj, tasks
}

func taskByTitle(t *testing.T, tasks []*Task, title string) *Task {
	t.Helper()
	for _, task := range tasks {
		if task.Title == title {
			return task
		}
	}
	t.Fatalf("task %q not found", title)
	return nil
}

func TestReanchorMovesAPastPlanOntoToday(t *testing.T) {
	env := setupProjectTestEnv(t)
	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "PAST-1",
		Name:            "去年立项的计划",
		AnchorStartDate: "2026-01-05",
		AnchorStartHalf: "AM",
		TemplateID:      reanchorTemplateID,
	})
	if err != nil {
		t.Fatal(err)
	}
	before, beforeTasks := loadProjectState(t, env, prj.ID)
	if before.CalcEndSlot >= mustSlot(t, reanchorTodayISO) {
		t.Fatalf("precondition failed: plan should already be over, end=%d", before.CalcEndSlot)
	}

	report, err := env.svc.ReanchorProjectsToToday(env.ctx, ReanchorOptions{ProjectID: prj.ID, TodayISODate: reanchorTodayISO})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Projects) != 1 || report.Projects[0].Action != "shifted" {
		t.Fatalf("expected one shifted project, got %+v", report.Projects)
	}
	got := report.Projects[0]

	after, afterTasks := loadProjectState(t, env, prj.ID)
	if after.CalcStartSlot < report.TodaySlot {
		t.Fatalf("plan must now start on/after today: start=%d today=%d", after.CalcStartSlot, report.TodaySlot)
	}
	if after.Rev != before.Rev+1 {
		t.Fatalf("expected one rev bump, before=%d after=%d", before.Rev, after.Rev)
	}
	if len(afterTasks) != len(beforeTasks) {
		t.Fatalf("task count changed: %d -> %d", len(beforeTasks), len(afterTasks))
	}
	if got.TasksRescheduled == 0 {
		t.Fatal("expected tasks to be rescheduled")
	}

	// Durations are planned effort and must survive the move; only dates shift.
	for _, task := range afterTasks {
		old := taskByTitle(t, beforeTasks, task.Title)
		if task.DurationHalfDays != old.DurationHalfDays && old.IsSummary == 0 && task.IsSummary == 0 {
			t.Fatalf("leaf task %q duration changed: %d -> %d", task.Title, old.DurationHalfDays, task.DurationHalfDays)
		}
		if task.StartSlot < report.TodaySlot {
			t.Fatalf("task %q still starts before today: %d", task.Title, task.StartSlot)
		}
	}

	// Working-day span is preserved: the move happens in calendar ranks, never in raw slots.
	cal, _, err := env.svc.loadCompiledCalendar(env.ctx, env.tenantID, after.CalendarID)
	if err != nil {
		t.Fatal(err)
	}
	oldSpan := cal.WorkingSlotsBetween(before.CalcStartSlot, before.CalcEndSlot)
	newSpan := cal.WorkingSlotsBetween(after.CalcStartSlot, after.CalcEndSlot)
	if oldSpan != newSpan {
		t.Fatalf("planned working span changed: %d -> %d working half-days", oldSpan, newSpan)
	}

	// A second pass has nothing left to do.
	again, err := env.svc.ReanchorProjectsToToday(env.ctx, ReanchorOptions{ProjectID: prj.ID, TodayISODate: reanchorTodayISO})
	if err != nil {
		t.Fatal(err)
	}
	if again.Projects[0].Action != "up_to_date" {
		t.Fatalf("expected up_to_date on the second pass, got %q", again.Projects[0].Action)
	}
	final, _ := loadProjectState(t, env, prj.ID)
	if final.CalcStartSlot != after.CalcStartSlot || final.Rev != after.Rev {
		t.Fatalf("idempotent pass mutated the project: rev %d -> %d", after.Rev, final.Rev)
	}
}

func TestReanchorSkipsLivePlansUnlessForced(t *testing.T) {
	env := setupProjectTestEnv(t)
	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "LIVE-1",
		Name:            "进行中的计划",
		AnchorStartDate: "2026-11-30",
		AnchorStartHalf: "AM",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateTask(env.ctx, env.ownerRC, CreateTaskCmd{
		ProjectID: prj.ID, Title: "跨今天的长任务", DurationHalfDays: intPtr(60),
	}); err != nil {
		t.Fatal(err)
	}

	report, err := env.svc.ReanchorProjectsToToday(env.ctx, ReanchorOptions{ProjectID: prj.ID, TodayISODate: reanchorTodayISO})
	if err != nil {
		t.Fatal(err)
	}
	if report.Projects[0].Action != "skipped_live" {
		t.Fatalf("expected skipped_live, got %q", report.Projects[0].Action)
	}
	before, _ := loadProjectState(t, env, prj.ID)

	forced, err := env.svc.ReanchorProjectsToToday(env.ctx, ReanchorOptions{ProjectID: prj.ID, TodayISODate: reanchorTodayISO, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if forced.Projects[0].Action != "shifted" {
		t.Fatalf("expected forced shift, got %q", forced.Projects[0].Action)
	}
	after, _ := loadProjectState(t, env, prj.ID)
	if after.CalcStartSlot <= before.CalcStartSlot {
		t.Fatalf("forced shift did not move the plan: %d -> %d", before.CalcStartSlot, after.CalcStartSlot)
	}
}

func TestReanchorDryRunWritesNothing(t *testing.T) {
	env := setupProjectTestEnv(t)
	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "DRY-1",
		Name:            "演练项目",
		AnchorStartDate: "2026-02-02",
		AnchorStartHalf: "AM",
		TemplateID:      reanchorTemplateID,
	})
	if err != nil {
		t.Fatal(err)
	}
	before, beforeTasks := loadProjectState(t, env, prj.ID)

	report, err := env.svc.ReanchorProjectsToToday(env.ctx, ReanchorOptions{ProjectID: prj.ID, TodayISODate: reanchorTodayISO, DryRun: true})
	if err != nil {
		t.Fatalf("dry run must not fail: %v", err)
	}
	if report.Projects[0].Action != "shifted" || !report.DryRun {
		t.Fatalf("expected a reported shift in dry-run mode, got %+v", report.Projects[0])
	}
	if report.Projects[0].NewStartSlot < report.TodaySlot {
		t.Fatalf("dry run should still compute the new range, got %d", report.Projects[0].NewStartSlot)
	}

	after, afterTasks := loadProjectState(t, env, prj.ID)
	if after.AnchorStartSlot != before.AnchorStartSlot || after.CalcStartSlot != before.CalcStartSlot || after.Rev != before.Rev {
		t.Fatalf("dry run persisted changes: anchor %d->%d start %d->%d rev %d->%d",
			before.AnchorStartSlot, after.AnchorStartSlot, before.CalcStartSlot, after.CalcStartSlot, before.Rev, after.Rev)
	}
	for i := range beforeTasks {
		if afterTasks[i].StartSlot != beforeTasks[i].StartSlot {
			t.Fatalf("dry run moved task %q: %d -> %d", beforeTasks[i].Title, beforeTasks[i].StartSlot, afterTasks[i].StartSlot)
		}
	}
}

func TestShiftSlotByWorkRank(t *testing.T) {
	cal := cpm.MustCompileDefaultChinaCalendar()
	today := mustSlot(t, reanchorTodayISO)

	if got := shiftSlotByWorkRank(cal, today, 0); got != today {
		t.Fatalf("zero delta must be a no-op, got %d want %d", got, today)
	}

	// Ten working half-days later is ten working half-days later, whatever weekends lie between.
	target := shiftSlotByWorkRank(cal, today, 10)
	if n := cal.WorkingSlotsBetween(today, target); n != 10 {
		t.Fatalf("expected 10 working half-days between, got %d", n)
	}
	if !cal.IsWorkingSlot(target) {
		t.Fatalf("shifted slot %d must be a working half-day", target)
	}

	// Backwards past the horizon clamps instead of underflowing into negative slots.
	if got := shiftSlotByWorkRank(cal, 4, -100000); got != 0 {
		t.Fatalf("expected clamp to slot 0, got %d", got)
	}
	if got := shiftSlotByWorkRank(cal, today, 1<<20); got <= today {
		t.Fatalf("forward overflow should clamp near the horizon, got %d", got)
	}
	if got := shiftSlotByWorkRank(nil, 42, 7); got != 42 {
		t.Fatalf("nil calendar must be a no-op, got %d", got)
	}
}

func TestReanchorKeepsDurationsAcrossStatutoryHolidays(t *testing.T) {
	env := setupProjectTestEnv(t)
	// 2026-09-28 is a Monday; the next week holds National Day (10-01..10-07 off).
	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "HOL-1",
		Name:            "跨国庆计划",
		AnchorStartDate: "2026-09-28",
		AnchorStartHalf: "AM",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateTask(env.ctx, env.ownerRC, CreateTaskCmd{
		ProjectID: prj.ID, Title: "国庆排期任务", DurationHalfDays: intPtr(6),
	}); err != nil {
		t.Fatal(err)
	}

	report, err := env.svc.ReanchorProjectsToToday(env.ctx, ReanchorOptions{ProjectID: prj.ID, TodayISODate: reanchorTodayISO, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if report.Projects[0].Action != "shifted" {
		t.Fatalf("expected shift, got %q", report.Projects[0].Action)
	}

	_, tasks := loadProjectState(t, env, prj.ID)
	moved := taskByTitle(t, tasks, "国庆排期任务")
	if moved.DurationHalfDays != 6 {
		t.Fatalf("duration must be preserved, got %d", moved.DurationHalfDays)
	}

	prjAfter, _ := loadProjectState(t, env, prj.ID)
	cal, _, err := env.svc.loadCompiledCalendar(env.ctx, env.tenantID, prjAfter.CalendarID)
	if err != nil {
		t.Fatal(err)
	}

	// Six working half-days from the new start must land exactly on the scheduled end.
	if n := cal.WorkingSlotsBetween(moved.StartSlot, moved.EndSlot); n != 6 {
		t.Fatalf("expected 6 working half-days scheduled, got %d (%d..%d)", n, moved.StartSlot, moved.EndSlot)
	}
	if !cal.IsWorkingSlot(moved.StartSlot) {
		t.Fatalf("task must start on a working half-day, got %d", moved.StartSlot)
	}
}
