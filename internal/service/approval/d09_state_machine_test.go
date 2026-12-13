package approval_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/approval"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

func TestD09ApprovalDelegateRetryCancelAndPolicyDisable(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()

	rcOwner := env.rc(env.tntA, env.ownerA)
	rcAdmin := env.rc(env.tntA, env.adminA)
	rcMember := env.rc(env.tntA, env.memberA)
	rcPrjOwner := env.rc(env.tntA, env.prjOwnerA)

	// Seed a workspace viewer user to test viewer self-submit & self-cancel of timesheet.submit!
	viewerID := id.MustNew(id.PrefixUser)
	now := time.Now().UTC().UnixMilli()
	if _, err := env.bundle.ExecContext(ctx, `INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'viewer@a.cn', '只读成员', 'active', ?, ?)`,
		viewerID, env.tntA, now, now); err != nil {
		t.Fatalf("seed viewer user: %v", err)
	}
	if _, err := env.bundle.ExecContext(ctx, `INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'viewer', ?, ?)`,
		env.wsA, viewerID, env.tntA, now, now); err != nil {
		t.Fatalf("seed viewer membership: %v", err)
	}
	rcViewer := env.rc(env.tntA, viewerID)

	// 1. P0-4: DelegateStep rejects delegating to requester (422 DELEGATE_TO_REQUESTER_FORBIDDEN)
	// and rejects delegating to an existing step approver (422 DELEGATE_ALREADY_APPROVER).
	if _, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID: env.wsA,
		Action:      approval.ActionProjectComplete,
		Enabled:     true,
		Steps: []approval.PolicyStepSpec{
			{StepOrder: 1, Name: "一级审批", ApproverRule: approval.RuleSpecificUsers, ApproverUserIDs: []string{env.ownerA, env.adminA}},
			{StepOrder: 2, Name: "二级审批", ApproverRule: approval.RuleSpecificUsers, ApproverUserIDs: []string{env.delegateA}},
		},
	}); err != nil {
		t.Fatalf("upsert policy: %v", err)
	}
	// Make prjOwnerA manager on prjA so they can submit project.complete.
	if _, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_by, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'manager', ?, ?, ?)`,
		env.tntA, env.prjA, env.prjOwnerA, env.ownerA, now, now); err != nil {
		t.Fatalf("grant manager: %v", err)
	}

	req1, err := env.appSvc.SubmitRequest(ctx, rcPrjOwner, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionProjectComplete,
		Title:       "结项申请",
		Payload:     json.RawMessage(`{"forceCompleteUnfinished":false}`),
	})
	if err != nil {
		t.Fatalf("submit project.complete: %v", err)
	}

	// Delegate to requester -> 422 DELEGATE_TO_REQUESTER_FORBIDDEN!
	if _, err := env.appSvc.DelegateStep(ctx, rcOwner, approval.DelegateCmd{
		WorkspaceID: env.wsA, RequestID: req1.ID, TargetUserID: env.prjOwnerA,
	}); httpStatus(err) != http.StatusUnprocessableEntity || errs.FromError(err).Reason != "DELEGATE_TO_REQUESTER_FORBIDDEN" {
		t.Fatalf("expected 422 DELEGATE_TO_REQUESTER_FORBIDDEN, got %v", err)
	}
	// Delegate to already-listed approver (adminA) -> 422 DELEGATE_ALREADY_APPROVER!
	if _, err := env.appSvc.DelegateStep(ctx, rcOwner, approval.DelegateCmd{
		WorkspaceID: env.wsA, RequestID: req1.ID, TargetUserID: env.adminA,
	}); httpStatus(err) != http.StatusUnprocessableEntity || errs.FromError(err).Reason != "DELEGATE_ALREADY_APPROVER" {
		t.Fatalf("expected 422 DELEGATE_ALREADY_APPROVER, got %v", err)
	}
	// Valid delegate to memberA records delegation note cleanly!
	delegated, err := env.appSvc.DelegateStep(ctx, rcOwner, approval.DelegateCmd{
		WorkspaceID: env.wsA, RequestID: req1.ID, TargetUserID: env.memberA, Comment: "请代为审批",
	})
	if err != nil {
		t.Fatalf("valid delegate: %v", err)
	}
	if !strings.Contains(delegated.Steps[0].Comment, "请代为审批") || !strings.Contains(delegated.Steps[0].Comment, "转交") {
		t.Fatalf("expected delegation note on step comment, got %q", delegated.Steps[0].Comment)
	}

	// 2. P1-4: CancelRequest marks non-terminal steps as cancelled (projected) & records decided metadata;
	// viewer can submit & self-cancel own timesheet.submit request!
	cancelled, err := env.appSvc.CancelRequest(ctx, rcPrjOwner, env.wsA, req1.ID)
	if err != nil {
		t.Fatalf("cancel multi-step request: %v", err)
	}
	if cancelled.Status != approval.StatusCancelled || len(cancelled.Steps) != 2 {
		t.Fatalf("unexpected cancelled request: %+v", cancelled)
	}
	for _, st := range cancelled.Steps {
		if st.Status != approval.StepCancelled || st.DecidedBy != env.prjOwnerA || st.DecidedAtMs == 0 {
			t.Fatalf("expected non-terminal step projected as cancelled with decided metadata, got %+v", st)
		}
	}

	// Viewer submits and self-cancels a timesheet.submit approval request without needing task:write!
	if _, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID: env.wsA, Action: approval.ActionTimesheetSubmit, Enabled: true, ApproverRule: approval.RuleWorkspaceAdmins,
	}); err != nil {
		t.Fatalf("enable timesheet policy: %v", err)
	}
	tsReq, err := env.appSvc.SubmitRequest(ctx, rcViewer, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		Action:      approval.ActionTimesheetSubmit,
		Title:       "只读成员工时提交",
		Payload:     json.RawMessage(`{"weekStart":"2026-04-20"}`),
	})
	if err != nil {
		t.Fatalf("viewer submit timesheet.submit: %v", err)
	}
	if !tsReq.CanCancel {
		t.Fatalf("expected viewer CanCancel=true for own timesheet.submit request")
	}
	tsCancelled, err := env.appSvc.CancelRequest(ctx, rcViewer, env.wsA, tsReq.ID)
	if err != nil || tsCancelled.Status != approval.StatusCancelled || tsCancelled.Steps[0].Status != approval.StepCancelled {
		t.Fatalf("viewer cancel own timesheet.submit failed: %+v err=%v", tsCancelled, err)
	}

	// 3. P1-5: UpsertPolicy toggle-off returns PendingCount and optionally cancels pending requests!
	tsReq2, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		Action:      approval.ActionTimesheetSubmit,
		Title:       "待取消工时审批",
		Payload:     json.RawMessage(`{"weekStart":"2026-04-27"}`),
	})
	if err != nil {
		t.Fatalf("submit tsReq2: %v", err)
	}
	polOffKeep, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID: env.wsA, Action: approval.ActionTimesheetSubmit, Enabled: false, CancelPending: false,
	})
	if err != nil || polOffKeep.PendingCount != 1 || polOffKeep.CancelledCount != 0 {
		t.Fatalf("expected PendingCount=1 CancelledCount=0 when CancelPending=false, got %+v err=%v", polOffKeep, err)
	}
	polOffCancel, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID: env.wsA, Action: approval.ActionTimesheetSubmit, Enabled: false, CancelPending: true,
	})
	if err != nil || polOffCancel.PendingCount != 0 || polOffCancel.CancelledCount != 1 {
		t.Fatalf("expected PendingCount=0 CancelledCount=1 when CancelPending=true, got %+v err=%v", polOffCancel, err)
	}
	gotTsReq2, err := env.appSvc.GetRequest(ctx, rcOwner, env.wsA, tsReq2.ID)
	if err != nil || gotTsReq2.Status != approval.StatusCancelled || gotTsReq2.Steps[0].Status != approval.StepCancelled {
		t.Fatalf("expected tsReq2 and steps cancelled on policy disable, got %+v err=%v", gotTsReq2, err)
	}

	// 4. P0-5: Post-approval execution failure stores _executionError and RetryExecute recovers it cleanly!
	// Use timesheet.submit on an empty week (no entries yet) so post-approval SubmitPeriod fails with EMPTY_TIMESHEET_WEEK,
	// then log an entry and call RetryExecute -> succeeds!
	if _, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID: env.wsA, Action: approval.ActionTimesheetSubmit, Enabled: true, ApproverRule: approval.RuleWorkspaceAdmins,
	}); err != nil {
		t.Fatalf("re-enable timesheet policy: %v", err)
	}
	failReq, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		Action:      approval.ActionTimesheetSubmit,
		Title:       "空周工时审批重试测试",
		Payload:     json.RawMessage(`{"weekStart":"2026-05-04"}`),
	})
	if err != nil {
		t.Fatalf("submit failReq: %v", err)
	}
	approvedFail, err := env.appSvc.DecideStep(ctx, rcAdmin, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: failReq.ID, Decision: approval.DecisionApproved, Comment: "同意",
	})
	if err != nil {
		t.Fatalf("DecideStep should succeed recording executionError: %v", err)
	}
	if approvedFail.Status != approval.StatusApproved || approvedFail.Executed || approvedFail.ExecutionError == "" {
		t.Fatalf("expected approved with executed=false and non-empty executionError, got %+v", approvedFail)
	}
	// Unrelated member (prjOwnerA) cannot retry-execute -> 403.
	if _, err := env.appSvc.RetryExecute(ctx, rcPrjOwner, env.wsA, failReq.ID); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for unrelated user RetryExecute, got %v", err)
	}
	// Retry while week is still empty -> returns error and keeps executed=false.
	if _, err := env.appSvc.RetryExecute(ctx, rcMember, env.wsA, failReq.ID); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 on still-failing RetryExecute, got %v", err)
	}
	// Now log a timesheet entry for memberA in 2026-05-04 week and retry-execute!
	if _, err := env.tsSvc.CreateOrUpsertEntry(ctx, rcMember, timesheet.CreateEntryCmd{
		WorkspaceID: env.wsA, Category: timesheet.CategoryMeeting, WorkDate: "2026-05-04", Minutes: 60, Note: "补填工时",
	}); err != nil {
		t.Fatalf("create entry before retry: %v", err)
	}
	retried, err := env.appSvc.RetryExecute(ctx, rcMember, env.wsA, failReq.ID)
	if err != nil {
		t.Fatalf("RetryExecute after fix: %v", err)
	}
	if !retried.Executed || retried.ExecutionError != "" {
		t.Fatalf("expected executed=true and cleared executionError after RetryExecute, got %+v", retried)
	}
	// Second RetryExecute on already-executed request -> 409.
	if _, err := env.appSvc.RetryExecute(ctx, rcAdmin, env.wsA, failReq.ID); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 retrying already-executed approval, got %v", err)
	}

	// Keep project package referenced cleanly for future scenarios.
	_ = project.ProjectCompleted
}
