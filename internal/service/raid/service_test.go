package raid_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/raid"
)

type spyNotifier struct {
	mu    sync.Mutex
	calls []struct {
		tenantID  string
		projectID string
		causeOp   string
		newRev    int64
	}
}

func (n *spyNotifier) BroadcastExternalMutation(tenantID, projectID, causeOp string, newRev int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, struct {
		tenantID  string
		projectID string
		causeOp   string
		newRev    int64
	}{tenantID, projectID, causeOp, newRev})
}

type raidTestEnv struct {
	bundle   *db.DBBundle
	bus      *events.Bus
	govSvc   *governance.Service
	prjSvc   project.Service
	raidSvc  *raid.Service
	notifier *spyNotifier

	tntA    string
	tntB    string
	wsA     string
	wsB     string
	ownerA  string
	memberA string
	viewerA string
	userB   string
	prjA    string
	prjB    string
	taskA   string
	mlsA    string
}

func newRAIDTestEnv(t *testing.T) *raidTestEnv {
	t.Helper()
	ctx := context.Background()
	tmpDir := t.TempDir()
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(tmpDir, "raid_test.db"),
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
	raidSvc := raid.NewService(raid.Config{
		DB:           bundle,
		ProjectSvc:   prjSvc,
		RoomNotifier: notifier,
		Events:       bus,
		Audit:        govSvc.Audit,
	})

	env := &raidTestEnv{
		bundle:   bundle,
		bus:      bus,
		govSvc:   govSvc,
		prjSvc:   prjSvc,
		raidSvc:  raidSvc,
		notifier: notifier,
		tntA:     id.MustNew(id.PrefixTenant),
		tntB:     id.MustNew(id.PrefixTenant),
		wsA:      id.MustNew(id.PrefixWorkspace),
		wsB:      id.MustNew(id.PrefixWorkspace),
		ownerA:   id.MustNew(id.PrefixUser),
		memberA:  id.MustNew(id.PrefixUser),
		viewerA:  id.MustNew(id.PrefixUser),
		userB:    id.MustNew(id.PrefixUser),
	}

	now := time.Now().UTC().UnixMilli()
	err = bundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		stmts := []struct {
			q    string
			args []any
		}{
			{`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'tenant-a', 'Tenant A', 'ce', 'active', ?, ?)`, []any{env.tntA, env.tntA, now, now}},
			{`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'tenant-b', 'Tenant B', 'ce', 'active', ?, ?)`, []any{env.tntB, env.tntB, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'owner-a@test.cn', '张总', 'active', ?, ?)`, []any{env.ownerA, env.tntA, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'member-a@test.cn', '李工', 'active', ?, ?)`, []any{env.memberA, env.tntA, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'viewer-a@test.cn', '王观', 'active', ?, ?)`, []any{env.viewerA, env.tntA, now, now}},
			{`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, 'user-b@test.cn', '赵乙', 'active', ?, ?)`, []any{env.userB, env.tntB, now, now}},
			{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'ws-a', 'Space A', 1, ?, ?, ?)`, []any{env.wsA, env.tntA, env.ownerA, now, now}},
			{`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'ws-b', 'Space B', 1, ?, ?, ?)`, []any{env.wsB, env.tntB, env.userB, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'owner', ?, ?)`, []any{env.wsA, env.ownerA, env.tntA, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'member', ?, ?)`, []any{env.wsA, env.memberA, env.tntA, now, now}},
			{`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'viewer', ?, ?)`, []any{env.wsA, env.viewerA, env.tntA, now, now}},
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
		t.Fatalf("seed tenants/users: %v", err)
	}

	rcOwnerA := env.rc(env.tntA, env.ownerA)
	prjA, err := prjSvc.CreateProject(ctx, rcOwnerA, project.CreateProjectCmd{
		WorkspaceID:      env.wsA,
		Code:             "RAIDA",
		Name:             "风控项目 A",
		AnchorStartDate:  "2026-05-04",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create prjA: %v", err)
	}
	env.prjA = prjA.ID

	// Create a milestone with an early target slot (in the past / behind task end) to trigger RISK_MILESTONE_INVERSION
	mlsA, err := prjSvc.CreateMilestone(ctx, rcOwnerA, project.CreateMilestoneCmd{
		ProjectID:  env.prjA,
		Name:       "M1 核心验收",
		TargetSlot: prjA.AnchorStartSlot + 2,
	})
	if err != nil {
		t.Fatalf("create mlsA: %v", err)
	}
	env.mlsA = mlsA.ID

	// Create a long leaf task bound to mlsA so milestone inversion & unassigned giant leaf findings trigger deterministically
	dur := 24
	taskDelta, err := prjSvc.CreateTask(ctx, rcOwnerA, project.CreateTaskCmd{
		ProjectID:        env.prjA,
		MilestoneID:      &env.mlsA,
		Title:            "核心网关重构",
		Status:           project.StatusInProgress,
		Priority:         project.PriorityHigh,
		DurationHalfDays: &dur,
	})
	if err != nil {
		t.Fatalf("create taskA: %v", err)
	}
	env.taskA = taskDelta.CreatedID

	prjB, err := prjSvc.CreateProject(ctx, env.rc(env.tntB, env.userB), project.CreateProjectCmd{
		WorkspaceID:      env.wsB,
		Code:             "RAIDB",
		Name:             "租户 B 项目",
		AnchorStartDate:  "2026-05-04",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create prjB: %v", err)
	}
	env.prjB = prjB.ID

	return env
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

func (e *raidTestEnv) rc(tenantID, actorID string) reqctx.RequestContext {
	return reqctx.RequestContext{
		TenantID:      tenantID,
		ActorID:       actorID,
		PrincipalType: reqctx.PrincipalUserJWT,
		RequestID:     "req_raid_test",
	}
}

func TestComputeLevelBoundaries(t *testing.T) {
	cases := []struct {
		p, im int
		score int
		level string
	}{
		{1, 1, 1, raid.LevelLow},
		{2, 2, 4, raid.LevelLow},
		{1, 5, 5, raid.LevelMedium},
		{3, 3, 9, raid.LevelMedium},
		{2, 5, 10, raid.LevelHigh},
		{3, 5, 15, raid.LevelHigh},
		{4, 4, 16, raid.LevelCritical},
		{5, 5, 25, raid.LevelCritical},
	}
	for _, tc := range cases {
		sc, lv := raid.ComputeLevel(tc.p, tc.im)
		if sc != tc.score || lv != tc.level {
			t.Fatalf("ComputeLevel(%d,%d) = (%d,%s), want (%d,%s)", tc.p, tc.im, sc, lv, tc.score, tc.level)
		}
	}
}

func TestRAIDCRUDMatrixRBACAndTenantIsolation(t *testing.T) {
	env := newRAIDTestEnv(t)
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
	rcMember := env.rc(env.tntA, env.memberA)
	rcViewer := env.rc(env.tntA, env.viewerA)
	rcTenantB := env.rc(env.tntB, env.userB)

	// Viewer cannot create
	if _, err := env.raidSvc.Create(ctx, rcViewer, raid.CreateCmd{
		ProjectID: env.prjA, ItemType: raid.TypeRisk, Title: "无权创建", Probability: 3, Impact: 3,
	}); httpStatus(err) != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer create, got %v", err)
	}

	// Member creates critical risk linked to task and milestone
	r1, err := env.raidSvc.Create(ctx, rcMember, raid.CreateCmd{
		ProjectID:         env.prjA,
		ItemType:          raid.TypeRisk,
		Title:             "第三方支付接口联调延期风险",
		Description:       "沙盒环境证书审批可能延后 3 天",
		Probability:       4,
		Impact:            5,
		OwnerID:           env.ownerA,
		Mitigation:        "提前申请测试白名单并准备 Mock 降级方案",
		TriggerCondition:  "周五前仍未下发证书",
		DueDate:           "2026-05-20",
		LinkedTaskID:      env.taskA,
		LinkedMilestoneID: env.mlsA,
	})
	if err != nil {
		t.Fatalf("create r1: %v", err)
	}
	if r1.Level != raid.LevelCritical || r1.Score != 20 || r1.OwnerName != "张总" || r1.LinkedTaskTitle != "核心网关重构" || r1.LinkedMilestoneName != "M1 核心验收" {
		t.Fatalf("unexpected hydrated r1: %+v", r1)
	}

	// Create a medium risk and an assumption
	r2, err := env.raidSvc.Create(ctx, rcOwner, raid.CreateCmd{
		ProjectID:   env.prjA,
		ItemType:    raid.TypeRisk,
		Title:       "测试数据脱敏脚本兼容性",
		Probability: 2,
		Impact:      3,
		OwnerID:     env.memberA,
	})
	if err != nil {
		t.Fatalf("create r2: %v", err)
	}
	if r2.Level != raid.LevelMedium || r2.Score != 6 {
		t.Fatalf("expected medium (6), got %s (%d)", r2.Level, r2.Score)
	}

	a1, err := env.raidSvc.Create(ctx, rcOwner, raid.CreateCmd{
		ProjectID:   env.prjA,
		ItemType:    raid.TypeAssumption,
		Title:       "假设客户方 UAT 环境在 5 月 15 日前就绪",
		Probability: 2,
		Impact:      2,
	})
	if err != nil {
		t.Fatalf("create a1: %v", err)
	}
	if a1.Level != raid.LevelLow {
		t.Fatalf("expected low, got %s", a1.Level)
	}

	// Update r2 probability/impact -> auto recompute level to high (3 * 4 = 12)
	newP, newI := 3, 4
	newStatus := raid.StatusMitigating
	r2Upd, err := env.raidSvc.Update(ctx, rcMember, raid.UpdateCmd{
		ProjectID:   env.prjA,
		RAIDID:      r2.ID,
		Probability: &newP,
		Impact:      &newI,
		Status:      &newStatus,
	})
	if err != nil {
		t.Fatalf("update r2: %v", err)
	}
	if r2Upd.Level != raid.LevelHigh || r2Upd.Score != 12 || r2Upd.Status != raid.StatusMitigating {
		t.Fatalf("unexpected updated r2: %+v", r2Upd)
	}

	// Viewer CAN read list, matrix, and top risks
	list, err := env.raidSvc.List(ctx, rcViewer, env.prjA, raid.ListFilter{})
	if err != nil || len(list) != 3 {
		t.Fatalf("viewer list failed: len=%d err=%v", len(list), err)
	}
	if list[0].ID != r1.ID || list[1].ID != r2.ID {
		t.Fatalf("expected list ordered by score desc: got %s, %s", list[0].ID, list[1].ID)
	}

	matrix, err := env.raidSvc.MatrixSummary(ctx, rcViewer, env.prjA, raid.MatrixOpts{TopRiskLimit: 2})
	if err != nil {
		t.Fatalf("matrix summary: %v", err)
	}
	if len(matrix.Cells) != 25 || matrix.TotalCount != 3 || matrix.OpenCount != 3 {
		t.Fatalf("unexpected matrix totals: cells=%d total=%d open=%d", len(matrix.Cells), matrix.TotalCount, matrix.OpenCount)
	}
	if len(matrix.TopRisks) != 2 || matrix.TopRisks[0].ID != r1.ID || matrix.TopRisks[1].ID != r2.ID {
		t.Fatalf("unexpected topRisks: %+v", matrix.TopRisks)
	}
	// Verify cell (4,5) contains r1
	foundCell := false
	for _, c := range matrix.Cells {
		if c.Probability == 4 && c.Impact == 5 {
			foundCell = c.Count == 1 && len(c.ItemIDs) == 1 && c.ItemIDs[0] == r1.ID
		}
	}
	if !foundCell {
		t.Fatalf("expected cell (4,5) to contain r1")
	}

	// Tenant isolation: Tenant B cannot access Tenant A's project or RAID item
	if _, err := env.raidSvc.List(ctx, rcTenantB, env.prjA, raid.ListFilter{}); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant list, got %v", err)
	}
	if err := env.raidSvc.Delete(ctx, rcTenantB, env.prjA, r1.ID); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 cross-tenant delete, got %v", err)
	}

	// Delete a1
	if err := env.raidSvc.Delete(ctx, rcOwner, env.prjA, a1.ID); err != nil {
		t.Fatalf("delete a1: %v", err)
	}
	if _, err := env.raidSvc.Get(ctx, rcOwner, env.prjA, a1.ID); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %v", err)
	}

	// Verify domain events published
	_ = env.bus.Drain(ctx)
	mu.Lock()
	var createdCnt, updatedCnt int
	for _, ev := range captured {
		if ev.Type == events.RAIDCreated {
			createdCnt++
			p, ok := ev.Payload.(events.RAIDEventPayload)
			if !ok || p.Kind == "" || p.RAIDID == "" {
				t.Fatalf("unexpected RAIDCreated payload: %#v", ev.Payload)
			}
		}
		if ev.Type == events.RAIDUpdated {
			updatedCnt++
		}
	}
	mu.Unlock()
	if createdCnt != 3 || updatedCnt != 1 {
		t.Fatalf("expected 3 raid.created and 1 raid.updated, got %d / %d", createdCnt, updatedCnt)
	}
}

func TestRAIDOneClickWorkflows(t *testing.T) {
	env := newRAIDTestEnv(t)
	ctx := context.Background()
	rcOwner := env.rc(env.tntA, env.ownerA)

	// 1. RegisterFromAuditFinding: import live RISK_MILESTONE_INVERSION finding
	impRes, err := env.raidSvc.RegisterFromAuditFinding(ctx, rcOwner, raid.FromAuditCmd{
		ProjectID: env.prjA,
		RuleCode:  cpm.RuleMilestoneInversion,
		OwnerID:   env.memberA,
	})
	if err != nil {
		t.Fatalf("register from audit: %v", err)
	}
	if impRes.Item == nil || len(impRes.Items) != 1 {
		t.Fatalf("expected 1 imported risk item, got %+v", impRes)
	}
	importedRisk := impRes.Item
	if importedRisk.SourceRuleCode != cpm.RuleMilestoneInversion || importedRisk.LinkedMilestoneID != env.mlsA || importedRisk.LinkedTaskID != env.taskA {
		t.Fatalf("expected linked milestone/task and source rule code, got %+v", importedRisk)
	}
	if importedRisk.Mitigation == "" || (importedRisk.Level != raid.LevelCritical && importedRisk.Level != raid.LevelHigh) {
		t.Fatalf("expected non-empty mitigation and high/critical level, got %+v", importedRisk)
	}

	// 2. EscalateRiskToIssue: marks risk escalated_to_issue and creates linked issue
	esc, err := env.raidSvc.EscalateRiskToIssue(ctx, rcOwner, env.prjA, importedRisk.ID)
	if err != nil {
		t.Fatalf("escalate risk: %v", err)
	}
	if esc.Risk.Status != raid.StatusEscalatedToIssue {
		t.Fatalf("expected risk status escalated_to_issue, got %s", esc.Risk.Status)
	}
	if esc.Issue.ItemType != raid.TypeIssue || esc.Issue.OwnerID != env.memberA || esc.Issue.LinkedMilestoneID != env.mlsA || esc.Issue.Mitigation != importedRisk.Mitigation {
		t.Fatalf("unexpected escalated issue: %+v", esc.Issue)
	}
	// Duplicate escalate must fail with 409
	if _, err := env.raidSvc.EscalateRiskToIssue(ctx, rcOwner, env.prjA, importedRisk.ID); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate escalate, got %v", err)
	}
	// Escalating an issue must fail with 409
	if _, err := env.raidSvc.EscalateRiskToIssue(ctx, rcOwner, env.prjA, esc.Issue.ID); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 escalating an issue, got %v", err)
	}

	// 3. CreateMitigationTask: esc.Issue already carries importedRisk.LinkedTaskID -> must fail 409 without Replace=true,
	// and succeed with Replace=true, updating linked_task_id and broadcasting collab mutation.
	if _, err := env.raidSvc.CreateMitigationTask(ctx, rcOwner, raid.CreateMitigationTaskCmd{
		ProjectID:        env.prjA,
		RAIDID:           esc.Issue.ID,
		DurationHalfDays: 6,
	}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 MITIGATION_TASK_ALREADY_LINKED without Replace=true, got %v", err)
	}
	taskRes, err := env.raidSvc.CreateMitigationTask(ctx, rcOwner, raid.CreateMitigationTaskCmd{
		ProjectID:        env.prjA,
		RAIDID:           esc.Issue.ID,
		DurationHalfDays: 6,
		Replace:          true,
	})
	if err != nil {
		t.Fatalf("create mitigation task: %v", err)
	}
	if taskRes.TaskID == "" || taskRes.Item.LinkedTaskID != taskRes.TaskID || taskRes.NewRev <= 1 {
		t.Fatalf("unexpected mitigation task result: %+v", taskRes)
	}
	// Verify real task exists in project service
	createdTask, err := env.prjSvc.GetTask(ctx, rcOwner, env.prjA, taskRes.TaskID)
	if err != nil || createdTask.DurationHalfDays != 6 {
		t.Fatalf("expected real task in project service: task=%+v err=%v", createdTask, err)
	}
	// Verify Collab room broadcast occurred
	env.notifier.mu.Lock()
	bcCount := len(env.notifier.calls)
	env.notifier.mu.Unlock()
	if bcCount != 1 {
		t.Fatalf("expected 1 BroadcastExternalMutation call, got %d", bcCount)
	}

	// 4. Completed project must reject RAID write operations with 409 Conflict (P1-7)
	if _, err := env.bundle.ExecContext(ctx, `UPDATE phg_projects SET status = ? WHERE tenant_id = ? AND id = ?`, project.ProjectCompleted, env.tntA, env.prjA); err != nil {
		t.Fatalf("mark project completed: %v", err)
	}
	if _, err := env.raidSvc.Create(ctx, rcOwner, raid.CreateCmd{
		ProjectID: env.prjA,
		ItemType:  raid.TypeRisk,
		Title:     "已结项项目不可新建风险",
	}); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 Conflict creating RAID on completed project, got %v", err)
	}
	if err := env.raidSvc.Delete(ctx, rcOwner, env.prjA, esc.Issue.ID); httpStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409 Conflict deleting RAID on completed project, got %v", err)
	}
	// Read operations still work on completed project
	if items, err := env.raidSvc.List(ctx, rcOwner, env.prjA, raid.ListFilter{}); err != nil || len(items) == 0 {
		t.Fatalf("expected read List to succeed on completed project, got len=%d err=%v", len(items), err)
	}
}
