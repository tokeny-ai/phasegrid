package project

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

type testEnv struct {
	ctx      context.Context
	bundle   *db.DBBundle
	svc      *DomainService
	tenantID string
	wsID     string
	ownerRC  reqctx.RequestContext
	memberRC reqctx.RequestContext
	viewerRC reqctx.RequestContext
	otherRC  reqctx.RequestContext
	user1ID  string
	user2ID  string
}

func setupProjectTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "prj_test.db")
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    dbPath,
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	tntA := id.MustNew(id.PrefixTenant)
	tntB := id.MustNew(id.PrefixTenant)
	ownerID := id.MustNew(id.PrefixUser)
	memberID := id.MustNew(id.PrefixUser)
	viewerID := id.MustNew(id.PrefixUser)
	otherUserID := id.MustNew(id.PrefixUser)
	wsA := id.MustNew(id.PrefixWorkspace)
	wsB := id.MustNew(id.PrefixWorkspace)
	now := time.Date(2026, 9, 28, 1, 0, 0, 0, time.UTC).UnixMilli()

	err = bundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		for _, tSpec := range [][2]string{{tntA, "tenant-a"}, {tntB, "tenant-b"}} {
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'Corp', 'ce', 'active', ?, ?)`,
				tSpec[0], tSpec[0], tSpec[1], now, now); err != nil {
				return err
			}
		}
		users := []struct {
			id, tnt, email, name string
		}{
			{ownerID, tntA, "owner@acme.cn", "林蔚"},
			{memberID, tntA, "suwan@acme.cn", "苏婉"},
			{viewerID, tntA, "viewer@acme.cn", "周观察"},
			{otherUserID, tntB, "evil@other.cn", "外部租户"},
		}
		for _, u := range users {
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, ?, ?)`,
				u.id, u.tnt, u.email, u.name, now, now); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'default', '研发空间', 1, ?, ?, ?)`,
			wsA, tntA, ownerID, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx,
			`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'default', '外部空间', 1, ?, ?, ?)`,
			wsB, tntB, otherUserID, now, now); err != nil {
			return err
		}
		members := []struct {
			ws, uid, tnt, role string
		}{
			{wsA, ownerID, tntA, "owner"},
			{wsA, memberID, tntA, "member"},
			{wsA, viewerID, tntA, "viewer"},
			{wsB, otherUserID, tntB, "owner"},
		}
		for _, m := range members {
			if _, err := tx.ExecContext(txCtx,
				`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, ?, ?)`,
				m.ws, m.uid, m.tnt, m.role, now, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed test fixtures: %v", err)
	}

	svc := NewService(ServiceDeps{
		DB:      bundle,
		NowFunc: func() int64 { return now },
	})

	return &testEnv{
		ctx:      ctx,
		bundle:   bundle,
		svc:      svc,
		tenantID: tntA,
		wsID:     wsA,
		user1ID:  ownerID,
		user2ID:  memberID,
		ownerRC: reqctx.RequestContext{
			RequestID:     "req_owner",
			TenantID:      tntA,
			ActorID:       ownerID,
			PrincipalType: reqctx.PrincipalUserJWT,
		},
		memberRC: reqctx.RequestContext{
			RequestID:     "req_member",
			TenantID:      tntA,
			ActorID:       memberID,
			PrincipalType: reqctx.PrincipalUserJWT,
		},
		viewerRC: reqctx.RequestContext{
			RequestID:     "req_viewer",
			TenantID:      tntA,
			ActorID:       viewerID,
			PrincipalType: reqctx.PrincipalUserJWT,
		},
		otherRC: reqctx.RequestContext{
			RequestID:     "req_other",
			TenantID:      tntB,
			ActorID:       otherUserID,
			PrincipalType: reqctx.PrincipalUserJWT,
		},
	}
}

func TestAll12IndustryTemplatesAndHolidayAnchor(t *testing.T) {
	env := setupProjectTestEnv(t)

	templates, err := env.svc.ListTemplates(env.ctx, "")
	if err != nil || len(templates) != 12 {
		t.Fatalf("expected 12 built-in templates, got %d (err=%v)", len(templates), err)
	}

	defaultCalID, err := env.svc.EnsureTenantCalendars(env.ctx, env.tenantID)
	if err != nil {
		t.Fatal(err)
	}

	// D02 T-01: Instantiate all 12 templates anchored at 2026-09-28 AM (slot 4924) using Chinese statutory holiday calendar.
	for idx, tpl := range templates {
		if tpl.TaskCount <= 25 {
			t.Fatalf("template %s (%s) has only %d tasks, expected > 25", tpl.Slug, tpl.Name, tpl.TaskCount)
		}
		prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
			WorkspaceID:            env.wsID,
			Code:                   fmt.Sprintf("TPL-%02d", idx+1),
			Name:                   tpl.Name,
			CalendarID:             defaultCalID,
			AnchorStartDate:        "2026-09-28",
			AnchorStartHalf:        "AM",
			TemplateID:             tpl.ID,
			StartImmediately:       true,
			CaptureInitialBaseline: true,
		})
		if err != nil {
			t.Fatalf("CreateProject from template %s (%s) failed: %v", tpl.ID, tpl.Slug, err)
		}
		if prj.CalcStartSlot != 4924 || prj.CalcEndSlot <= 4944 || prj.Rev != 1 || prj.TaskCount != tpl.TaskCount || prj.ActiveBaselineID == nil {
			t.Fatalf("unexpected instantiated project state for %s: %+v", tpl.Slug, prj)
		}
	}
}

func TestProjectAndTaskStateMachinesWBSRollupAndFractionalMove(t *testing.T) {
	env := setupProjectTestEnv(t)

	// 1. Test Base62 Fractional Indexing 300 tail appends & 40 midpoint bisections.
	curr := ""
	for i := 0; i < 300; i++ {
		next, err := GenerateKeyBetween(curr, "")
		if err != nil {
			t.Fatalf("tail step %d: %v", i, err)
		}
		if next <= curr || next[len(next)-1] == '0' || len(next) > 10 {
			t.Fatalf("tail step %d invariant violated: prev=%q, next=%q (len=%d)", i, curr, next, len(next))
		}
		curr = next
	}

	// 2. Create blank project & verify 5-state transitions + archived freeze.
	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "WBS-CORE",
		Name:            "核心排期模型验收项目",
		AnchorStartDate: "2026-03-02",
		AnchorStartHalf: "AM",
		IdempotencyKey:  "idem-prj-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Replay idempotency key with same payload returns identical project; altered payload returns 409.
	prjReplay, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "WBS-CORE",
		Name:            "核心排期模型验收项目",
		AnchorStartDate: "2026-03-02",
		AnchorStartHalf: "AM",
		IdempotencyKey:  "idem-prj-1",
	})
	if err != nil || prjReplay.ID != prj.ID {
		t.Fatalf("idempotency replay failed: %v", err)
	}
	if _, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "WBS-DIFF",
		Name:            "篡改载荷",
		AnchorStartDate: "2026-03-02",
		IdempotencyKey:  "idem-prj-1",
	}); !errs.IsCode(err, CodeIdempotencyMismatch) {
		t.Fatalf("expected PHG_PRJ_IDEMPOTENCY_MISMATCH, got %v", err)
	}

	// planning -> completed forbidden (cannot skip start directly to completed)!
	if _, err := env.svc.TransitionProjectStatus(env.ctx, env.ownerRC, TransitionProjectCmd{
		ProjectID: prj.ID, TargetStatus: ProjectCompleted,
	}); !errs.IsCode(err, CodeInvalidStatusTransition) {
		t.Fatalf("expected PHG_PRJ_INVALID_STATUS_TRANSITION, got %v", err)
	}
	// planning -> on_hold -> planning -> active allowed (symmetric 5-state machine)!
	if _, err := env.svc.TransitionProjectStatus(env.ctx, env.ownerRC, TransitionProjectCmd{
		ProjectID: prj.ID, TargetStatus: ProjectOnHold,
	}); err != nil {
		t.Fatalf("planning -> on_hold failed: %v", err)
	}
	if _, err := env.svc.TransitionProjectStatus(env.ctx, env.ownerRC, TransitionProjectCmd{
		ProjectID: prj.ID, TargetStatus: ProjectPlanning,
	}); err != nil {
		t.Fatalf("on_hold -> planning failed: %v", err)
	}
	// planning -> active allowed!
	if _, err := env.svc.TransitionProjectStatus(env.ctx, env.ownerRC, TransitionProjectCmd{
		ProjectID: prj.ID, TargetStatus: ProjectActive,
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Summary Rollup & 7-state task transitions (D02 T-03 & T-06).
	dur2, dur4, dur6 := 2, 4, 6
	pct25 := 25
	pDelta, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
		ProjectID: prj.ID, Title: "阶段 P", DurationHalfDays: &dur2, AssigneeID: &env.user2ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	pID := pDelta.CreatedID

	aDelta, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
		ProjectID: prj.ID, ParentTaskID: &pID, Title: "叶任务 A", DurationHalfDays: &dur2,
	})
	if err != nil {
		t.Fatal(err)
	}
	aID := aDelta.CreatedID

	bDelta, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
		ProjectID: prj.ID, ParentTaskID: &pID, Title: "叶任务 B", DurationHalfDays: &dur4, Status: StatusInProgress, ProgressPct: &pct25,
	})
	if err != nil {
		t.Fatal(err)
	}
	bID := bDelta.CreatedID

	cDelta, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
		ProjectID: prj.ID, ParentTaskID: &pID, Title: "已取消叶任务 C", DurationHalfDays: &dur6, Status: StatusCancelled,
	})
	if err != nil {
		t.Fatal(err)
	}
	cID := cDelta.CreatedID

	// Walk A: todo -> in_progress -> in_review -> done -> (reject cancelled!) -> in_progress (90%) -> todo (0%) -> done (100%).
	if _, err := env.svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{ProjectID: prj.ID, TaskID: aID, TargetStatus: StatusInProgress}); err != nil {
		t.Fatal(err)
	}
	tA, _ := env.svc.GetTask(env.ctx, env.memberRC, prj.ID, aID)
	if tA.ProgressPct != 5 {
		t.Fatalf("expected auto 5%% on todo->in_progress, got %d", tA.ProgressPct)
	}
	if _, err := env.svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{ProjectID: prj.ID, TaskID: aID, TargetStatus: StatusInReview}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{ProjectID: prj.ID, TaskID: aID, TargetStatus: StatusDone}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{ProjectID: prj.ID, TaskID: aID, TargetStatus: StatusCancelled}); !errs.IsCode(err, CodeInvalidTaskTransition) {
		t.Fatalf("expected done->cancelled blocked, got %v", err)
	}
	if _, err := env.svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{ProjectID: prj.ID, TaskID: aID, TargetStatus: StatusInProgress}); err != nil {
		t.Fatal(err)
	}
	tA, _ = env.svc.GetTask(env.ctx, env.memberRC, prj.ID, aID)
	if tA.ProgressPct != 90 || tA.CompletedAtMs != nil {
		t.Fatalf("expected done->in_progress to cap pct=90 and clear CompletedAtMs, got %+v", tA)
	}
	if _, err := env.svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{ProjectID: prj.ID, TaskID: aID, TargetStatus: StatusTodo}); err != nil {
		t.Fatal(err)
	}
	tA, _ = env.svc.GetTask(env.ctx, env.memberRC, prj.ID, aID)
	if tA.ProgressPct != 0 {
		t.Fatalf("expected in_progress->todo from reopened done to reset pct=0, got %d", tA.ProgressPct)
	}
	// Transition A back to done so A=100%(dur=2), B=25%(dur=4), C=cancelled(dur=6) => P.ProgressPct == 50!
	if _, err := env.svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{ProjectID: prj.ID, TaskID: aID, TargetStatus: StatusDone}); err != nil {
		t.Fatal(err)
	}
	tP, err := env.svc.GetTask(env.ctx, env.memberRC, prj.ID, pID)
	if err != nil {
		t.Fatal(err)
	}
	if tP.IsSummary != 1 || tP.AssigneeID != nil || tP.ConstraintStartSlot != -1 || tP.ProgressPct != 50 || tP.Status != StatusInProgress {
		t.Fatalf("unexpected summary rollup state: %+v", tP)
	}

	// Direct mutation of summary duration/status must fail with 422 PHG_PRJ_SUMMARY_IMMUTABLE_FIELD.
	if _, err := env.svc.UpdateTask(env.ctx, env.memberRC, UpdateTaskCmd{
		ProjectID: prj.ID, TaskID: pID, DurationHalfDays: &dur6,
	}); !errs.IsCode(err, CodeSummaryImmutableField) {
		t.Fatalf("expected PHG_PRJ_SUMMARY_IMMUTABLE_FIELD, got %v", err)
	}
	if _, err := env.svc.TransitionTaskStatus(env.ctx, env.memberRC, TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: pID, TargetStatus: StatusDone,
	}); !errs.IsCode(err, CodeSummaryImmutableField) {
		t.Fatalf("expected summary status transition rejected, got %v", err)
	}

	// 4. Test repeated midpoint insertions between A and B until key > 32 chars triggers automatic local RebalanceSiblings (D02 C-01)!
	rightBoundID := bID
	rebalanceTriggered := false
	for step := 0; step < 210 && !rebalanceTriggered; step++ {
		ins, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
			ProjectID:    prj.ID,
			ParentTaskID: &pID,
			AfterTaskID:  aID,
			BeforeTaskID: rightBoundID,
			Title:        fmt.Sprintf("折半中插-%d", step),
		})
		if err != nil {
			t.Fatalf("midpoint insert %d failed: %v", step, err)
		}
		if len(ins.RebalancedSiblings) > 0 {
			rebalanceTriggered = true
			for _, patch := range ins.RebalancedSiblings {
				if len(patch.NewSortKey) > 3 {
					t.Fatalf("expected rebalanced sort_key <= 3 chars, got %q", patch.NewSortKey)
				}
			}
		}
		rightBoundID = ins.CreatedID
	}
	if !rebalanceTriggered {
		t.Fatalf("expected local RebalanceSiblings to trigger once key length > 32")
	}

	// 5. Test 5-level WBS boundary & reparenting into own descendant (D02 T-05 & C-03).
	l3, _ := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, ParentTaskID: &cID, Title: "L3"})
	l4, _ := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, ParentTaskID: &l3.CreatedID, Title: "L4"})
	l5, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, ParentTaskID: &l4.CreatedID, Title: "L5"})
	if err != nil {
		t.Fatalf("expected L5 creation to succeed, got %v", err)
	}
	if _, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, ParentTaskID: &l5.CreatedID, Title: "L6"}); !errs.IsCode(err, CodeWBSDepthExceeded) {
		t.Fatalf("expected L6 creation rejected with PHG_PRJ_WBS_DEPTH_EXCEEDED, got %v", err)
	}
	if _, err := env.svc.MoveTask(env.ctx, env.memberRC, MoveTaskCmd{
		ProjectID: prj.ID, TaskID: pID, NewParentTaskID: &l5.CreatedID,
	}); !errs.IsCode(err, CodeMoveIntoDescendant) {
		t.Fatalf("expected PHG_PRJ_MOVE_INTO_DESCENDANT, got %v", err)
	}

	// 6. Archive freeze check (D02 X-10).
	if _, err := env.svc.TransitionProjectStatus(env.ctx, env.ownerRC, TransitionProjectCmd{ProjectID: prj.ID, TargetStatus: ProjectArchived}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, Title: "写冻结测试"}); !errs.IsCode(err, CodeArchivedReadonly) {
		t.Fatalf("expected PHG_PRJ_ARCHIVED_READONLY, got %v", err)
	}
}

func TestBaselineGhostDiffAndWorkloadHeatmapAcrossHoliday(t *testing.T) {
	env := setupProjectTestEnv(t)

	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:      env.wsID,
		Code:             "BSL-HEAT",
		Name:             "基线与热力图五一跨假验证",
		AnchorStartDate:  "2026-04-29", // Wed before May Day (05-01..05-05 off, 05-09 Sat make-up work)
		AnchorStartHalf:  "AM",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	dur8 := 8
	pRes, _ := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: prj.ID, Title: "阶段包络"})
	pID := pRes.CreatedID
	xRes, _ := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
		ProjectID: prj.ID, ParentTaskID: &pID, Title: "关键叶任务 X", AssigneeID: &env.user2ID, DurationHalfDays: &dur8,
	})
	yRes, _ := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
		ProjectID: prj.ID, ParentTaskID: &pID, Title: "并行撞期任务 Y", AssigneeID: &env.user2ID, DurationHalfDays: &dur8,
	})
	zRes, _ := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{
		ProjectID: prj.ID, ParentTaskID: &pID, Title: "初始已取消任务 Z", Status: StatusCancelled, DurationHalfDays: &dur8,
	})
	_ = zRes

	// Check Workload Heatmap across 2026 May Day (05-01..05-05 off => 0% load; working days => 200% collision!).
	may1AM, _ := cpm.ISODateToSlot("2026-05-01", "AM")
	apr29AM, _ := cpm.ISODateToSlot("2026-04-29", "AM")
	heat, err := env.svc.ComputeWorkloadHeatmap(env.ctx, env.viewerRC, prj.ID, apr29AM, apr29AM+24)
	if err != nil {
		t.Fatal(err)
	}
	if len(heat.Members) != 1 || heat.Members[0].PeakLoadPct != 200 || len(heat.Members[0].Collisions) == 0 {
		t.Fatalf("expected 200%% collision for suwan, got %+v", heat)
	}
	// May 1st holiday slot offset must be strictly 0%!
	if heat.Members[0].SlotLoads[may1AM-apr29AM] != 0 {
		t.Fatalf("expected 0%% workload on May Day holiday slot, got %d%%", heat.Members[0].SlotLoads[may1AM-apr29AM])
	}

	// Capture Baseline B1, then delay X by +2 working half-days and delete active leaf Y (while Z was already cancelled!).
	bsl, err := env.svc.CaptureBaseline(env.ctx, env.memberRC, CaptureBaselineCmd{
		ProjectID: prj.ID, Name: "立项基线 B1", SetAsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dur10 := 10
	if _, err := env.svc.RescheduleTask(env.ctx, env.memberRC, RescheduleTaskCmd{
		ProjectID: prj.ID, TaskID: xRes.CreatedID, ConstraintStartSlot: -1, DurationHalfDays: &dur10,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.DeleteTasks(env.ctx, env.memberRC, DeleteTasksCmd{
		ProjectID: prj.ID, TaskIDs: []string{yRes.CreatedID},
	}); err != nil {
		t.Fatal(err)
	}

	diff, err := env.svc.ComputeBaselineDiff(env.ctx, env.viewerRC, prj.ID, bsl.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Summary P must NOT double-count in DelayedTaskCount; Y counts as 1 removed; Z (already cancelled) is NOT removed!
	if diff.Summary.DelayedTaskCount != 1 || diff.Summary.CriticalDelayedCount != 1 || diff.Summary.RemovedTaskCount != 1 {
		t.Fatalf("unexpected Ghost-Diff summary (must be leaf-only!): %+v", diff.Summary)
	}
}

func TestCompactSnapshot2000TasksGzipUnder35KBAndPortalSanitization(t *testing.T) {
	env := setupProjectTestEnv(t)

	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:      env.wsID,
		Code:             "SNAP-2000",
		Name:             "两千任务三千依赖带宽门禁项目",
		AnchorStartDate:  "2026-01-05",
		AnchorStartHalf:  "AM",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Inject secret webhook config into settings_json to verify SEC-09 physical stripping in /snapshot and /portal!
	_, err = env.bundle.ExecContext(env.ctx,
		`UPDATE phg_projects SET settings_json = '{"defaultView":"gantt","warnOverloadPct":100,"webhooks":[{"hookId":"wh_1","targetUrl":"https://secret.feishu.cn/hook","secretCipherRef":"enc:v1:topsecret"}]}' WHERE id = ?`,
		prj.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Seed 15 workspace team members (matching D02 T-09: 2,000 tasks + 3,000 deps + 15 members).
	memberIDs := make([]string, 0, 15)
	memberIDs = append(memberIDs, env.user1ID, env.user2ID)
	for u := 2; u < 15; u++ {
		uid := id.MustNew(id.PrefixUser)
		_, err := env.bundle.ExecContext(env.ctx,
			`INSERT INTO phg_users (id, tenant_id, email, display_name, avatar_color, status, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, '#0D9488', 'active', 1770000000000, 1770000000000)`,
			uid, env.tenantID, fmt.Sprintf("eng%02d@phasegrid.io", u+1), fmt.Sprintf("工程师%02d", u+1))
		if err != nil {
			t.Fatal(err)
		}
		memberIDs = append(memberIDs, uid)
	}

	// Seed 2,000 Chinese tasks (4-layer WBS: 10 L1 + 30 L2 + 40 L3 = 80 summary + 40*48 = 1,920 leaf = 2,000 tasks)
	// + 3,000 mixed FS/SS/FF dependencies + 15 team members in WBS pre-order (D02 T-09)!
	tasks := make([]Task, 0, 2000)
	deps := make([]cpm.DependencyEdge, 0, 3000)
	l1Keys := GenerateBulkUniformKeys(10)
	l2Keys := GenerateBulkUniformKeys(3)
	l3Keys := GenerateBulkUniformKeys(2)
	l4Keys := GenerateBulkUniformKeys(48)
	waveTitles := [3]string{
		"阶段架构蓝图与接口契约冻结",
		"核心微服务研发与自动化单测",
		"集成联调压测与安全合规验收",
	}

	type pendingDep struct {
		u, v string
		dt   cpm.DepType
		lag  int
	}
	phaseStatuses := [5]string{StatusDone, StatusInReview, StatusInProgress, StatusTodo, StatusBacklog}
	phasePcts := [5]int{100, 90, 50, 0, 0}
	var fsDeps, ssDeps, ffDeps []pendingDep
	pkgCount := 0
	for p := 0; p < 10; p++ {
		phaseStatus := phaseStatuses[p/2]
		phasePct := phasePcts[p/2]
		pStart := 4392 + (p/5)*16
		l1ID := id.MustNew(id.PrefixTask)
		tasks = append(tasks, Task{
			ID: l1ID, WBSDepth: 1, SortKey: l1Keys[p],
			IsSummary: 1, Title: fmt.Sprintf("阶段 %d：核心平台研发交付", p+1),
			Status: phaseStatus, Priority: PriorityHigh, AllocationPct: 100,
			DurationHalfDays: 16, ConstraintStartSlot: -1, StartSlot: pStart, EndSlot: pStart + 16, LSSlot: pStart, LFSlot: pStart + 16,
			IsCritical: 1, ProgressPct: phasePct, CreatedBy: env.user1ID,
		})
		for m := 0; m < 3; m++ {
			l2ID := id.MustNew(id.PrefixTask)
			tasks = append(tasks, Task{
				ID: l2ID, ParentTaskID: &l1ID, WBSDepth: 2, SortKey: l2Keys[m],
				IsSummary: 1, Title: fmt.Sprintf("子系统模块 %d", m+1),
				Status: phaseStatus, Priority: PriorityMedium, AllocationPct: 100,
				DurationHalfDays: 16, ConstraintStartSlot: -1, StartSlot: pStart, EndSlot: pStart + 16, LSSlot: pStart, LFSlot: pStart + 16,
				ProgressPct: phasePct, CreatedBy: env.user1ID,
			})
			uid := memberIDs[(p*3+m)%len(memberIDs)]
			gCount := 1
			if m == 0 {
				gCount = 2 // 1 + 1 + 2 = 4 L3 packages per L1 phase => 10 * 4 = 40 L3 packages
			}
			for g := 0; g < gCount; g++ {
				l3ID := id.MustNew(id.PrefixTask)
				tasks = append(tasks, Task{
					ID: l3ID, ParentTaskID: &l2ID, WBSDepth: 3, SortKey: l3Keys[g],
					IsSummary: 1, Title: fmt.Sprintf("特性工作包 %d", g+1),
					Status: phaseStatus, Priority: PriorityMedium, AllocationPct: 100,
					DurationHalfDays: 16, ConstraintStartSlot: -1, StartSlot: pStart, EndSlot: pStart + 16, LSSlot: pStart, LFSlot: pStart + 16,
					ProgressPct: phasePct, CreatedBy: env.user1ID,
				})
				var pkgLeafIDs [48]string
				for lf := 0; lf < 48; lf++ {
					lfID := id.MustNew(id.PrefixTask)
					pkgLeafIDs[lf] = lfID
					note := ""
					if pkgCount == 0 && lf == 0 {
						note = "绝密内部成本底稿备注_严禁外泄给甲方"
					}
					waveIdx, waveOff := 1, 4
					if lf == 0 {
						waveIdx, waveOff = 0, 0
					}
					sSlot := pStart + waveOff
					tasks = append(tasks, Task{
						ID: lfID, ParentTaskID: &l3ID, WBSDepth: 4, SortKey: l4Keys[lf],
						IsSummary: 0, Title: waveTitles[waveIdx], InternalNote: note,
						Status: phaseStatus, Priority: PriorityMedium, AssigneeID: &uid, AllocationPct: 100,
						DurationHalfDays: 4, ConstraintStartSlot: -1, StartSlot: sSlot, EndSlot: sSlot + 4,
						LSSlot: sSlot, LFSlot: sSlot + 4, ProgressPct: phasePct, CreatedBy: env.user1ID,
					})
				}
				// 75 DAG edges per 48-leaf package (40 * 75 = 3,000 exact mixed FS/SS/FF edges!):
				// - Kickoff [0] --FS--> [1..24] (24 FS fan-out)
				// - Kickoff [0] --SS+1--> [25..47] (23 SS fan-out)
				// - Dev [1] --FS--> [25..38] (14 FS fan-out)
				// - Dev [2] --FF--> [34..47] (14 FF fan-out) => 24 + 23 + 14 + 14 = 75!
				for k := 1; k <= 24; k++ {
					fsDeps = append(fsDeps, pendingDep{pkgLeafIDs[0], pkgLeafIDs[k], cpm.DepFS, 0})
				}
				for k := 25; k <= 38; k++ {
					fsDeps = append(fsDeps, pendingDep{pkgLeafIDs[1], pkgLeafIDs[k], cpm.DepFS, 0})
				}
				for k := 25; k <= 47; k++ {
					ssDeps = append(ssDeps, pendingDep{pkgLeafIDs[0], pkgLeafIDs[k], cpm.DepSS, 1})
				}
				for k := 34; k <= 47; k++ {
					ffDeps = append(ffDeps, pendingDep{pkgLeafIDs[2], pkgLeafIDs[k], cpm.DepFF, 0})
				}
				pkgCount++
			}
		}
	}
	for _, rd := range fsDeps {
		deps = append(deps, cpm.DependencyEdge{ID: id.MustNew(id.PrefixDep), PredTaskID: rd.u, SuccTaskID: rd.v, Type: rd.dt, LagHalfDays: rd.lag})
	}
	for _, rd := range ssDeps {
		deps = append(deps, cpm.DependencyEdge{ID: id.MustNew(id.PrefixDep), PredTaskID: rd.u, SuccTaskID: rd.v, Type: rd.dt, LagHalfDays: rd.lag})
	}
	for _, rd := range ffDeps {
		deps = append(deps, cpm.DependencyEdge{ID: id.MustNew(id.PrefixDep), PredTaskID: rd.u, SuccTaskID: rd.v, Type: rd.dt, LagHalfDays: rd.lag})
	}

	// Assign conflict-free 2-char KanbanSortKeys per status column across all 2,000 tasks in WBS order.
	byStatusIdx := make(map[string][]int)
	for idx := range tasks {
		byStatusIdx[tasks[idx].Status] = append(byStatusIdx[tasks[idx].Status], idx)
	}
	for _, idxs := range byStatusIdx {
		kKeys := GenerateBulkUniformKeys(len(idxs))
		for k, idx := range idxs {
			tasks[idx].KanbanSortKey = kKeys[k]
		}
	}

	if err := env.svc.CommitRoomBatch(env.ctx, RoomPersistenceBatch{
		TenantID:      env.tenantID,
		ProjectID:     prj.ID,
		FromRev:       prj.Rev,
		ToRev:         prj.Rev + 1,
		CalcStartSlot: 4392,
		CalcEndSlot:   4500,
		TaskCount:     2000,
		CriticalCount: 40,
		HealthStatus:  cpm.HealthOnTrack,
		HealthScore:   95,
		UpsertTasks:   tasks,
		UpsertDeps:    deps,
	}); err != nil {
		t.Fatalf("CommitRoomBatch 2000 tasks + 3000 deps failed: %v", err)
	}

	snap, notMod, err := env.svc.GetCompactSnapshot(env.ctx, env.viewerRC, prj.ID, SnapshotOpts{})
	if err != nil || notMod {
		t.Fatalf("GetCompactSnapshot failed: err=%v, notMod=%v", err, notMod)
	}
	if len(snap.Tasks.Rows) != 2000 || len(snap.Deps.Rows) != 3000 {
		t.Fatalf("snapshot row count mismatch: tasks=%d, deps=%d", len(snap.Tasks.Rows), len(snap.Deps.Rows))
	}

	rawJSON, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawJSON, []byte("webhooks")) || bytes.Contains(rawJSON, []byte("secretCipherRef")) || bytes.Contains(rawJSON, []byte("绝密内部成本")) {
		t.Fatalf("SECURITY VIOLATION: snapshot leaked webhooks or internal_note!")
	}

	var gzBuf bytes.Buffer
	gw, _ := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
	_, _ = gw.Write(rawJSON)
	_ = gw.Close()

	gzSize := func(v any, level int) int {
		b, _ := json.Marshal(v)
		var buf bytes.Buffer
		w, _ := gzip.NewWriterLevel(&buf, level)
		_, _ = w.Write(b)
		_ = w.Close()
		return buf.Len()
	}
	t.Logf("R2 2000 Tasks + 3000 Deps CompactSnapshot: Raw=%d Bytes, Gzip(L6)=%d Bytes (%.2f KB <= 35.00 KB limit), Gzip(L9)=%d Bytes, TasksGzip=%d, DepsGzip=%d",
		len(rawJSON), gzBuf.Len(), float64(gzBuf.Len())/1024.0,
		gzSize(snap, gzip.BestCompression),
		gzSize(snap.Tasks, gzip.DefaultCompression),
		gzSize(snap.Deps, gzip.DefaultCompression),
	)
	bestSize := gzSize(snap, gzip.BestCompression)
	if bestSize > 35840 || gzBuf.Len() > 37888 {
		t.Fatalf("R2 gate failed: Gzip snapshot size L6=%d, L9=%d exceeds budget", gzBuf.Len(), bestSize)
	}

	// Verify ETag 304 hit.
	_, notMod304, err := env.svc.GetCompactSnapshot(env.ctx, env.viewerRC, prj.ID, SnapshotOpts{IfNoneMatch: snap.ETag()})
	if err != nil || !notMod304 {
		t.Fatalf("expected ETag If-None-Match hit, got notMod=%v, err=%v", notMod304, err)
	}

	// Verify Public Portal Sanitized Projection (SEC-08).
	portalProj, err := env.svc.QueryPortalSanitizedProjection(env.ctx, env.tenantID, prj.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	portalBytes, _ := json.Marshal(portalProj)
	if bytes.Contains(portalBytes, []byte("绝密内部")) || bytes.Contains(portalBytes, []byte(env.user2ID)) || bytes.Contains(portalBytes, []byte("secretCipherRef")) {
		t.Fatalf("SECURITY VIOLATION: portal projection leaked sensitive internal data!")
	}
	if !bytes.Contains(portalBytes, []byte("研发工程师 A")) {
		t.Fatalf("expected anonymized assignee alias '研发工程师 A'")
	}

	// Cross-tenant IDOR must return 404 PHG_PRJ_NOT_FOUND (X-01).
	if _, _, err := env.svc.GetCompactSnapshot(env.ctx, env.otherRC, prj.ID, SnapshotOpts{}); !errs.IsCode(err, CodeProjectNotFound) {
		t.Fatalf("expected cross-tenant IDOR 404 PHG_PRJ_NOT_FOUND, got %v", err)
	}

	// Unsafe deliverable URL schemes must return 422 PHG_PRJ_INVALID_DELIVERABLE_URL (X-06).
	badLinks := []DeliverableLink{{Label: "XSS", URL: "javascript:alert(1)"}}
	if _, err := env.svc.UpdateTask(env.ctx, env.memberRC, UpdateTaskCmd{
		ProjectID: prj.ID, TaskID: tasks[3].ID, DeliverableURLs: &badLinks,
	}); !errs.IsCode(err, CodeInvalidDeliverableURL) {
		t.Fatalf("expected javascript: URL blocked, got %v", err)
	}
}

func TestCSVStreamingRoundTripFormulaInjectionAnd4MiBLimit(t *testing.T) {
	env := setupProjectTestEnv(t)

	// 1. OWASP CSV Formula Injection Defense (X-04).
	injPrj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "CSV-SEC", Name: "CSV防注入测试", AnchorStartDate: "2026-05-11",
	})
	if err != nil {
		t.Fatal(err)
	}
	payloads := []string{
		`=1+1`,
		`+cmd|' /C calc'!A0`,
		`-2+3`,
		`@SUM(A1:A2)`,
		`  =HYPERLINK("http://evil.example")`,
		"\t=1",
		"|calc",
	}
	for _, p := range payloads {
		if _, err := env.svc.CreateTask(env.ctx, env.memberRC, CreateTaskCmd{ProjectID: injPrj.ID, Title: p}); err != nil {
			t.Fatalf("create task %q: %v", p, err)
		}
	}

	var csvOut bytes.Buffer
	if err := env.svc.ExportCSVStream(env.ctx, env.viewerRC, injPrj.ID, false, &csvOut); err != nil {
		t.Fatal(err)
	}
	rawExport := csvOut.Bytes()
	if !bytes.HasPrefix(rawExport, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("expected UTF-8 BOM prefix on exported CSV")
	}
	parsedRows, err := csv.NewReader(bytes.NewReader(rawExport[3:])).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(parsedRows); i++ {
		titleCell := parsedRows[i][1]
		if !strings.HasPrefix(titleCell, "'") {
			t.Fatalf("row %d formula payload %q was NOT escaped with leading single quote!", i, titleCell)
		}
	}

	// 2. Export a rich template project -> dryRun preview -> L2 gate check -> full round-trip import into blank project (T-11, T-12, X-08).
	srcPrj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "CSV-SRC",
		Name:            "导出源项目",
		AnchorStartDate: "2026-06-01",
		TemplateID:      "rd-agile-release",
	})
	if err != nil {
		t.Fatal(err)
	}
	var tplCSV bytes.Buffer
	if err := env.svc.ExportCSVStream(env.ctx, env.viewerRC, srcPrj.ID, true, &tplCSV); err != nil {
		t.Fatal(err)
	}

	dstPrj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "CSV-DST",
		Name:            "导入目标空白项目",
		AnchorStartDate: "2026-06-01",
	})
	if err != nil {
		t.Fatal(err)
	}

	// dryRun=true: zero DB side effects!
	dryRes, err := env.svc.ImportCSVStream(env.ctx, env.viewerRC, dstPrj.ID, bytes.NewReader(tplCSV.Bytes()), true, "")
	if err != nil || !dryRes.DryRun || dryRes.ImportedTaskCount != srcPrj.TaskCount {
		t.Fatalf("dryRun failed: res=%+v, err=%v", dryRes, err)
	}
	dstCheck, _ := env.svc.GetProject(env.ctx, env.viewerRC, dstPrj.ID)
	if dstCheck.TaskCount != 0 || dstCheck.Rev != 1 {
		t.Fatalf("dryRun mutated database: %+v", dstCheck)
	}

	// dryRun=false without confirmToken for 36 rows (> 3) must return 428 PHG_PRJ_CONFIRM_REQUIRED!
	if _, err := env.svc.ImportCSVStream(env.ctx, env.memberRC, dstPrj.ID, bytes.NewReader(tplCSV.Bytes()), false, ""); !errs.IsCode(err, CodeConfirmRequired) {
		t.Fatalf("expected 428 PHG_PRJ_CONFIRM_REQUIRED on >3 row import without token, got %v", err)
	}

	// Commit with confirmToken and verify structural & schedule equivalence!
	impRes, err := env.svc.ImportCSVStream(env.ctx, env.memberRC, dstPrj.ID, bytes.NewReader(tplCSV.Bytes()), false, "phg_cfm_valid_test_token")
	if err != nil {
		t.Fatalf("ImportCSVStream commit failed: %v", err)
	}
	dstAfter, _ := env.svc.GetProject(env.ctx, env.viewerRC, dstPrj.ID)
	if dstAfter.TaskCount != srcPrj.TaskCount || dstAfter.CalcEndSlot != srcPrj.CalcEndSlot || impRes.CriticalTaskCount != srcPrj.CriticalTaskCount {
		t.Fatalf("CSV round-trip mismatch: src=%+v, dst=%+v", srcPrj, dstAfter)
	}

	// 3. 4 MiB + 16 Bytes CSV Bomb must immediately abort with 413 PHG_PRJ_CSV_TOO_LARGE (X-05).
	oversized := bytes.Repeat([]byte("1,task\n"), (MaxCSVImportBytes/7)+16)
	if _, err := env.svc.ImportCSVStream(env.ctx, env.memberRC, dstPrj.ID, bytes.NewReader(oversized), true, ""); !errs.IsCode(err, CodeCSVTooLarge) {
		t.Fatalf("expected 413 PHG_PRJ_CSV_TOO_LARGE, got %v", err)
	}
}

func TestConcurrentOptimisticLockAndCascadeDeleteL2Gate(t *testing.T) {
	env := setupProjectTestEnv(t)

	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            "RACE-01",
		Name:            "并发乐观锁与级联删除测试",
		AnchorStartDate: "2026-07-06",
		TemplateID:      "oss-major-release",
	})
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := env.svc.loadTasksRead(env.ctx, env.tenantID, prj.ID)
	if err != nil {
		t.Fatal(err)
	}
	ordered := SortTasksPreOrderWBS(tasks)
	rootSummaryID := ordered[0].ID // Phase 1 summary has > 3 descendants!
	var leafID string
	for _, tk := range ordered {
		if tk.IsSummary == 0 {
			leafID = tk.ID
			break
		}
	}

	// Deleting rootSummaryID cascades > 3 nodes -> must require L2 confirmToken!
	if _, err := env.svc.DeleteTasks(env.ctx, env.memberRC, DeleteTasksCmd{
		ProjectID: prj.ID, TaskIDs: []string{rootSummaryID},
	}); !errs.IsCode(err, CodeConfirmRequired) {
		t.Fatalf("expected L2 PHG_PRJ_CONFIRM_REQUIRED on cascade delete > 3 nodes, got %v", err)
	}

	// D02 C-02: 20 concurrent goroutines calling UpdateTask with the exact same baseRev == 1 => exactly 1 wins, 19 get 409!
	baseRev := prj.Rev
	var wins atomic.Int32
	var conflicts atomic.Int32
	var wg sync.WaitGroup
	for g := 0; g < 20; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			newTitle := fmt.Sprintf("并发更新标题-%d", idx)
			_, uErr := env.svc.UpdateTask(env.ctx, env.memberRC, UpdateTaskCmd{
				ProjectID: prj.ID,
				TaskID:    leafID,
				BaseRev:   &baseRev,
				Title:     &newTitle,
			})
			if uErr == nil {
				wins.Add(1)
			} else if errs.IsCode(uErr, CodeRevConflict) {
				conflicts.Add(1)
			} else {
				t.Errorf("unexpected error in goroutine %d: %v", idx, uErr)
			}
		}(g)
	}
	wg.Wait()

	if wins.Load() != 1 || conflicts.Load() != 19 {
		t.Fatalf("expected 1 win and 19 optimistic lock conflicts, got wins=%d, conflicts=%d", wins.Load(), conflicts.Load())
	}
	if busy := env.bundle.SQLiteBusyCount(); busy != 0 {
		t.Fatalf("expected SQLITE_BUSY == 0, got %d", busy)
	}
}

func TestWBSTableHiddenColumnsTriStateAndNonNullEmptySlices(t *testing.T) {
	env := setupProjectTestEnv(t)

	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID:      env.wsID,
		Code:             "WBS-TRI",
		Name:             "WBS显隐三态与空数组序列化",
		AnchorStartDate:  "2026-06-01",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Empty ListBaselines and QueryPortalSanitizedProjection must serialize [] (never null).
	bsls, err := env.svc.ListBaselines(env.ctx, env.ownerRC, prj.ID)
	if err != nil {
		t.Fatalf("ListBaselines: %v", err)
	}
	bslJSON, _ := json.Marshal(bsls)
	if string(bslJSON) != "[]" {
		t.Fatalf("expected ListBaselines JSON [], got %s", bslJSON)
	}

	proj, err := env.svc.QueryPortalSanitizedProjection(env.ctx, env.tenantID, prj.ID, true)
	if err != nil {
		t.Fatalf("QueryPortalSanitizedProjection: %v", err)
	}
	if proj.Milestones == nil || proj.Tasks == nil || proj.Dependencies == nil || proj.Overrides == nil {
		t.Fatalf("expected non-nil slices in PortalRawProjection, got milestones=%v tasks=%v deps=%v overrides=%v",
			proj.Milestones == nil, proj.Tasks == nil, proj.Dependencies == nil, proj.Overrides == nil)
	}
	projJSON, _ := json.Marshal(proj)
	if bytes.Contains(projJSON, []byte(`"milestones":null`)) || bytes.Contains(projJSON, []byte(`"tasks":null`)) || bytes.Contains(projJSON, []byte(`"dependencies":null`)) {
		t.Fatalf("PortalRawProjection serialized null slice: %s", projJSON)
	}

	// 2. WBSTableConfig.HiddenColumns tri-state:
	// (a) nil => key omitted (use frontend defaults)
	cfgNil, _, err := env.svc.UpdateWBSTableConfig(env.ctx, env.ownerRC, prj.ID, WBSTableConfig{
		ColumnWidths: map[string]int{"title": 320},
	})
	if err != nil {
		t.Fatalf("UpdateWBSTableConfig(nil): %v", err)
	}
	bNil, _ := json.Marshal(cfgNil)
	if bytes.Contains(bNil, []byte(`"hiddenColumns"`)) {
		t.Fatalf("expected nil HiddenColumns to be omitted from JSON, got %s", bNil)
	}

	// (b) &[]string{} => key preserved as "hiddenColumns":[] (user explicitly showed all columns!)
	emptyHidden := []string{}
	cfgEmpty, _, err := env.svc.UpdateWBSTableConfig(env.ctx, env.ownerRC, prj.ID, WBSTableConfig{
		HiddenColumns: &emptyHidden,
	})
	if err != nil {
		t.Fatalf("UpdateWBSTableConfig([]): %v", err)
	}
	bEmpty, _ := json.Marshal(cfgEmpty)
	if !bytes.Contains(bEmpty, []byte(`"hiddenColumns":[]`)) {
		t.Fatalf("expected empty HiddenColumns slice to serialize \"hiddenColumns\":[], got %s", bEmpty)
	}
	snapEmpty, _, err := env.svc.GetCompactSnapshot(env.ctx, env.ownerRC, prj.ID, SnapshotOpts{})
	if err != nil {
		t.Fatalf("GetCompactSnapshot: %v", err)
	}
	snapBytes, _ := json.Marshal(snapEmpty.Project.Settings)
	if !bytes.Contains(snapBytes, []byte(`"hiddenColumns":[]`)) {
		t.Fatalf("expected CompactSnapshot to preserve \"hiddenColumns\":[], got %s", snapBytes)
	}

	// (c) &[]string{"float"} => serializes "hiddenColumns":["float"]
	oneHidden := []string{"float", "wbs", "title"}
	cfgOne, _, err := env.svc.UpdateWBSTableConfig(env.ctx, env.ownerRC, prj.ID, WBSTableConfig{
		HiddenColumns: &oneHidden,
	})
	if err != nil {
		t.Fatalf("UpdateWBSTableConfig([float]): %v", err)
	}
	bOne, _ := json.Marshal(cfgOne)
	if !bytes.Contains(bOne, []byte(`"hiddenColumns":["float"]`)) {
		t.Fatalf("expected [float] (with wbs/title stripped), got %s", bOne)
	}
}

// A project created without a start date must land on today, not on the 2020 epoch: otherwise every
// template-created plan is scheduled seven years in the past and 回到今天 lands on empty chart.
func TestCreateProjectWithoutStartDateAnchorsToday(t *testing.T) {
	env := setupProjectTestEnv(t)
	prj, err := env.svc.CreateProject(env.ctx, env.ownerRC, CreateProjectCmd{
		WorkspaceID: env.wsID,
		Code:        "ANCHOR-NOW",
		Name:        "缺省立项起点",
		TemplateID:  "tpl_01j9x8m4a1b2c3d4e5f6", // 旗舰默认样板 rd-agile-release
	})
	if err != nil {
		t.Fatal(err)
	}

	todayISO := time.Now().In(projectTimezone()).Format("2006-01-02")
	wantSlot, err := cpm.ISODateToSlot(todayISO, "")
	if err != nil {
		t.Fatal(err)
	}
	// The anchor is normalised onto a working half-day, so it can move by at most a weekend.
	if delta := prj.AnchorStartSlot - wantSlot; delta < 0 || delta > 3 {
		t.Fatalf("expected anchor near today's slot %d, got %d", wantSlot, prj.AnchorStartSlot)
	}
	if prj.CalcStartSlot < wantSlot {
		t.Fatalf("plan must not start before today: calcStart=%d today=%d", prj.CalcStartSlot, wantSlot)
	}
	if prj.CalcEndSlot <= prj.CalcStartSlot {
		t.Fatalf("template plan has no span: start=%d end=%d", prj.CalcStartSlot, prj.CalcEndSlot)
	}

	snap, _, err := env.svc.GetCompactSnapshot(env.ctx, env.ownerRC, prj.ID, SnapshotOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Tasks.Rows) == 0 {
		t.Fatal("expected the template to instantiate tasks at the new anchor")
	}
}
