package approval_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/service/approval"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

type spyNotifier struct {
	mu    sync.Mutex
	calls []string
}

func (n *spyNotifier) BroadcastExternalMutation(_, projectID, causeOp string, _ int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, projectID+":"+causeOp)
}

func httpStatus(err error) int {
	if err == nil {
		return 0
	}
	var ae *errs.AppError
	if errors.As(err, &ae) {
		return ae.HTTPStatus
	}
	return 0
}

type approvalTestEnv struct {
	bundle   *db.DBBundle
	bus      *events.Bus
	govSvc   *governance.Service
	prjSvc   project.Service
	appSvc   *approval.Service
	aiSvc    *ai.Service
	tsSvc    *timesheet.Service
	notifier *spyNotifier

	tntA      string
	tntB      string
	wsA       string
	wsB       string
	ownerA    string
	adminA    string
	prjOwnerA string
	memberA   string
	delegateA string
	userB     string
	prjA      string
	mlsA      string
}

func newApprovalTestEnv(t *testing.T) *approvalTestEnv {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "approval_test.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	bus := events.NewBus()
	govSvc := governance.NewService(governance.ServiceConfig{DB: bundle, Mode: "local"})
	idGen := id.NewGenerator()
	prjSvc := project.NewService(project.ServiceDeps{
		DB:          bundle,
		IDGen:       idGen,
		QuotaGuard:  govSvc.Quota,
		AuditLogger: govSvc.Audit,
		Events:      bus,
	})
	notifier := &spyNotifier{}
	aiSvc := ai.NewService(ai.Config{
		DB:         bundle,
		ProjectSvc: prjSvc,
		IDGen:      idGen,
		Audit:      govSvc.Audit,
		Events:     bus,
		MasterKey:  []byte("approval-test-master-key-0123456789"),
	})
	appSvc := approval.NewService(approval.Config{
		DB:           bundle,
		ProjectSvc:   prjSvc,
		AISvc:        aiSvc,
		RoomNotifier: notifier,
		Events:       bus,
		Audit:        govSvc.Audit,
	})
	// Same composition as cmd/phasegrid + httpserver: every governed service consults the approval gate.
	prjSvc.SetApprovalGate(appSvc)
	aiSvc.SetApprovalGate(appSvc)
	tsSvc := timesheet.NewService(timesheet.Config{DB: bundle, Events: bus, Audit: govSvc.Audit, ApprovalGate: appSvc})
	appSvc.SetTimesheetSubmitter(tsSvc)

	env := &approvalTestEnv{
		bundle:    bundle,
		bus:       bus,
		govSvc:    govSvc,
		prjSvc:    prjSvc,
		appSvc:    appSvc,
		aiSvc:     aiSvc,
		tsSvc:     tsSvc,
		notifier:  notifier,
		tntA:      id.MustNew(id.PrefixTenant),
		tntB:      id.MustNew(id.PrefixTenant),
		wsA:       id.MustNew(id.PrefixWorkspace),
		wsB:       id.MustNew(id.PrefixWorkspace),
		ownerA:    id.MustNew(id.PrefixUser),
		adminA:    id.MustNew(id.PrefixUser),
		prjOwnerA: id.MustNew(id.PrefixUser),
		memberA:   id.MustNew(id.PrefixUser),
		delegateA: id.MustNew(id.PrefixUser),
		userB:     id.MustNew(id.PrefixUser),
	}

	now := time.Now().UTC().UnixMilli()
	err = bundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		stmts := []struct {
			q    string
			args []any
		}{
			{`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'app-a', 'Tenant A', 'ce', 'active', ?, ?)`, []any{env.tntA, env.tntA, now, now}},
			{`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'app-b', 'Tenant B', 'ce', 'active', ?, ?)`, []any{env.tntB, env.tntB, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'owner@a.cn', '空间主', 'active', ?, ?)`, []any{env.ownerA, env.tntA, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'admin@a.cn', '管理员', 'active', ?, ?)`, []any{env.adminA, env.tntA, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'pm@a.cn', '项目经理', 'active', ?, ?)`, []any{env.prjOwnerA, env.tntA, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'dev@a.cn', '开发同学', 'active', ?, ?)`, []any{env.memberA, env.tntA, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'del@a.cn', '代理审批人', 'active', ?, ?)`, []any{env.delegateA, env.tntA, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'user@b.cn', '乙租户', 'active', ?, ?)`, []any{env.userB, env.tntB, now, now}},
			{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'ws-a', 'Space A', 1, ?, ?, ?)`, []any{env.wsA, env.tntA, env.ownerA, now, now}},
			{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'ws-b', 'Space B', 1, ?, ?, ?)`, []any{env.wsB, env.tntB, env.userB, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'owner', ?, ?)`, []any{env.wsA, env.ownerA, env.tntA, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'admin', ?, ?)`, []any{env.wsA, env.adminA, env.tntA, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'member', ?, ?)`, []any{env.wsA, env.prjOwnerA, env.tntA, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'member', ?, ?)`, []any{env.wsA, env.memberA, env.tntA, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'member', ?, ?)`, []any{env.wsA, env.delegateA, env.tntA, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'owner', ?, ?)`, []any{env.wsB, env.userB, env.tntB, now, now}},
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(txCtx, s.q, s.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed db: %v", err)
	}

	prjA, err := prjSvc.CreateProject(ctx, env.rc(env.tntA, env.ownerA), project.CreateProjectCmd{
		WorkspaceID:      env.wsA,
		Code:             "APPA",
		Name:             "审批演练项目",
		AnchorStartDate:  "2026-05-04",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create prjA: %v", err)
	}
	env.prjA = prjA.ID
	// Assign project owner explicitly to prjOwnerA so project_owner rule resolves distinctly from workspace admins.
	if _, err := bundle.ExecContext(ctx, `UPDATE phg_projects SET owner_id = ? WHERE tenant_id = ? AND id = ?`, env.prjOwnerA, env.tntA, env.prjA); err != nil {
		t.Fatalf("set project owner: %v", err)
	}

	mls, err := prjSvc.CreateMilestone(ctx, env.rc(env.tntA, env.ownerA), project.CreateMilestoneCmd{
		ProjectID:  env.prjA,
		Name:       "M1 上线里程碑",
		TargetSlot: prjA.AnchorStartSlot + 20,
	})
	if err != nil {
		t.Fatalf("create milestone: %v", err)
	}
	env.mlsA = mls.ID

	return env
}

func (e *approvalTestEnv) rc(tenantID, actorID string) reqctx.RequestContext {
	return reqctx.RequestContext{
		TenantID:      tenantID,
		ActorID:       actorID,
		PrincipalType: reqctx.PrincipalUserJWT,
		RequestID:     "req_app_test",
	}
}

func TestPoliciesDefaultAndRBAC(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()

	rcOwner := env.rc(env.tntA, env.ownerA)
	rcMember := env.rc(env.tntA, env.memberA)

	// Default: no enabled policy -> required=false
	req, pol, err := env.appSvc.CheckPolicyRequired(ctx, rcOwner, env.wsA, approval.ActionProjectComplete)
	if err != nil || req || pol != nil {
		t.Fatalf("expected required=false by default, got req=%v pol=%+v err=%v", req, pol, err)
	}

	// ListPolicies returns all 6 actions disabled by default
	policies, err := env.appSvc.ListPolicies(ctx, rcMember, env.wsA)
	if err != nil || len(policies) != 6 {
		t.Fatalf("expected 6 policies, got len=%d err=%v", len(policies), err)
	}

	// Member cannot upsert policy
	if _, err := env.appSvc.UpsertPolicy(ctx, rcMember, approval.UpsertPolicyCmd{
		WorkspaceID:  env.wsA,
		Action:       approval.ActionProjectComplete,
		Enabled:      true,
		ApproverRule: approval.RuleWorkspaceAdmins,
	}); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for member upsert policy, got %v", err)
	}

	// Admin configures 2-step sequential policy: project_owner -> workspace_admins
	saved, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID:  env.wsA,
		Action:       approval.ActionProjectComplete,
		Enabled:      true,
		ApproverRule: approval.RuleProjectOwner,
		Steps: []approval.PolicyStepSpec{
			{StepOrder: 1, Name: "项目负责人初审", ApproverRule: approval.RuleProjectOwner},
			{StepOrder: 2, Name: "空间管理员终审", ApproverRule: approval.RuleWorkspaceAdmins},
		},
	})
	if err != nil {
		t.Fatalf("upsert policy: %v", err)
	}
	if !saved.Enabled || len(saved.Steps) != 2 {
		t.Fatalf("unexpected saved policy: %+v", saved)
	}

	// CheckPolicyRequired now returns true
	req, pol, err = env.appSvc.CheckPolicyRequired(ctx, rcMember, env.wsA, approval.ActionProjectComplete)
	if err != nil || !req || pol == nil || len(pol.Steps) != 2 {
		t.Fatalf("expected required=true with 2 steps, got req=%v pol=%+v err=%v", req, pol, err)
	}
}

func TestMultiStageSequentialApprovalAndAutoExecution(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()

	var mu sync.Mutex
	var captured []events.Event
	unsub := env.bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})
	defer unsub()

	rcOwner := env.rc(env.tntA, env.ownerA)
	rcAdmin := env.rc(env.tntA, env.adminA)
	rcPM := env.rc(env.tntA, env.prjOwnerA)
	rcMember := env.rc(env.tntA, env.memberA)

	// Enable 2-stage policy on project.complete
	if _, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID: env.wsA,
		Action:      approval.ActionProjectComplete,
		Enabled:     true,
		Steps: []approval.PolicyStepSpec{
			{StepOrder: 1, Name: "PM 复核", ApproverRule: approval.RuleProjectOwner},
			{StepOrder: 2, Name: "管理员终审", ApproverRule: approval.RuleWorkspaceAdmins},
		},
	}); err != nil {
		t.Fatalf("upsert policy: %v", err)
	}

	// Regular member without project:write cannot submit project.complete -> 403
	if _, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionProjectComplete,
		TargetType:  "project",
		TargetID:    env.prjA,
		Title:       "无权提交结项",
	}); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for plain member submitting project.complete, got %v", err)
	}

	// Elevate memberA to project manager on prjA so they hold project:write
	now := time.Now().UTC().UnixMilli()
	if _, err := env.bundle.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'manager', ?, ?)`,
		env.tntA, env.prjA, env.memberA, now, now); err != nil {
		t.Fatalf("grant project manager: %v", err)
	}

	// Project manager submits project.complete approval
	submitted, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionProjectComplete,
		TargetType:  "project",
		TargetID:    env.prjA,
		Title:       "申请项目 APPA 正式结项",
		Summary:     "所有交付物已验收完成",
		Payload:     json.RawMessage(`{"forceCompleteUnfinished":true}`),
	})
	if err != nil {
		t.Fatalf("submit request: %v", err)
	}
	if submitted.Status != approval.StatusPending || submitted.CurrentStep != 1 || submitted.TotalSteps != 2 {
		t.Fatalf("unexpected submitted request: %+v", submitted)
	}
	if submitted.Steps[0].Status != approval.StepPending || submitted.Steps[1].Status != approval.StepWaiting {
		t.Fatalf("unexpected initial step statuses: %+v", submitted.Steps)
	}

	// Admin (step 2) cannot approve step 1 -> 403
	if _, err := env.appSvc.DecideStep(ctx, rcAdmin, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: submitted.ID, Decision: approval.DecisionApproved, Comment: "提前审批",
	}); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for step-2 approver on step 1, got %v", err)
	}

	// PM sees it in pending_me
	pmPending, err := env.appSvc.ListRequests(ctx, rcPM, env.wsA, approval.ScopePendingMe, "")
	if err != nil || len(pmPending) != 1 || !pmPending[0].CanDecide {
		t.Fatalf("expected PM to have 1 pending_me item, got len=%d err=%v", len(pmPending), err)
	}

	// Step 1 approved by PM -> advances to step 2
	afterStep1, err := env.appSvc.DecideStep(ctx, rcPM, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: submitted.ID, Decision: approval.DecisionApproved, Comment: "PM 确认交付完整",
	})
	if err != nil {
		t.Fatalf("step 1 approve: %v", err)
	}
	if afterStep1.Status != approval.StatusPending || afterStep1.CurrentStep != 2 || afterStep1.Steps[0].Status != approval.StepApproved || afterStep1.Steps[1].Status != approval.StepPending {
		t.Fatalf("unexpected state after step 1: %+v", afterStep1)
	}

	// Step 2 approved by Admin -> marks approved & executes project.complete!
	afterStep2, err := env.appSvc.DecideStep(ctx, rcAdmin, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: submitted.ID, Decision: approval.DecisionApproved, Comment: "终审同意结项",
	})
	if err != nil {
		t.Fatalf("step 2 approve: %v", err)
	}
	if afterStep2.Status != approval.StatusApproved || !afterStep2.Executed {
		t.Fatalf("expected approved & executed=true, got status=%s executed=%v note=%q", afterStep2.Status, afterStep2.Executed, afterStep2.ExecutionNote)
	}

	// Verify actual project status transitioned to completed!
	prjDTO, err := env.prjSvc.GetProject(ctx, rcOwner, env.prjA)
	if err != nil || prjDTO.Status != project.ProjectCompleted {
		t.Fatalf("expected project status=completed after approval, got %+v err=%v", prjDTO, err)
	}

	// Verify events: 2 approval.requested (submit + step2 activation) and 1 approval.decided (approved)
	_ = env.bus.Drain(ctx)
	mu.Lock()
	var reqEvents, decEvents int
	for _, ev := range captured {
		if ev.Type == events.ApprovalRequested {
			reqEvents++
		}
		if ev.Type == events.ApprovalDecided {
			decEvents++
			p, ok := ev.Payload.(events.ApprovalEventPayload)
			if !ok || p.Decision != approval.DecisionApproved || p.RequesterID != env.memberA {
				t.Fatalf("unexpected approval.decided payload: %#v", ev.Payload)
			}
		}
	}
	mu.Unlock()
	if reqEvents != 2 || decEvents != 1 {
		t.Fatalf("expected 2 approval.requested and 1 approval.decided, got %d / %d", reqEvents, decEvents)
	}
}

func TestMilestoneSignoffBaselineResetRejectDelegateCancelAndIsolation(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()

	rcOwner := env.rc(env.tntA, env.ownerA)
	rcMember := env.rc(env.tntA, env.memberA)
	rcDelegate := env.rc(env.tntA, env.delegateA)
	rcTenantB := env.rc(env.tntB, env.userB)

	// 1. Milestone signoff auto-execution with specific_users policy + DelegateStep
	if _, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID:     env.wsA,
		Action:          approval.ActionMilestoneSignoff,
		Enabled:         true,
		ApproverRule:    approval.RuleSpecificUsers,
		ApproverUserIDs: []string{env.ownerA},
	}); err != nil {
		t.Fatalf("upsert milestone policy: %v", err)
	}
	mlsReq, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionMilestoneSignoff,
		TargetType:  "milestone",
		TargetID:    env.mlsA,
		Title:       "申请验收里程碑 M1",
	})
	if err != nil {
		t.Fatalf("submit milestone signoff: %v", err)
	}

	// Owner delegates to delegateA
	delegated, err := env.appSvc.DelegateStep(ctx, rcOwner, approval.DelegateCmd{
		WorkspaceID:  env.wsA,
		RequestID:    mlsReq.ID,
		TargetUserID: env.delegateA,
		Comment:      "请代理验收",
	})
	if err != nil {
		t.Fatalf("delegate step: %v", err)
	}
	if delegated.CanDecide {
		t.Fatalf("owner should no longer be able to decide after delegation")
	}

	// Delegate approves -> milestone status becomes achieved!
	approvedMls, err := env.appSvc.DecideStep(ctx, rcDelegate, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: mlsReq.ID, Decision: approval.DecisionApproved, Comment: "交付物验收通过",
	})
	if err != nil || !approvedMls.Executed {
		t.Fatalf("delegate approve milestone failed: err=%v dto=%+v", err, approvedMls)
	}
	var mlsStatus string
	if err := env.bundle.QueryRowContext(ctx, `SELECT status FROM phg_milestones WHERE tenant_id = ? AND id = ?`, env.tntA, env.mlsA).Scan(&mlsStatus); err != nil || mlsStatus != project.MilestoneAchieved {
		t.Fatalf("expected milestone achieved, got %q err=%v", mlsStatus, err)
	}

	// 2. Baseline reset auto-execution
	bslReq, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionBaselineReset,
		Title:       "重设基线 V2",
		Summary:     "范围变更后重设活动基线",
		Payload:     json.RawMessage(`{"name":"审批基线 V2","setAsActive":true}`),
	})
	if err != nil {
		t.Fatalf("submit baseline reset: %v", err)
	}
	approvedBsl, err := env.appSvc.DecideStep(ctx, rcOwner, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: bslReq.ID, Decision: approval.DecisionApproved, Comment: "同意重设",
	})
	if err != nil || !approvedBsl.Executed {
		t.Fatalf("baseline approve failed: err=%v dto=%+v", err, approvedBsl)
	}
	baselines, err := env.prjSvc.ListBaselines(ctx, rcOwner, env.prjA)
	if err != nil || len(baselines) != 1 || baselines[0].Name != "审批基线 V2" {
		t.Fatalf("expected 1 baseline named 审批基线 V2, got %+v err=%v", baselines, err)
	}

	// 3. Rejection requires non-empty comment
	rejReq, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionBaselineReset,
		Title:       "计划变更申请 #1",
		Summary:     "申请延期 3 个工作日",
	})
	if err != nil {
		t.Fatalf("submit baseline reset: %v", err)
	}
	if _, err := env.appSvc.DecideStep(ctx, rcOwner, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: rejReq.ID, Decision: approval.DecisionRejected, Comment: "   ",
	}); httpStatus(err) != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on empty reject comment, got %v", err)
	}
	rejected, err := env.appSvc.DecideStep(ctx, rcOwner, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: rejReq.ID, Decision: approval.DecisionRejected, Comment: "缺少客户确认邮件",
	})
	if err != nil || rejected.Status != approval.StatusRejected {
		t.Fatalf("expected rejected status, got %+v err=%v", rejected, err)
	}

	// 4. Cancel by requester
	canReq, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionBaselineReset,
		Title:       "待撤销的计划变更",
	})
	if err != nil {
		t.Fatalf("submit cancelable request: %v", err)
	}
	if _, err := env.appSvc.CancelRequest(ctx, rcDelegate, env.wsA, canReq.ID); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for unrelated member cancelling, got %v", err)
	}
	cancelled, err := env.appSvc.CancelRequest(ctx, rcMember, env.wsA, canReq.ID)
	if err != nil || cancelled.Status != approval.StatusCancelled {
		t.Fatalf("expected cancelled status, got %+v err=%v", cancelled, err)
	}

	// 5. Tenant isolation: Tenant B cannot read policies or requests in wsA
	if _, err := env.appSvc.ListPolicies(ctx, rcTenantB, env.wsA); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 cross-tenant list policies, got %v", err)
	}
	if _, err := env.appSvc.GetRequest(ctx, rcTenantB, env.wsA, mlsReq.ID); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 cross-tenant get request, got %v", err)
	}
}

func TestApprovalSecurityHardeningP0(t *testing.T) {
	env := newApprovalTestEnv(t)
	ctx := context.Background()

	rcOwner := env.rc(env.tntA, env.ownerA)
	rcAdmin := env.rc(env.tntA, env.adminA)
	rcMember := env.rc(env.tntA, env.memberA)
	rcDelegate := env.rc(env.tntA, env.delegateA)

	// 1. Project-scoped action without projectId is rejected (422)
	if _, err := env.appSvc.SubmitRequest(ctx, rcOwner, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		Action:      approval.ActionProjectComplete,
		TargetID:    env.prjA,
		Title:       "缺少项目 ID 的结项请求",
	}); httpStatus(err) != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when projectId is missing on project.complete, got %v", err)
	}

	// 2. Caller-supplied ApproverUserIDs must be ignored when no enabled policy exists (fallback strictly to workspace_admins)
	reqNoPol, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID:     env.wsA,
		ProjectID:       env.prjA,
		Action:          approval.ActionBaselineReset,
		Title:           "尝试注入自定义审批人",
		ApproverUserIDs: []string{env.memberA, env.delegateA},
	})
	if err != nil {
		t.Fatalf("submit baseline.reset without policy: %v", err)
	}
	for _, uid := range reqNoPol.Steps[0].ApproverIDs {
		if uid == env.memberA || uid == env.delegateA {
			t.Fatalf("expected fallback strictly to workspace_admins, got approver %s in %v", uid, reqNoPol.Steps[0].ApproverIDs)
		}
	}

	// 3. Self-approval is strictly forbidden (403 SELF_APPROVAL_FORBIDDEN), while another admin can approve
	ownerReq, err := env.appSvc.SubmitRequest(ctx, rcOwner, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   env.prjA,
		Action:      approval.ActionBaselineReset,
		Title:       "空间主发起计划变更",
	})
	if err != nil {
		t.Fatalf("owner submit baseline.reset: %v", err)
	}
	if ownerReq.CanDecide {
		t.Fatalf("expected requester CanDecide=false")
	}
	_, selfErr := env.appSvc.DecideStep(ctx, rcOwner, approval.DecideCmd{
		WorkspaceID: env.wsA,
		RequestID:   ownerReq.ID,
		Decision:    approval.DecisionApproved,
		Comment:     "自审",
	})
	if httpStatus(selfErr) != http.StatusForbidden {
		t.Fatalf("expected 403 SELF_APPROVAL_FORBIDDEN on self-approval, got %v", selfErr)
	}
	var ae *errs.AppError
	if !errors.As(selfErr, &ae) || ae.Reason != "SELF_APPROVAL_FORBIDDEN" {
		t.Fatalf("expected reason SELF_APPROVAL_FORBIDDEN, got %v", selfErr)
	}
	// Distinct admin CAN approve
	if _, err := env.appSvc.DecideStep(ctx, rcAdmin, approval.DecideCmd{
		WorkspaceID: env.wsA,
		RequestID:   ownerReq.ID,
		Decision:    approval.DecisionApproved,
		Comment:     "另一位管理员通过",
	}); err != nil {
		t.Fatalf("distinct admin approve failed: %v", err)
	}

	// 4. Private project submission by non-member is rejected with 404, and private requests are hidden from non-members
	privPrj, err := env.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID:      env.wsA,
		Code:             "PRIV1",
		Name:             "机密项目",
		AnchorStartDate:  "2026-05-04",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create privPrj: %v", err)
	}
	if _, err := env.bundle.ExecContext(ctx, `UPDATE phg_projects SET visibility = 'private' WHERE tenant_id = ? AND id = ?`, env.tntA, privPrj.ID); err != nil {
		t.Fatalf("set private visibility: %v", err)
	}
	if _, err := env.appSvc.SubmitRequest(ctx, rcMember, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   privPrj.ID,
		Action:      approval.ActionBaselineReset,
		Title:       "非成员尝试提交私有项目审批",
	}); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 for non-member submitting on private project, got %v", err)
	}

	// Owner configures specific_users including non-member delegateA on private project; non-member still cannot view/decide
	if _, err := env.appSvc.UpsertPolicy(ctx, rcOwner, approval.UpsertPolicyCmd{
		WorkspaceID:     env.wsA,
		Action:          approval.ActionBaselineReset,
		Enabled:         true,
		ApproverRule:    approval.RuleSpecificUsers,
		ApproverUserIDs: []string{env.delegateA, env.adminA},
	}); err != nil {
		t.Fatalf("upsert baseline.reset policy: %v", err)
	}
	privReq, err := env.appSvc.SubmitRequest(ctx, rcOwner, approval.SubmitRequestCmd{
		WorkspaceID: env.wsA,
		ProjectID:   privPrj.ID,
		Action:      approval.ActionBaselineReset,
		Title:       "机密项目计划变更",
	})
	if err != nil {
		t.Fatalf("owner submit private project request: %v", err)
	}
	if _, err := env.appSvc.GetRequest(ctx, rcDelegate, env.wsA, privReq.ID); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 for non-member GetRequest on private project, got %v", err)
	}
	if list, err := env.appSvc.ListRequests(ctx, rcDelegate, env.wsA, approval.ScopeAll, ""); err != nil {
		t.Fatalf("list requests for delegate: %v", err)
	} else {
		for _, item := range list {
			if item.ID == privReq.ID {
				t.Fatalf("private project request leaked in ListRequests for non-member")
			}
		}
	}
	if _, err := env.appSvc.DecideStep(ctx, rcDelegate, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: privReq.ID, Decision: approval.DecisionApproved,
	}); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 for non-member DecideStep on private project, got %v", err)
	}

	// 5. Read-only API key cannot decide/delegate/cancel; project-restricted API key cannot access other project's request
	readOnlyKey := reqctx.RequestContext{
		TenantID:       env.tntA,
		ActorID:        env.adminA,
		PrincipalType:  reqctx.PrincipalAPIKey,
		BoundWorkspace: env.wsA,
		AllowedScopes:  []string{"project:read"},
		RequestID:      "req_ro_key",
	}
	if _, err := env.appSvc.DecideStep(ctx, readOnlyKey, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: privReq.ID, Decision: approval.DecisionApproved,
	}); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only API key on DecideStep, got %v", err)
	}
	if _, err := env.appSvc.CancelRequest(ctx, readOnlyKey, env.wsA, privReq.ID); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only API key on CancelRequest, got %v", err)
	}
	restrictedKey := reqctx.RequestContext{
		TenantID:        env.tntA,
		ActorID:         env.adminA,
		PrincipalType:   reqctx.PrincipalAPIKey,
		BoundWorkspace:  env.wsA,
		AllowedScopes:   []string{"project:read", "task:write"},
		AllowedProjects: []string{env.prjA},
		RequestID:       "req_prj_key",
	}
	if _, err := env.appSvc.DecideStep(ctx, restrictedKey, approval.DecideCmd{
		WorkspaceID: env.wsA, RequestID: privReq.ID, Decision: approval.DecisionApproved,
	}); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for project-restricted API key on DecideStep, got %v", err)
	}
	if _, err := env.appSvc.GetRequest(ctx, restrictedKey, env.wsA, privReq.ID); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 for project-restricted API key on GetRequest, got %v", err)
	}
}
