package taskcollab_test

import (
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
)

// Verifies that when project.DomainService synchronously updates actual_start_slot / actual_end_slot
// inside TransitionTaskStatus, AutoFillActualDatesOnStatusChange is a pure no-op (changed=false, zero rev bump),
// eliminating P0 Ctrl+Z self-sabotage. Also verifies fallback rollback cleanup when done -> in_review leaves stale actual_end_slot.
func TestAutoFillNoOpWhenDomainServiceSyncedAndRollbackCleanup(t *testing.T) {
	env := setupTestEnv(t)
	prjSvc := project.NewService(project.ServiceDeps{
		DB:      env.db,
		NowFunc: func() int64 { return env.nowMs },
	})
	rc := rcFor(env.tntA, env.wsA, env.ownerA, "owner")

	// 1. DomainService transitions todo -> in_progress synchronously filling actual_start_slot.
	delta, err := prjSvc.TransitionTaskStatus(env.ctx, rc, project.TransitionTaskCmd{
		ProjectID: env.prjA, TaskID: env.taskA, TargetStatus: project.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("TransitionTaskStatus in_progress: %v", err)
	}
	revAfterInProgress := delta.NewRev

	newRev, changed, err := env.svc.AutoFillActualDatesOnStatusChange(env.ctx, events.Event{
		Type:       events.TaskStatusChanged,
		TenantID:   env.tntA,
		ProjectID:  env.prjA,
		TargetType: events.TargetTask,
		TargetID:   env.taskA,
		Changes:    map[string]events.Change{events.TaskFieldStatus: {Before: project.StatusTodo, After: project.StatusInProgress}},
	})
	if err != nil || changed || newRev != 0 {
		t.Fatalf("expected no-op (changed=false, newRev=0) after DomainService synced actual_start_slot, got rev=%d changed=%v err=%v", newRev, changed, err)
	}
	var dbRev int64
	if err := env.db.QueryRowContext(env.ctx, `SELECT rev FROM phg_projects WHERE id = ?`, env.prjA).Scan(&dbRev); err != nil || dbRev != revAfterInProgress {
		t.Fatalf("expected project rev unchanged at %d, got %d (err=%v)", revAfterInProgress, dbRev, err)
	}

	// 2. DomainService transitions in_progress -> done synchronously filling actual_end_slot.
	delta2, err := prjSvc.TransitionTaskStatus(env.ctx, rc, project.TransitionTaskCmd{
		ProjectID: env.prjA, TaskID: env.taskA, TargetStatus: project.StatusDone,
	})
	if err != nil {
		t.Fatalf("TransitionTaskStatus done: %v", err)
	}
	newRev, changed, err = env.svc.AutoFillActualDatesOnStatusChange(env.ctx, events.Event{
		Type:       events.TaskStatusChanged,
		TenantID:   env.tntA,
		ProjectID:  env.prjA,
		TargetType: events.TargetTask,
		TargetID:   env.taskA,
		Changes:    map[string]events.Change{events.TaskFieldStatus: {Before: project.StatusInProgress, After: project.StatusDone}},
	})
	if err != nil || changed || newRev != 0 {
		t.Fatalf("expected no-op after DomainService synced actual_end_slot, got rev=%d changed=%v err=%v", newRev, changed, err)
	}
	if err := env.db.QueryRowContext(env.ctx, `SELECT rev FROM phg_projects WHERE id = ?`, env.prjA).Scan(&dbRev); err != nil || dbRev != delta2.NewRev {
		t.Fatalf("expected project rev unchanged at %d, got %d", delta2.NewRev, dbRev)
	}

	// 3. Simulate a raw status rollback done -> in_review with stale actual_end_slot: AutoFill cleans actual_end_slot = NULL!
	if _, err := env.db.ExecContext(env.ctx, `UPDATE phg_tasks SET status = 'in_review' WHERE id = ?`, env.taskA); err != nil {
		t.Fatal(err)
	}
	_, changed, err = env.svc.AutoFillActualDatesOnStatusChange(env.ctx, events.Event{
		Type:       events.TaskStatusChanged,
		TenantID:   env.tntA,
		ProjectID:  env.prjA,
		TargetType: events.TargetTask,
		TargetID:   env.taskA,
		Changes:    map[string]events.Change{events.TaskFieldStatus: {Before: project.StatusDone, After: project.StatusInReview}},
	})
	if err != nil || !changed {
		t.Fatalf("expected rollback cleanup to clear stale actual_end_slot, got changed=%v err=%v", changed, err)
	}
	var actEnd *int
	if err := env.db.QueryRowContext(env.ctx, `SELECT actual_end_slot FROM phg_tasks WHERE id = ?`, env.taskA).Scan(&actEnd); err != nil {
		t.Fatal(err)
	}
	if actEnd != nil {
		t.Fatalf("expected actual_end_slot cleared to NULL, got %d", *actEnd)
	}
}
