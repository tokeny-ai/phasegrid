package timesheet_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

func TestD09TimesheetWithdrawReopenAndRejectedRecovery(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	ownerRC := reqctx.RequestContext{RequestID: "req_ow", TenantID: f.tntA, ActorID: f.ownerA, PrincipalType: reqctx.PrincipalUserJWT}
	memberRC := reqctx.RequestContext{RequestID: "req_mb", TenantID: f.tntA, ActorID: f.memberA, PrincipalType: reqctx.PrincipalUserJWT}
	prjOwnRC := reqctx.RequestContext{RequestID: "req_pm", TenantID: f.tntA, ActorID: f.prjOwnA, PrincipalType: reqctx.PrincipalUserJWT}

	var mu sync.Mutex
	var captured []events.Event
	f.bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})

	// Seed 2 entries on prjA2 (owned by prjOwnA) in week 2026-04-20.
	e1, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA, ProjectID: f.prjA2, TaskID: f.taskA3,
		Category: timesheet.CategoryProject, WorkDate: "2026-04-20", Minutes: 120, Note: "周一联调",
	})
	if err != nil {
		t.Fatalf("create entry 1: %v", err)
	}
	e2, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA, ProjectID: f.prjA2, TaskID: f.taskA3,
		Category: timesheet.CategoryProject, WorkDate: "2026-04-21", Minutes: 180, Note: "周二联调",
	})
	if err != nil {
		t.Fatalf("create entry 2: %v", err)
	}

	// Submit week -> submitted.
	period, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, "2026-04-20")
	if err != nil || period.Status != timesheet.StatusSubmitted {
		t.Fatalf("submit period: %+v err=%v", period, err)
	}

	// Insert a simulated pending timesheet.submit approval request targeting this period to verify WithdrawPeriod cancels it cleanly.
	now := time.Now().UTC().UnixMilli()
	appReqID := "apr_d09_withdraw_test_01"
	appStepID := "aps_d09_withdraw_test_01"
	targetKey := ext.TimesheetApprovalTargetID(f.memberA, "2026-04-20")
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_approval_requests (
			id, tenant_id, workspace_id, project_id, action, target_type, target_id,
			title, summary, payload_json, requester_id, status, current_step, total_steps,
			executed, execution_note, created_at_ms, updated_at_ms, decided_at_ms
		) VALUES (?, ?, ?, '', ?, 'timesheet_period', ?, '工时提交', '', '{}', ?, 'pending', 1, 1, 0, '', ?, ?, 0)`,
		appReqID, f.tntA, f.wsA, ext.ApprovalActionTimesheetSubmit, targetKey, f.memberA, now, now); err != nil {
		t.Fatalf("seed pending approval request: %v", err)
	}
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_approval_steps (
			id, tenant_id, request_id, step_order, name, approver_ids_json,
			status, decided_by, comment, decided_at_ms
		) VALUES (?, ?, ?, 1, '一级审批', ?, 'pending', '', '', 0)`,
		appStepID, f.tntA, appReqID, `["`+f.ownerA+`"]`); err != nil {
		t.Fatalf("seed pending approval step: %v", err)
	}

	// Non-owner cannot withdraw -> 403.
	if _, err := f.svc.WithdrawPeriod(ctx, ownerRC, f.wsA, period.ID); errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner WithdrawPeriod, got %v", err)
	}

	// Owner withdraws submitted period -> status=draft, submittedAtMs=0, entries=draft, pending approval cancelled.
	withdrawn, err := f.svc.WithdrawPeriod(ctx, memberRC, f.wsA, period.ID)
	if err != nil {
		t.Fatalf("WithdrawPeriod: %v", err)
	}
	if withdrawn.Status != timesheet.StatusDraft || withdrawn.SubmittedAtMs != 0 {
		t.Fatalf("expected draft & submittedAtMs=0, got %+v", withdrawn)
	}
	wk, err := f.svc.GetWeek(ctx, memberRC, f.wsA, "2026-04-20", "")
	if err != nil {
		t.Fatalf("GetWeek after withdraw: %v", err)
	}
	for _, e := range wk.Entries {
		if e.Status != timesheet.StatusDraft {
			t.Fatalf("expected entry %s back to draft, got %s", e.ID, e.Status)
		}
	}
	var appStatus string
	if err := f.db.QueryRowContext(ctx, `SELECT status FROM phg_approval_requests WHERE id = ?`, appReqID).Scan(&appStatus); err != nil || appStatus != "cancelled" {
		t.Fatalf("expected linked pending approval cancelled, got status=%q err=%v", appStatus, err)
	}
	// Withdrawing a draft period again -> 409.
	if _, err := f.svc.WithdrawPeriod(ctx, memberRC, f.wsA, period.ID); errs.FromError(err).HTTPStatus != http.StatusConflict {
		t.Fatalf("expected 409 withdrawing draft period, got %v", err)
	}

	// Re-submit & reject -> test rejected mixed-status normalization while preserving review_comment!
	if _, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, "2026-04-20"); err != nil {
		t.Fatalf("resubmit: %v", err)
	}
	if _, err := f.svc.ReviewPeriod(ctx, prjOwnRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA, PeriodID: period.ID, Decision: timesheet.StatusRejected, Reason: "工时拆解不够细",
	}); err != nil {
		t.Fatalf("reject: %v", err)
	}
	// Updating ONLY e1 must transition period AND e2 (all remaining rejected entries) back to draft, preserving review_comment!
	newMins := 150
	if _, err := f.svc.UpdateEntry(ctx, memberRC, timesheet.UpdateEntryCmd{
		WorkspaceID: f.wsA, EntryID: e1.Entry.ID, Minutes: &newMins,
	}); err != nil {
		t.Fatalf("update rejected e1: %v", err)
	}
	wkAfterEdit, err := f.svc.GetWeek(ctx, memberRC, f.wsA, "2026-04-20", "")
	if err != nil {
		t.Fatalf("GetWeek after editing rejected entry: %v", err)
	}
	if wkAfterEdit.Status != timesheet.StatusDraft || wkAfterEdit.ReviewComment != "工时拆解不够细" {
		t.Fatalf("expected period draft preserving reviewComment, got status=%s comment=%q", wkAfterEdit.Status, wkAfterEdit.ReviewComment)
	}
	for _, e := range wkAfterEdit.Entries {
		if e.Status != timesheet.StatusDraft {
			t.Fatalf("expected ALL entries normalized to draft (no mixed statuses), got %s on %s", e.Status, e.ID)
		}
	}

	// Re-submit -> approve by prjOwnA -> test ReopenPeriod!
	if _, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, "2026-04-20"); err != nil {
		t.Fatalf("resubmit 2: %v", err)
	}
	if _, err := f.svc.ReviewPeriod(ctx, prjOwnRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA, PeriodID: period.ID, Decision: timesheet.StatusApproved, Reason: "确认无误",
	}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// Empty reason -> 422.
	if _, err := f.svc.ReopenPeriod(ctx, prjOwnRC, timesheet.ReopenPeriodCmd{
		WorkspaceID: f.wsA, PeriodID: period.ID, Reason: "  ",
	}); errs.FromError(err).HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on empty reopen reason, got %v", err)
	}
	// Member (non-admin, non-reviewer) -> 403.
	if _, err := f.svc.ReopenPeriod(ctx, memberRC, timesheet.ReopenPeriodCmd{
		WorkspaceID: f.wsA, PeriodID: period.ID, Reason: "我想自己重开",
	}); errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for submitter reopening approved period, got %v", err)
	}
	// Original reviewer (prjOwnA) with active review rights reopens to "rejected" -> succeeds & emits event!
	reopenedRej, err := f.svc.ReopenPeriod(ctx, prjOwnRC, timesheet.ReopenPeriodCmd{
		WorkspaceID: f.wsA, PeriodID: period.ID, Reason: "核算发现多填 1 小时", TargetStatus: timesheet.StatusRejected,
	})
	if err != nil {
		t.Fatalf("ReopenPeriod to rejected: %v", err)
	}
	if reopenedRej.Status != timesheet.StatusRejected || reopenedRej.ReviewComment != "核算发现多填 1 小时" {
		t.Fatalf("unexpected reopened period: %+v", reopenedRej)
	}
	_ = f.bus.Drain(ctx)
	mu.Lock()
	foundReopenEv := false
	for _, ev := range captured {
		if ev.Type == events.TimesheetRejected {
			if p, ok := ev.Payload.(events.TimesheetPeriodPayload); ok && p.Reason == "核算发现多填 1 小时" && p.UserID == f.memberA {
				foundReopenEv = true
			}
		}
	}
	mu.Unlock()
	if !foundReopenEv {
		t.Fatalf("expected domain event notifying submitter on ReopenPeriod")
	}

	// Test deleting the last entry of a rejected period resets period status from rejected -> draft!
	if err := f.svc.DeleteEntry(ctx, memberRC, f.wsA, e1.Entry.ID); err != nil {
		t.Fatalf("delete e1: %v", err)
	}
	if err := f.svc.DeleteEntry(ctx, memberRC, f.wsA, e2.Entry.ID); err != nil {
		t.Fatalf("delete last entry e2: %v", err)
	}
	wkEmpty, err := f.svc.GetWeek(ctx, memberRC, f.wsA, "2026-04-20", "")
	if err != nil {
		t.Fatalf("GetWeek after deleting all entries: %v", err)
	}
	if wkEmpty.Status != timesheet.StatusDraft || len(wkEmpty.Entries) != 0 {
		t.Fatalf("expected empty rejected week reset to draft, got status=%s entries=%d", wkEmpty.Status, len(wkEmpty.Entries))
	}

	// Also test admin reopening approved period back to default "draft" (submitted_at_ms=0).
	if _, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA, ProjectID: f.prjA2, TaskID: f.taskA3,
		Category: timesheet.CategoryProject, WorkDate: "2026-04-22", Minutes: 90,
	}); err != nil {
		t.Fatalf("re-create entry: %v", err)
	}
	if _, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, "2026-04-20"); err != nil {
		t.Fatalf("resubmit 3: %v", err)
	}
	if _, err := f.svc.ReviewPeriod(ctx, ownerRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA, PeriodID: period.ID, Decision: timesheet.StatusApproved,
	}); err != nil {
		t.Fatalf("owner approve: %v", err)
	}
	reopenedDraft, err := f.svc.ReopenPeriod(ctx, ownerRC, timesheet.ReopenPeriodCmd{
		WorkspaceID: f.wsA, PeriodID: period.ID, Reason: "财务退回重填",
	})
	if err != nil || reopenedDraft.Status != timesheet.StatusDraft || reopenedDraft.SubmittedAtMs != 0 || reopenedDraft.ReviewComment != "财务退回重填" {
		t.Fatalf("expected owner reopen to default draft, got %+v err=%v", reopenedDraft, err)
	}
	// Reopening draft period -> 409.
	if _, err := f.svc.ReopenPeriod(ctx, ownerRC, timesheet.ReopenPeriodCmd{
		WorkspaceID: f.wsA, PeriodID: period.ID, Reason: "重复重开",
	}); errs.FromError(err).HTTPStatus != http.StatusConflict {
		t.Fatalf("expected 409 reopening non-approved period, got %v", err)
	}
}
