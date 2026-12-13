package approval_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/service/approval"
)

func errReason(err error) string {
	var ae *errs.AppError
	if errors.As(err, &ae) {
		return ae.Reason
	}
	return ""
}

// emulateOnce installs a hook that applies stmt once, inside the deciding transaction right before its guarded
// UPDATEs. On MySQL a competing transaction can commit exactly there; SQLite's single writer cannot interleave,
// so the competitor's committed effect is written through the same transaction instead.
func emulateOnce(t *testing.T, env *approvalTestEnv, stmt string, args ...any) {
	t.Helper()
	fired := false
	approval.SetBeforeStateWrite(env.appSvc, func(ctx context.Context, tx db.Tx) {
		if fired {
			return
		}
		fired = true
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			t.Errorf("emulate concurrent write: %v", err)
		}
	})
	t.Cleanup(func() { approval.SetBeforeStateWrite(env.appSvc, nil) })
}

func TestConcurrentDecisionOnSameStepIsRejectedAndExecutesOnce(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()
	rcMember := env.rc(env.tntA, env.memberA)
	rcOwner := env.rc(env.tntA, env.ownerA)
	env.enablePolicy(t, approval.ActionBaselineReset, env.ownerA, env.adminA)

	submit := func(title string) *approval.RequestDTO {
		t.Helper()
		req, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
			WorkspaceID: env.wsA,
			ProjectID:   env.prjA,
			Action:      approval.ActionBaselineReset,
			Title:       title,
			Payload:     json.RawMessage(`{"name":"并发基线","setAsActive":true}`),
		})
		if err != nil {
			t.Fatalf("submit %s: %v", title, err)
		}
		return req
	}
	baselineCount := func() int {
		t.Helper()
		list, err := env.prjSvc.ListBaselines(ctx, rcOwner, env.prjA)
		if err != nil {
			t.Fatalf("list baselines: %v", err)
		}
		return len(list)
	}

	// The admin's approval of the same step commits after the owner read it as pending.
	req := submit("并发审批同一节点")
	emulateOnce(t, env, `
		UPDATE phg_approval_steps SET status = 'approved', decided_by = ? WHERE tenant_id = ? AND request_id = ? AND step_order = 1`,
		env.adminA, env.tntA, req.ID)
	_, err := env.appSvc.DecideStep(ctx, rcOwner, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: req.ID, Decision: approval.DecisionApproved, Comment: "同意",
	})
	if httpStatus(err) != http.StatusConflict || errReason(err) != "APPROVAL_STATE_CHANGED" {
		t.Fatalf("expected 409 APPROVAL_STATE_CHANGED for the losing decision, got %v", err)
	}
	if n := baselineCount(); n != 0 {
		t.Fatalf("the losing decision must not execute the action, got %d baselines", n)
	}
	approval.SetBeforeStateWrite(env.appSvc, nil)

	// The real winner decides once; a further decision on the finished step is refused and nothing re-runs.
	if dto := env.approve(t, env.adminA, req.ID); dto.Status != approval.StatusApproved || !dto.Executed {
		t.Fatalf("expected the winning decision to approve and execute, got %+v", dto)
	}
	if _, err := env.appSvc.DecideStep(ctx, rcOwner, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: req.ID, Decision: approval.DecisionApproved, Comment: "同意",
	}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 for a second decision on a decided step, got %v", err)
	}
	if n := baselineCount(); n != 1 {
		t.Fatalf("expected the action to run exactly once, got %d baselines", n)
	}

	// A cancel that commits between the read and the write must win over the approval.
	cancelled := submit("审批与撤销并发")
	emulateOnce(t, env, `UPDATE phg_approval_requests SET status = 'cancelled' WHERE tenant_id = ? AND id = ?`, env.tntA, cancelled.ID)
	if _, err := env.appSvc.DecideStep(ctx, rcOwner, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: cancelled.ID, Decision: approval.DecisionApproved, Comment: "同意",
	}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 when the request was cancelled concurrently, got %v", err)
	}
	if n := baselineCount(); n != 1 {
		t.Fatalf("a cancelled request must not execute, got %d baselines", n)
	}

	// A concurrent delegation of the same step must not be overwritten.
	delegated := submit("转交并发")
	emulateOnce(t, env, `
		UPDATE phg_approval_steps SET approver_ids_json = ? WHERE tenant_id = ? AND request_id = ? AND step_order = 1`,
		`["`+env.adminA+`"]`, env.tntA, delegated.ID)
	if _, err := env.appSvc.DelegateStep(ctx, rcOwner, approval.DelegateCmd{
		WorkspaceID: env.wsA, RequestID: delegated.ID, TargetUserID: env.delegateA,
	}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 for a delegation racing another change of the step, got %v", err)
	}

	// A decision that commits before the cancel's write makes the cancel fail instead of overwriting it.
	emulateOnce(t, env, `UPDATE phg_approval_requests SET status = 'approved' WHERE tenant_id = ? AND id = ?`, env.tntA, delegated.ID)
	if _, err := env.appSvc.CancelRequest(ctx, rcMember, env.wsA, delegated.ID); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 for a cancel racing a final decision, got %v", err)
	}
}

func TestSpecificApproverWithoutWorkspaceWriteRoleCanDecide(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()
	viewer := id.MustNew(id.PrefixUser)
	now := time.Now().UTC().UnixMilli()
	if _, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms)
		VALUES (?, ?, 'viewer@a.cn', '只读审批人', 'active', ?, ?)`, viewer, env.tntA, now, now); err != nil {
		t.Fatalf("seed viewer: %v", err)
	}
	if _, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'viewer', ?, ?)`, env.wsA, viewer, env.tntA, now, now); err != nil {
		t.Fatalf("seed viewer membership: %v", err)
	}
	env.enablePolicy(t, approval.ActionMilestoneSignoff, viewer)

	req, err := env.appSvc.SubmitRequest(ctx, env.rc(env.tntA, env.memberA), approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionMilestoneSignoff,
		TargetID:    env.mlsA,
		Title:       "只读成员审批里程碑",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rcViewer := env.rc(env.tntA, viewer)
	pending, err := env.appSvc.ListRequests(ctx, rcViewer, env.wsA, approval.ScopePendingMe, "")
	if err != nil || len(pending) != 1 || !pending[0].CanDecide {
		t.Fatalf("expected the viewer approver to have 1 decidable pending item, got %+v err=%v", pending, err)
	}
	dto, err := env.appSvc.DecideStep(ctx, rcViewer, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: req.ID, Decision: approval.DecisionApproved, Comment: "验收通过",
	})
	if err != nil || dto.Status != approval.StatusApproved || !dto.Executed {
		t.Fatalf("expected the viewer approver to approve and execute, got %+v err=%v", dto, err)
	}
	var mlsStatus string
	if err := env.bundle.QueryRowContext(ctx, `SELECT status FROM phg_milestones WHERE tenant_id = ? AND id = ?`, env.tntA, env.mlsA).Scan(&mlsStatus); err != nil || mlsStatus != project.MilestoneAchieved {
		t.Fatalf("expected milestone achieved, got %q err=%v", mlsStatus, err)
	}
}

func TestPrivateProjectApproversMustSeeTheProject(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()
	rcOwner := env.rc(env.tntA, env.ownerA)
	privPrj, err := env.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID:      env.wsA,
		Code:             "PRIV2",
		Name:             "保密项目",
		AnchorStartDate:  "2026-05-04",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create private project: %v", err)
	}
	if _, err := env.bundle.ExecContext(ctx, `UPDATE phg_projects SET visibility = 'private' WHERE tenant_id = ? AND id = ?`, env.tntA, privPrj.ID); err != nil {
		t.Fatalf("set private: %v", err)
	}
	submit := func() (*approval.RequestDTO, error) {
		return env.appSvc.SubmitRequest(ctx, rcOwner, approval.SubmitRequestCmd{
			WorkspaceID: env.wsA,
			ProjectID:   privPrj.ID,
			Action:      approval.ActionBaselineReset,
			Title:       "保密项目重设基线",
		})
	}

	// Only non-members configured: the request could never be decided, so submit is refused.
	env.enablePolicy(t, approval.ActionBaselineReset, env.delegateA)
	if _, err := submit(); httpStatus(err) != http.StatusUnprocessableEntity || errReason(err) != "APPROVERS_CANNOT_ACCESS_PROJECT" {
		t.Fatalf("expected 422 APPROVERS_CANNOT_ACCESS_PROJECT, got %v", err)
	}

	// A member approver is kept and the non-member dropped.
	now := time.Now().UTC().UnixMilli()
	if _, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'viewer', ?, ?)`, env.tntA, privPrj.ID, env.memberA, now, now); err != nil {
		t.Fatalf("add project member: %v", err)
	}
	env.enablePolicy(t, approval.ActionBaselineReset, env.delegateA, env.memberA)
	req, err := submit()
	if err != nil {
		t.Fatalf("submit with a member approver: %v", err)
	}
	if got := req.Steps[0].ApproverIDs; len(got) != 1 || got[0] != env.memberA {
		t.Fatalf("expected approvers [memberA], got %v", got)
	}

	// Handing the step to someone outside the private project is refused.
	rcMember := env.rc(env.tntA, env.memberA)
	if _, err := env.appSvc.DelegateStep(ctx, rcMember, approval.DelegateCmd{
		WorkspaceID: env.wsA, RequestID: req.ID, TargetUserID: env.delegateA,
	}); httpStatus(err) != http.StatusUnprocessableEntity || errReason(err) != "DELEGATE_CANNOT_ACCESS_PROJECT" {
		t.Fatalf("expected 422 DELEGATE_CANNOT_ACCESS_PROJECT, got %v", err)
	}

	// An approver who lost project membership after submission can still open and decide the request.
	if _, err := env.bundle.ExecContext(ctx, `DELETE FROM phg_project_members WHERE tenant_id = ? AND project_id = ? AND user_id = ?`, env.tntA, privPrj.ID, env.memberA); err != nil {
		t.Fatalf("remove project member: %v", err)
	}
	if got, err := env.appSvc.GetRequest(ctx, rcMember, env.wsA, req.ID); err != nil || !got.CanDecide {
		t.Fatalf("expected the current approver to open the request, got %+v err=%v", got, err)
	}
	if dto, err := env.appSvc.DecideStep(ctx, rcMember, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: req.ID, Decision: approval.DecisionApproved, Comment: "同意",
	}); err != nil || dto.Status != approval.StatusApproved {
		t.Fatalf("expected the current approver to decide, got %+v err=%v", dto, err)
	}
	// Once decided they are no longer a current approver, so visibility applies again.
	if _, err := env.appSvc.GetRequest(ctx, rcMember, env.wsA, req.ID); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 once the former approver has no current step, got %v", err)
	}
}
