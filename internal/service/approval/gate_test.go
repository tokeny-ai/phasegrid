package approval_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/approval"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

func (e *approvalTestEnv) enablePolicy(t *testing.T, action string, approverIDs ...string) {
	t.Helper()
	if _, err := e.appSvc.UpsertPolicy(context.Background(), e.rc(e.tntA, e.ownerA), approval.UpsertPolicyCmd{
		WorkspaceID:     e.wsA,
		Action:          action,
		Enabled:         true,
		ApproverRule:    approval.RuleSpecificUsers,
		ApproverUserIDs: approverIDs,
	}); err != nil {
		t.Fatalf("enable %s policy: %v", action, err)
	}
}

func (e *approvalTestEnv) approve(t *testing.T, approverID, requestID string) *approval.RequestDTO {
	t.Helper()
	dto, err := e.appSvc.DecideStep(context.Background(), e.rc(e.tntA, approverID), approval.DecideCmd{
		WorkspaceID: e.wsA, RequestID: requestID, Decision: approval.DecisionApproved, Comment: "同意",
	})
	if err != nil {
		t.Fatalf("approve %s: %v", requestID, err)
	}
	return dto
}

func (e *approvalTestEnv) countRows(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.bundle.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return n
}

func pendingRequest(t *testing.T, err error) *approval.RequestDTO {
	t.Helper()
	pending, ok := ext.AsApprovalPending(err)
	if !ok {
		t.Fatalf("expected the action to be held for approval, got %v", err)
	}
	req, ok := pending.Request.(*approval.RequestDTO)
	if !ok || req.Status != approval.StatusPending || req.ID != pending.RequestID {
		t.Fatalf("expected a pending approval request, got %+v", pending.Request)
	}
	return req
}

func TestPolicyHoldsProjectCompletionUntilApprovedAndRunsItOnce(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()
	rcAdmin := env.rc(env.tntA, env.adminA)
	rcOwner := env.rc(env.tntA, env.ownerA)

	// No policy: behaviour unchanged, a re-baseline is captured directly.
	for _, name := range []string{"基线 V1", "基线 V2"} {
		if _, err := env.prjSvc.CaptureBaseline(ctx, rcAdmin, project.CaptureBaselineCmd{ProjectID: env.prjA, Name: name, SetAsActive: true}); err != nil {
			t.Fatalf("capture %s without policy: %v", name, err)
		}
	}
	if bsls, err := env.prjSvc.ListBaselines(ctx, rcAdmin, env.prjA); err != nil || len(bsls) != 2 {
		t.Fatalf("expected 2 directly captured baselines, got %d err=%v", len(bsls), err)
	}

	env.enablePolicy(t, approval.ActionProjectComplete, env.ownerA)
	complete := project.TransitionProjectCmd{ProjectID: env.prjA, TargetStatus: project.ProjectCompleted, ForceCompleteUnfinished: true}
	_, err := env.prjSvc.TransitionProjectStatus(ctx, rcAdmin, complete)
	req := pendingRequest(t, err)
	if req.Action != approval.ActionProjectComplete || req.TargetID != env.prjA || req.RequesterID != env.adminA {
		t.Fatalf("unexpected approval request %+v", req)
	}
	if prj, _ := env.prjSvc.GetProject(ctx, rcAdmin, env.prjA); prj.Status != project.ProjectActive {
		t.Fatalf("held completion must not change the project, status=%s", prj.Status)
	}
	// Retrying while the request is open reuses it instead of piling up duplicates.
	_, err = env.prjSvc.TransitionProjectStatus(ctx, rcAdmin, complete)
	if again := pendingRequest(t, err); again.ID != req.ID {
		t.Fatalf("expected the open request %s to be reused, got %s", req.ID, again.ID)
	}

	done := env.approve(t, env.ownerA, req.ID)
	if !done.Executed {
		t.Fatalf("expected the approved completion to execute, note=%q", done.ExecutionNote)
	}
	if prj, _ := env.prjSvc.GetProject(ctx, rcAdmin, env.prjA); prj.Status != project.ProjectCompleted {
		t.Fatalf("expected completed project after approval, got %s", prj.Status)
	}

	// Replaying the approved request cannot run the action a second time.
	if _, err := env.prjSvc.TransitionProjectStatus(ctx, rcOwner, project.TransitionProjectCmd{ProjectID: env.prjA, TargetStatus: project.ProjectActive}); err != nil {
		t.Fatalf("reopen project: %v", err)
	}
	sysRC := rcOwner
	sysRC.PrincipalType = reqctx.PrincipalSystem
	if _, err := env.prjSvc.TransitionProjectStatus(approval.WithApprovedExecution(ctx, req.ID), sysRC, complete); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 when replaying an executed approval, got %v", err)
	}
	if prj, _ := env.prjSvc.GetProject(ctx, rcAdmin, env.prjA); prj.Status != project.ProjectActive {
		t.Fatalf("replayed approval must not complete the project again, status=%s", prj.Status)
	}
}

func TestPolicyHoldsDeleteMilestoneSignoffAndTimesheetSubmit(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()
	rcOwner := env.rc(env.tntA, env.ownerA)
	rcMember := env.rc(env.tntA, env.memberA)

	// project.delete: the deletion only happens through the approved request.
	doomed, err := env.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID: env.wsA, Code: "DEL1", Name: "待删除项目", AnchorStartDate: "2026-05-04", StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	env.enablePolicy(t, approval.ActionProjectDelete, env.adminA)
	delReq := pendingRequest(t, env.prjSvc.DeleteProject(ctx, rcOwner, doomed.ID, "confirm-token"))
	if _, err := env.prjSvc.GetProject(ctx, rcOwner, doomed.ID); err != nil {
		t.Fatalf("held deletion must keep the project: %v", err)
	}
	if done := env.approve(t, env.adminA, delReq.ID); !done.Executed {
		t.Fatalf("expected approved deletion to execute, note=%q", done.ExecutionNote)
	}
	if _, err := env.prjSvc.GetProject(ctx, rcOwner, doomed.ID); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected the project to be deleted after approval, got %v", err)
	}

	// milestone.signoff
	env.enablePolicy(t, approval.ActionMilestoneSignoff, env.ownerA)
	achieved := project.MilestoneAchieved
	_, err = env.prjSvc.UpdateMilestone(ctx, rcMember, project.UpdateMilestoneCmd{ProjectID: env.prjA, MilestoneID: env.mlsA, Status: &achieved})
	mlsReq := pendingRequest(t, err)
	mlsStatus := `SELECT COUNT(1) FROM phg_milestones WHERE tenant_id = ? AND id = ? AND status = 'achieved'`
	if env.countRows(t, mlsStatus, env.tntA, env.mlsA) != 0 {
		t.Fatal("held sign-off must not mark the milestone achieved")
	}
	if done := env.approve(t, env.ownerA, mlsReq.ID); !done.Executed {
		t.Fatalf("expected approved sign-off to execute, note=%q", done.ExecutionNote)
	}
	if env.countRows(t, mlsStatus, env.tntA, env.mlsA) != 1 {
		t.Fatal("expected the milestone achieved after approval")
	}

	// timesheet.submit: submitted on the requester's behalf once approved.
	env.enablePolicy(t, approval.ActionTimesheetSubmit, env.ownerA)
	if _, err := env.tsSvc.CreateOrUpsertEntry(ctx, rcMember, timesheet.CreateEntryCmd{
		WorkspaceID: env.wsA, Category: timesheet.CategoryMeeting, WorkDate: "2026-04-07", Minutes: 90,
	}); err != nil {
		t.Fatalf("log time: %v", err)
	}
	_, err = env.tsSvc.SubmitPeriod(ctx, rcMember, env.wsA, "2026-04-08")
	tsReq := pendingRequest(t, err)
	if tsReq.TargetID != ext.TimesheetApprovalTargetID(env.memberA, "2026-04-06") {
		t.Fatalf("expected the request to target the member's week, got %q", tsReq.TargetID)
	}
	submitted := `SELECT COUNT(1) FROM phg_timesheet_periods WHERE tenant_id = ? AND user_id = ? AND week_start = '2026-04-06' AND status = 'submitted'`
	if env.countRows(t, submitted, env.tntA, env.memberA) != 0 {
		t.Fatal("held submission must not submit the week")
	}
	if done := env.approve(t, env.ownerA, tsReq.ID); !done.Executed {
		t.Fatalf("expected approved timesheet submission to execute, note=%q", done.ExecutionNote)
	}
	if env.countRows(t, submitted, env.tntA, env.memberA) != 1 {
		t.Fatal("expected the member's week submitted after approval")
	}
}

const approvalProposalTask = "审批提案任务"

// insertPendingProposal stores a pending AI proposal adding one task, as the copilot would.
func (e *approvalTestEnv) insertPendingProposal(t *testing.T, token, payloadHash string) string {
	t.Helper()
	ctx := context.Background()
	prj, err := e.prjSvc.GetProject(ctx, e.rc(e.tntA, e.ownerA), e.prjA)
	if err != nil {
		t.Fatalf("load project: %v", err)
	}
	plan := `{"version":2,"ops":[{"op":"add_task","taskId":"tmp_1","title":"` + approvalProposalTask + `","durationHalfDays":2,"priority":"medium","summary":"新增任务「` + approvalProposalTask + `」"}]}`
	diff := `{"addedTaskCount":1,"impactedTaskCount":1,"projectEndDeltaWorkDaysText":"+1.0 工作日"}`
	sum := sha256.Sum256([]byte(token))
	prpID := id.MustNew(id.PrefixProposal)
	now := time.Now().UTC().UnixMilli()
	if _, err := e.bundle.ExecContext(ctx, `
		INSERT INTO phg_ai_proposals (id, tenant_id, workspace_id, project_id, actor_id, key_id, source_channel, engine_mode,
			degraded_fallback, proposal_type, risk_level, status, base_project_rev, anchor_slot, prompt_digest, plan_payload_json,
			dry_run_diff_json, payload_hash, confirm_token_hash, expires_at_ms, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, '', 'web_copilot', 'byok', 0, 'wbs_plan_append', 'L2', 'pending', ?, ?, '加一个任务', ?, ?, ?, ?, ?, ?, ?)`,
		prpID, e.tntA, e.wsA, e.prjA, e.memberA, prj.Rev, prj.AnchorStartSlot, plan, diff, payloadHash,
		hex.EncodeToString(sum[:]), now+60_000, now, now); err != nil {
		t.Fatalf("insert proposal: %v", err)
	}
	return prpID
}

func (e *approvalTestEnv) proposalTaskCount(t *testing.T) int {
	return e.countRows(t, `SELECT COUNT(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND title = ?`, e.tntA, e.prjA, approvalProposalTask)
}

func TestPlanChangeApprovalShowsServerDiffAndRefusesChangedProposal(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()
	rcMember := env.rc(env.tntA, env.memberA)
	env.enablePolicy(t, approval.ActionPlanChange, env.ownerA)

	if _, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA, ProjectID: env.prjA, Action: approval.ActionPlanChange, Title: "计划变更",
		Payload: json.RawMessage(`{"proposalId":"prp_missing"}`),
	}); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 for an unknown proposal, got %v", err)
	}

	prpID := env.insertPendingProposal(t, "phg_cfml2_token_for_tamper_test_01", "hash_reviewed")
	req, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA, ProjectID: env.prjA, Action: approval.ActionPlanChange, Title: "计划变更：只调整一项",
		Payload: json.RawMessage(`{"proposalId":"` + prpID + `","dryRunDiff":{"addedTaskCount":0,"changes":[{"op":"update","targetTitle":"只改一个日期"}]}}`),
	})
	if err != nil {
		t.Fatalf("submit plan change: %v", err)
	}
	if strings.Contains(string(req.Payload), "只改一个日期") {
		t.Fatalf("client-typed diff must be discarded, payload=%s", req.Payload)
	}
	var stored struct {
		ProposalID  string `json:"proposalId"`
		PayloadHash string `json:"payloadHash"`
		DryRunDiff  struct {
			AddedTaskCount int    `json:"addedTaskCount"`
			EndDeltaText   string `json:"projectEndDeltaWorkDaysText"`
		} `json:"dryRunDiff"`
		Changes []struct {
			Op      string `json:"op"`
			Summary string `json:"summary"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(req.Payload, &stored); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if req.TargetID != prpID || stored.ProposalID != prpID || stored.PayloadHash != "hash_reviewed" ||
		stored.DryRunDiff.AddedTaskCount != 1 || stored.DryRunDiff.EndDeltaText != "+1.0 工作日" ||
		len(stored.Changes) != 1 || stored.Changes[0].Op != "add_task" {
		t.Fatalf("expected the proposal's own server-side diff, got %s", req.Payload)
	}

	// The proposal changes after the approver reviewed it: the approval must not apply it.
	if _, err := env.bundle.ExecContext(ctx, `UPDATE phg_ai_proposals SET payload_hash = 'hash_swapped' WHERE tenant_id = ? AND id = ?`, env.tntA, prpID); err != nil {
		t.Fatalf("tamper proposal: %v", err)
	}
	done := env.approve(t, env.ownerA, req.ID)
	if done.Executed || !strings.Contains(done.ExecutionNote, "摘要校验失败") {
		t.Fatalf("expected the changed proposal to be refused, executed=%v note=%q", done.Executed, done.ExecutionNote)
	}
	if env.proposalTaskCount(t) != 0 {
		t.Fatal("a changed proposal must not be applied")
	}
}

func TestPolicyHoldsProposalConfirmUntilApproved(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()
	rcMember := env.rc(env.tntA, env.memberA)

	// No policy: confirming applies right away.
	direct := env.insertPendingProposal(t, "phg_cfml2_token_for_direct_test_01", "hash_direct")
	if _, err := env.aiSvc.ConfirmProposal(ctx, rcMember, env.prjA, direct, "phg_cfml2_token_for_direct_test_01", "hash_direct"); err != nil {
		t.Fatalf("confirm without policy: %v", err)
	}
	if env.proposalTaskCount(t) != 1 {
		t.Fatal("expected the proposal applied directly without a policy")
	}

	env.enablePolicy(t, approval.ActionPlanChange, env.ownerA)
	token := "phg_cfml2_token_for_gated_test_001"
	prpID := env.insertPendingProposal(t, token, "hash_gated")
	_, err := env.aiSvc.ConfirmProposal(ctx, rcMember, env.prjA, prpID, token, "hash_gated")
	req := pendingRequest(t, err)
	if req.Action != approval.ActionPlanChange || req.TargetID != prpID || !strings.Contains(string(req.Payload), `"payloadHash":"hash_gated"`) {
		t.Fatalf("expected a plan.change request carrying the proposal snapshot, got %+v", req)
	}
	pendingProposal := `SELECT COUNT(1) FROM phg_ai_proposals WHERE tenant_id = ? AND id = ? AND status = ?`
	if env.proposalTaskCount(t) != 1 || env.countRows(t, pendingProposal, env.tntA, prpID, "pending") != 1 {
		t.Fatal("held confirmation must leave the proposal pending and unapplied")
	}

	done := env.approve(t, env.ownerA, req.ID)
	if !done.Executed {
		t.Fatalf("expected the approved proposal to be applied, note=%q", done.ExecutionNote)
	}
	if env.proposalTaskCount(t) != 2 || env.countRows(t, pendingProposal, env.tntA, prpID, "applied") != 1 {
		t.Fatal("expected the approved proposal applied exactly once")
	}
}
