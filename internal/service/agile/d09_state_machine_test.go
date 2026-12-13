package agile_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/agile"
)

func TestD09AgileRevertReopenAndClosedSprintMeta(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rcA := reqctx.RequestContext{RequestID: "req_ag", TenantID: f.tntA, ActorID: f.usrA, PrincipalType: reqctx.PrincipalUserJWT}

	sp1, err := f.svc.CreateSprint(ctx, rcA, f.prjA, agile.CreateSprintCmd{
		Name: "Sprint 1", StartDate: "2026-05-01", EndDate: "2026-05-14", CapacityPoints: 30,
	})
	if err != nil {
		t.Fatalf("create sprint 1: %v", err)
	}
	sp2, err := f.svc.CreateSprint(ctx, rcA, f.prjA, agile.CreateSprintCmd{
		Name: "Sprint 2", StartDate: "2026-05-15", EndDate: "2026-05-28", CapacityPoints: 30,
	})
	if err != nil {
		t.Fatalf("create sprint 2: %v", err)
	}

	pts5, pts8 := 5, 8
	if _, err := f.svc.AddSprintItem(ctx, rcA, f.prjA, sp1.ID, f.taskA1, agile.UpsertSprintItemCmd{StoryPoints: &pts5}); err != nil {
		t.Fatalf("add taskA1: %v", err)
	}
	if _, err := f.svc.AddSprintItem(ctx, rcA, f.prjA, sp1.ID, f.taskA2, agile.UpsertSprintItemCmd{StoryPoints: &pts8}); err != nil {
		t.Fatalf("add taskA2: %v", err)
	}

	// 1. RevertSprintToPlanning: non-active -> 409; active -> reverts to planning, deletes snapshots, preserves items!
	if _, err := f.svc.RevertSprintToPlanning(ctx, rcA, f.prjA, sp1.ID); errs.FromError(err).HTTPStatus != http.StatusConflict {
		t.Fatalf("expected 409 reverting planning sprint, got %v", err)
	}
	if _, err := f.svc.StartSprint(ctx, rcA, f.prjA, sp1.ID); err != nil {
		t.Fatalf("start sprint 1: %v", err)
	}
	reverted, err := f.svc.RevertSprintToPlanning(ctx, rcA, f.prjA, sp1.ID)
	if err != nil {
		t.Fatalf("RevertSprintToPlanning: %v", err)
	}
	if reverted.Status != agile.StatusPlanning || reverted.StartedAtMs != 0 || reverted.TotalTasks != 2 || reverted.TotalPoints != 13 {
		t.Fatalf("expected planning sprint with preserved items, got %+v", reverted)
	}
	var snapCnt int
	if err := f.bundle.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_sprint_snapshots WHERE sprint_id = ?`, sp1.ID).Scan(&snapCnt); err != nil || snapCnt != 0 {
		t.Fatalf("expected snapshots deleted after revert, got %d err=%v", snapCnt, err)
	}

	// 2. Restart sp1, mark taskA1 done, close sp1 rolling unfinished taskA2 into sp2 (planning).
	if _, err := f.svc.StartSprint(ctx, rcA, f.prjA, sp1.ID); err != nil {
		t.Fatalf("restart sprint 1: %v", err)
	}
	if _, err := f.bundle.ExecContext(ctx, `UPDATE phg_tasks SET status = 'done' WHERE id = ?`, f.taskA1); err != nil {
		t.Fatalf("mark taskA1 done: %v", err)
	}
	closeRes, err := f.svc.CloseSprint(ctx, rcA, f.prjA, sp1.ID, agile.CloseSprintCmd{
		UnfinishedAction: agile.UnfinishedActionNextSprint, NextSprintID: sp2.ID,
	})
	if err != nil || closeRes.MovedCount != 1 {
		t.Fatalf("close sprint 1: %+v err=%v", closeRes, err)
	}
	// Advance clock so subsequent edits after sprint close carry distinct timestamps from closed_at_ms.
	f.mu.Lock()
	f.nowMs += 60_000
	f.mu.Unlock()

	// 3. P0-3: Closed-sprint task metadata editing & reopened task reassignment!
	metaDone, err := f.svc.GetTaskAgileMeta(ctx, rcA, f.prjA, f.taskA1)
	if err != nil {
		t.Fatalf("GetTaskAgileMeta done: %v", err)
	}
	if metaDone.SprintID != sp1.ID || metaDone.SprintStatus != agile.StatusClosed || metaDone.CanReassignSprint {
		t.Fatalf("expected closed done task CanReassignSprint=false, got %+v", metaDone)
	}
	// Editing storyPoints/bugSeverity with SprintID omitted OR unchanged MUST succeed!
	pts13 := 13
	sev := agile.BugSeverityMajor
	upd1, err := f.svc.UpdateTaskAgileMeta(ctx, rcA, f.prjA, f.taskA1, agile.UpdateTaskAgileMetaCmd{
		StoryPoints: &pts13, BugSeverity: &sev,
	})
	if err != nil || upd1.StoryPoints != 13 || upd1.BugSeverity != agile.BugSeverityMajor || upd1.SprintID != sp1.ID {
		t.Fatalf("editing meta with nil SprintID on closed-sprint task must succeed: %+v err=%v", upd1, err)
	}
	sameSprint := sp1.ID
	pts21 := 21
	upd2, err := f.svc.UpdateTaskAgileMeta(ctx, rcA, f.prjA, f.taskA1, agile.UpdateTaskAgileMetaCmd{
		SprintID: &sameSprint, StoryPoints: &pts21,
	})
	if err != nil || upd2.StoryPoints != 21 || upd2.SprintID != sp1.ID {
		t.Fatalf("editing meta with unchanged closed SprintID must succeed: %+v err=%v", upd2, err)
	}
	// Moving a done task OUT of a closed sprint -> 409 SPRINT_CLOSED_IMMUTABLE.
	empty := ""
	if _, err := f.svc.UpdateTaskAgileMeta(ctx, rcA, f.prjA, f.taskA1, agile.UpdateTaskAgileMetaCmd{
		SprintID: &empty,
	}); errs.FromError(err).HTTPStatus != http.StatusConflict || errs.FromError(err).Reason != "SPRINT_CLOSED_IMMUTABLE" {
		t.Fatalf("expected 409 SPRINT_CLOSED_IMMUTABLE moving done task out of closed sprint, got %v", err)
	}
	// Assigning backlog taskA3 INTO closed sprint sp1 -> 409 SPRINT_CLOSED_IMMUTABLE.
	if _, err := f.svc.UpdateTaskAgileMeta(ctx, rcA, f.prjA, f.taskA3, agile.UpdateTaskAgileMetaCmd{
		SprintID: &sameSprint,
	}); errs.FromError(err).HTTPStatus != http.StatusConflict || errs.FromError(err).Reason != "SPRINT_CLOSED_IMMUTABLE" {
		t.Fatalf("expected 409 SPRINT_CLOSED_IMMUTABLE assigning into closed sprint, got %v", err)
	}
	// Reopen taskA1 (status != done) -> CanReassignSprint becomes true, moving to Backlog succeeds!
	if _, err := f.bundle.ExecContext(ctx, `UPDATE phg_tasks SET status = 'in_progress' WHERE id = ?`, f.taskA1); err != nil {
		t.Fatalf("reopen taskA1: %v", err)
	}
	metaReopened, err := f.svc.GetTaskAgileMeta(ctx, rcA, f.prjA, f.taskA1)
	if err != nil || !metaReopened.CanReassignSprint {
		t.Fatalf("expected CanReassignSprint=true for reopened task, got %+v err=%v", metaReopened, err)
	}
	movedToBacklog, err := f.svc.UpdateTaskAgileMeta(ctx, rcA, f.prjA, f.taskA1, agile.UpdateTaskAgileMetaCmd{
		SprintID: &empty,
	})
	if err != nil || movedToBacklog.SprintID != "" || movedToBacklog.StoryPoints != 21 {
		t.Fatalf("expected reopened task moved to backlog preserving storyPoints, got %+v err=%v", movedToBacklog, err)
	}

	// 4. ReopenSprint: blocked when another sprint is active; succeeds with RestoreRollover pulling taskA2 back from sp2!
	if _, err := f.svc.StartSprint(ctx, rcA, f.prjA, sp2.ID); err != nil {
		t.Fatalf("start sp2: %v", err)
	}
	if _, err := f.svc.ReopenSprint(ctx, rcA, f.prjA, sp1.ID, agile.ReopenSprintCmd{RestoreRollover: true}); errs.FromError(err).HTTPStatus != http.StatusConflict || errs.FromError(err).Reason != "ACTIVE_SPRINT_EXISTS" {
		t.Fatalf("expected 409 ACTIVE_SPRINT_EXISTS reopening sp1 while sp2 active, got %v", err)
	}
	// Revert sp2 back to planning so no sprint is active, then reopen sp1 with RestoreRollover=true!
	if _, err := f.svc.RevertSprintToPlanning(ctx, rcA, f.prjA, sp2.ID); err != nil {
		t.Fatalf("revert sp2: %v", err)
	}
	reopenRes, err := f.svc.ReopenSprint(ctx, rcA, f.prjA, sp1.ID, agile.ReopenSprintCmd{RestoreRollover: true})
	if err != nil {
		t.Fatalf("ReopenSprint: %v", err)
	}
	if reopenRes.Sprint.Status != agile.StatusActive || reopenRes.Sprint.ClosedAtMs != 0 || reopenRes.RestoredCount != 1 {
		t.Fatalf("expected active sp1 with restoredCount=1, got %+v", reopenRes)
	}
	// Verify taskA2 is back in sp1 and no longer in sp2!
	metaA2, err := f.svc.GetTaskAgileMeta(ctx, rcA, f.prjA, f.taskA2)
	if err != nil || metaA2.SprintID != sp1.ID {
		t.Fatalf("expected taskA2 restored to sp1, got %+v err=%v", metaA2, err)
	}
	// Reopening an already-active sprint -> 409.
	if _, err := f.svc.ReopenSprint(ctx, rcA, f.prjA, sp1.ID, agile.ReopenSprintCmd{}); errs.FromError(err).HTTPStatus != http.StatusConflict {
		t.Fatalf("expected 409 reopening active sprint, got %v", err)
	}
}
