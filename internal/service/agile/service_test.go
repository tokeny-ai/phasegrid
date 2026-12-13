package agile_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/agile"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
)

type testFixture struct {
	bundle *db.DBBundle
	bus    *events.Bus
	gov    *governance.Service
	svc    *agile.Service

	mu    sync.Mutex
	nowMs int64

	tntA, tntB string
	wsA, wsB   string
	usrA, usrB string
	prjA, prjB string

	summaryA string
	taskA1   string // requirement
	taskA2   string // task
	taskA3   string // bug
	taskA4   string // subtask
	taskB1   string
}

func newFixture(t *testing.T) *testFixture {
	t.Helper()
	return newFixtureWith(t, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(t.TempDir(), "agile_test.db"),
		AutoMigrate: true,
	}, "")
}

// newFixtureWith seeds the fixture on any engine; suffix keeps globally unique slugs and emails apart when
// several runs share one MySQL database.
func newFixtureWith(t *testing.T, cfg db.Config, suffix string) *testFixture {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	bundle, err := db.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	bus := events.NewBus()
	gov := governance.NewService(governance.ServiceConfig{
		DB:                 bundle,
		Mode:               "local",
		Version:            "v1.2.0-test",
		BackupDir:          filepath.Join(tmp, "backups"),
		MaxRetainedBackups: 2,
	})

	// Fixed initial clock: 2026-05-01 10:00:00 CST (02:00:00 UTC)
	initNow := time.Date(2026, 5, 1, 2, 0, 0, 0, time.UTC).UnixMilli()
	f := &testFixture{
		bundle:   bundle,
		bus:      bus,
		gov:      gov,
		nowMs:    initNow,
		tntA:     id.MustNew(id.PrefixTenant),
		tntB:     id.MustNew(id.PrefixTenant),
		wsA:      id.MustNew(id.PrefixWorkspace),
		wsB:      id.MustNew(id.PrefixWorkspace),
		usrA:     id.MustNew(id.PrefixUser),
		usrB:     id.MustNew(id.PrefixUser),
		prjA:     id.MustNew(id.PrefixProject),
		prjB:     id.MustNew(id.PrefixProject),
		summaryA: id.MustNew(id.PrefixTask),
		taskA1:   id.MustNew(id.PrefixTask),
		taskA2:   id.MustNew(id.PrefixTask),
		taskA3:   id.MustNew(id.PrefixTask),
		taskA4:   id.MustNew(id.PrefixTask),
		taskB1:   id.MustNew(id.PrefixTask),
	}
	f.svc = agile.NewService(agile.Config{
		DB:     bundle,
		Events: bus,
		Audit:  gov.Audit,
		NowFunc: func() int64 {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.nowMs
		},
	})

	calA := id.MustNew(id.PrefixCalendar)
	calB := id.MustNew(id.PrefixCalendar)

	err = bundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		seedTenant := func(tnt, slug, usr, email, name, ws, cal, prj, code string) error {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, 'ce', 'active', ?, ?)`,
				tnt, tnt, slug, name+" Org", initNow, initNow); err != nil {
				return err
			}
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_users (id, tenant_id, email, display_name, avatar_color, status, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, '#4F46E5', 'active', ?, ?)`,
				usr, tnt, email, name, initNow, initNow); err != nil {
				return err
			}
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms)
				VALUES (?, ?, 'main', 'Main WS', 1, ?, ?, ?)`,
				ws, tnt, usr, initNow, initNow); err != nil {
				return err
			}
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, 'owner', ?, ?)`,
				ws, usr, tnt, initNow, initNow); err != nil {
				return err
			}
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_calendars (id, tenant_id, code, name, workweek_mask, created_at_ms, updated_at_ms)
				VALUES (?, ?, 'std', 'Standard', 62, ?, ?)`,
				cal, tnt, initNow, initNow); err != nil {
				return err
			}
			_, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, 100, 100, 120, ?, ?, ?)`,
				prj, tnt, ws, cal, code, "Project "+code, usr, initNow, initNow)
			return err
		}
		if err := seedTenant(f.tntA, "agile-a"+suffix, f.usrA, "a"+suffix+"@example.com", "Alice", f.wsA, calA, f.prjA, "AGL-A"); err != nil {
			return err
		}
		if err := seedTenant(f.tntB, "agile-b"+suffix, f.usrB, "b"+suffix+"@example.com", "Bob", f.wsB, calB, f.prjB, "AGL-B"); err != nil {
			return err
		}

		insertTask := func(tnt, prj, tid, title, itemType, status, sortKey string, isSummary int, assignee string) error {
			var asg any = nil
			if assignee != "" {
				asg = assignee
			}
			_, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_tasks (
					id, tenant_id, project_id, wbs_depth, sort_key, kanban_sort_key,
					is_summary, title, status, priority, assignee_id,
					allocation_pct, duration_half_days, constraint_start_slot,
					start_slot, end_slot, ls_slot, lf_slot, progress_pct,
					created_by, created_at_ms, updated_at_ms, item_type
				) VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, 'high', ?, 100, 4, -1, 100, 104, 100, 104, 0, ?, ?, ?, ?)`,
				tid, tnt, prj, sortKey, sortKey, isSummary, title, status, asg, assignee, initNow, initNow, itemType)
			return err
		}
		if err := insertTask(f.tntA, f.prjA, f.summaryA, "汇总阶段", "task", "in_progress", "0001", 1, f.usrA); err != nil {
			return err
		}
		if err := insertTask(f.tntA, f.prjA, f.taskA1, "用户登录需求", "requirement", "todo", "0002", 0, f.usrA); err != nil {
			return err
		}
		if err := insertTask(f.tntA, f.prjA, f.taskA2, "后端接口开发", "task", "in_progress", "0003", 0, f.usrA); err != nil {
			return err
		}
		if err := insertTask(f.tntA, f.prjA, f.taskA3, "令牌过期白屏缺陷", "bug", "todo", "0004", 0, f.usrA); err != nil {
			return err
		}
		if err := insertTask(f.tntA, f.prjA, f.taskA4, "单元测试补齐", "subtask", "todo", "0005", 0, f.usrA); err != nil {
			return err
		}
		if err := insertTask(f.tntB, f.prjB, f.taskB1, "租户B任务", "task", "todo", "0001", 0, f.usrB); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	return f
}

func (f *testFixture) rcA() reqctx.RequestContext {
	return reqctx.RequestContext{
		TenantID:      f.tntA,
		ActorID:       f.usrA,
		PrincipalType: reqctx.PrincipalUserJWT,
		RequestID:     "req_agile_a",
	}
}

func (f *testFixture) rcB() reqctx.RequestContext {
	return reqctx.RequestContext{
		TenantID:      f.tntB,
		ActorID:       f.usrB,
		PrincipalType: reqctx.PrincipalUserJWT,
		RequestID:     "req_agile_b",
	}
}

func (f *testFixture) setDateCST(year int, month time.Month, day int) {
	f.mu.Lock()
	// 10:00 CST == 02:00 UTC
	f.nowMs = time.Date(year, month, day, 2, 0, 0, 0, time.UTC).UnixMilli()
	f.mu.Unlock()
}

func (f *testFixture) setTaskStatus(t *testing.T, tnt, prj, tid, status string) {
	t.Helper()
	prog := 0
	if status == "done" {
		prog = 100
	} else if status == "in_progress" {
		prog = 50
	}
	if _, err := f.bundle.ExecContext(context.Background(),
		`UPDATE phg_tasks SET status = ?, progress_pct = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		status, prog, tnt, prj, tid); err != nil {
		t.Fatalf("setTaskStatus %s -> %s: %v", tid, status, err)
	}
}

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func expectStatus(t *testing.T, err error, wantStatus int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with HTTP %d, got nil", wantStatus)
	}
	var appErr *errs.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("expected *errs.AppError, got %T: %v", err, err)
	}
	if appErr.HTTPStatus != wantStatus {
		t.Fatalf("expected HTTP %d, got %d (%s: %s)", wantStatus, appErr.HTTPStatus, appErr.Code, appErr.Message)
	}
}

func TestSprintLifecycleEventsRolloverAndAudit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	var mu sync.Mutex
	var captured []events.Event
	unsub := f.bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})
	defer unsub()

	// 1. Create two planning sprints + one disposable planning sprint.
	sp1, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
		Name:           "Sprint 1",
		Goal:           "打通核心登录链路",
		StartDate:      "2026-05-01",
		EndDate:        "2026-05-05",
		CapacityPoints: 20,
	})
	if err != nil {
		t.Fatalf("CreateSprint sp1: %v", err)
	}
	if sp1.Status != agile.StatusPlanning || sp1.CapacityPoints != 20 {
		t.Fatalf("unexpected sp1: %+v", sp1)
	}

	sp2, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
		Name:           "Sprint 2",
		Goal:           "收尾与性能优化",
		StartDate:      "2026-05-06",
		EndDate:        "2026-05-10",
		CapacityPoints: 25,
	})
	if err != nil {
		t.Fatalf("CreateSprint sp2: %v", err)
	}

	spTmp, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
		Name:      "Temporary Sprint",
		StartDate: "2026-05-11",
		EndDate:   "2026-05-15",
	})
	if err != nil {
		t.Fatalf("CreateSprint spTmp: %v", err)
	}
	// Update planning sprint works.
	sp1Upd, err := f.svc.UpdateSprint(ctx, f.rcA(), f.prjA, sp1.ID, agile.UpdateSprintCmd{
		Name:           strPtr("Sprint 1 - 登录核心"),
		CapacityPoints: intPtr(24),
	})
	if err != nil || sp1Upd.Name != "Sprint 1 - 登录核心" || sp1Upd.CapacityPoints != 24 {
		t.Fatalf("UpdateSprint failed: %+v err=%v", sp1Upd, err)
	}
	// Delete planning sprint works.
	if err := f.svc.DeleteSprint(ctx, f.rcA(), f.prjA, spTmp.ID); err != nil {
		t.Fatalf("DeleteSprint planning: %v", err)
	}

	// 2. Summary task must be rejected when adding to sprint.
	_, err = f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp1.ID, f.summaryA, agile.UpsertSprintItemCmd{
		StoryPoints: intPtr(5),
	})
	expectStatus(t, err, http.StatusBadRequest)

	// Add taskA1 (8 pts), taskA2 (5 pts), taskA3 bug (3 pts + bug fields) into sp1.
	if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp1.ID, f.taskA1, agile.UpsertSprintItemCmd{
		StoryPoints: intPtr(8),
	}); err != nil {
		t.Fatalf("add taskA1: %v", err)
	}
	if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp1.ID, f.taskA2, agile.UpsertSprintItemCmd{
		StoryPoints: intPtr(5),
	}); err != nil {
		t.Fatalf("add taskA2: %v", err)
	}
	if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp1.ID, f.taskA3, agile.UpsertSprintItemCmd{
		StoryPoints:     intPtr(3),
		BugSeverity:     strPtr("blocker"),
		BugFoundVersion: strPtr("v1.2.0-rc1"),
		BugReproSteps:   strPtr("1. 等待令牌过期\n2. 刷新工作台"),
	}); err != nil {
		t.Fatalf("add taskA3: %v", err)
	}

	// Verify moving taskA2 to sp2 then back to sp1 works cleanly without double-counting.
	if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp2.ID, f.taskA2, agile.UpsertSprintItemCmd{}); err != nil {
		t.Fatalf("move taskA2 to sp2: %v", err)
	}
	boardMid, err := f.svc.GetSprintBoard(ctx, f.rcA(), f.prjA, sp1.ID)
	if err != nil {
		t.Fatalf("GetSprintBoard mid: %v", err)
	}
	if len(boardMid.SprintItems[sp1.ID]) != 2 || len(boardMid.SprintItems[sp2.ID]) != 1 {
		t.Fatalf("expected 2 items in sp1 and 1 in sp2, got sp1=%d sp2=%d", len(boardMid.SprintItems[sp1.ID]), len(boardMid.SprintItems[sp2.ID]))
	}
	if boardMid.SprintItems[sp2.ID][0].StoryPoints != 5 {
		t.Fatalf("expected story points preserved on move, got %d", boardMid.SprintItems[sp2.ID][0].StoryPoints)
	}
	// Move taskA2 back to sp1.
	if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp1.ID, f.taskA2, agile.UpsertSprintItemCmd{}); err != nil {
		t.Fatalf("move taskA2 back to sp1: %v", err)
	}

	// 3. Start sp1 -> succeeds, captures day-0 snapshot, blocks starting sp2 (409), blocks deleting sp1 (409).
	started, err := f.svc.StartSprint(ctx, f.rcA(), f.prjA, sp1.ID)
	if err != nil {
		t.Fatalf("StartSprint sp1: %v", err)
	}
	if started.Status != agile.StatusActive || started.TotalPoints != 16 || started.TotalTasks != 3 {
		t.Fatalf("unexpected started stats: %+v", started)
	}

	_, err = f.svc.StartSprint(ctx, f.rcA(), f.prjA, sp2.ID)
	expectStatus(t, err, http.StatusConflict)

	err = f.svc.DeleteSprint(ctx, f.rcA(), f.prjA, sp1.ID)
	expectStatus(t, err, http.StatusConflict)

	// Mark taskA1 as done; taskA2 (in_progress) and taskA3 (todo) remain unfinished.
	f.setTaskStatus(t, f.tntA, f.prjA, f.taskA1, "done")
	f.setDateCST(2026, 5, 3)

	// 4. Close sp1 with rollover to next_sprint = sp2.
	closeRes, err := f.svc.CloseSprint(ctx, f.rcA(), f.prjA, sp1.ID, agile.CloseSprintCmd{
		UnfinishedAction: agile.UnfinishedActionNextSprint,
		NextSprintID:     sp2.ID,
	})
	if err != nil {
		t.Fatalf("CloseSprint sp1: %v", err)
	}
	if closeRes.Sprint.Status != agile.StatusClosed || closeRes.MovedCount != 2 {
		t.Fatalf("unexpected close result: %+v", closeRes)
	}
	if closeRes.Sprint.TotalPoints != 16 || closeRes.Sprint.CompletedPoints != 8 || closeRes.Sprint.RemainingPoints != 8 {
		t.Fatalf("final closed stats must reflect pre-rollover snapshot: %+v", closeRes.Sprint)
	}

	// Closed sprint cannot be updated or deleted.
	_, err = f.svc.UpdateSprint(ctx, f.rcA(), f.prjA, sp1.ID, agile.UpdateSprintCmd{Name: strPtr("Mutated")})
	expectStatus(t, err, http.StatusConflict)
	err = f.svc.DeleteSprint(ctx, f.rcA(), f.prjA, sp1.ID)
	expectStatus(t, err, http.StatusConflict)

	// Verify sp2 received taskA2 and taskA3 with bug fields intact, and Backlog only holds taskA4 (taskA1 was delivered in sp1!).
	boardAfter, err := f.svc.GetSprintBoard(ctx, f.rcA(), f.prjA, sp2.ID)
	if err != nil {
		t.Fatalf("GetSprintBoard after close: %v", err)
	}
	if len(boardAfter.SprintItems[sp2.ID]) != 2 {
		t.Fatalf("expected 2 rolled-over items in sp2, got %d", len(boardAfter.SprintItems[sp2.ID]))
	}
	var foundBug *agile.SprintItemDTO
	for i := range boardAfter.SprintItems[sp2.ID] {
		if boardAfter.SprintItems[sp2.ID][i].TaskID == f.taskA3 {
			foundBug = &boardAfter.SprintItems[sp2.ID][i]
		}
	}
	if foundBug == nil || foundBug.BugSeverity != "blocker" || foundBug.BugFoundVersion != "v1.2.0-rc1" {
		t.Fatalf("rolled-over bug metadata lost: %+v", foundBug)
	}
	if len(boardAfter.Backlog) != 1 || boardAfter.Backlog[0].TaskID != f.taskA4 {
		t.Fatalf("expected only taskA4 in backlog (taskA1 done in closed sprint, A2/A3 in sp2), got %+v", boardAfter.Backlog)
	}

	// Verify sprint.started and sprint.closed events fired post-commit.
	_ = f.bus.Drain(ctx)
	mu.Lock()
	var sawStarted, sawClosed bool
	for _, ev := range captured {
		if ev.Type == events.SprintStarted && ev.TargetID == sp1.ID && ev.WorkspaceID == f.wsA {
			sawStarted = true
		}
		if ev.Type == events.SprintClosed && ev.TargetID == sp1.ID {
			p, ok := ev.Payload.(events.SprintPayload)
			if ok && p.CompletedPoints == 8 && p.MovedTaskCount == 2 && p.NextSprintID == sp2.ID {
				sawClosed = true
			}
		}
	}
	mu.Unlock()
	if !sawStarted || !sawClosed {
		t.Fatalf("missing domain events: sawStarted=%v sawClosed=%v captured=%+v", sawStarted, sawClosed, captured)
	}

	// Verify audit chain integrity.
	verifyRep, err := f.gov.Audit.VerifyTenantChain(ctx, f.tntA)
	if err != nil || !verifyRep.Verified || verifyRep.CheckedCount < 6 {
		t.Fatalf("audit chain verification failed: %+v err=%v", verifyRep, err)
	}
}

func TestCloseSprintToBacklogAndTaskAgileMeta(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// Edit agile-meta on a bug BEFORE assigning it to any sprint (backlog metadata).
	meta, err := f.svc.UpdateTaskAgileMeta(ctx, f.rcA(), f.prjA, f.taskA3, agile.UpdateTaskAgileMetaCmd{
		StoryPoints:     intPtr(5),
		BugSeverity:     strPtr("critical"),
		BugFoundVersion: strPtr("v1.0.3"),
		BugReproSteps:   strPtr("点击保存触发 500"),
	})
	if err != nil {
		t.Fatalf("UpdateTaskAgileMeta backlog bug: %v", err)
	}
	if meta.SprintID != "" || meta.StoryPoints != 5 || meta.BugSeverity != "critical" || meta.BugFoundVersion != "v1.0.3" {
		t.Fatalf("unexpected backlog meta: %+v", meta)
	}

	// Create sprint and assign taskA3 via UpdateTaskAgileMeta.
	sp, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
		Name:      "Sprint Backlog Rollover",
		StartDate: "2026-05-01",
		EndDate:   "2026-05-07",
	})
	if err != nil {
		t.Fatalf("CreateSprint: %v", err)
	}
	meta2, err := f.svc.UpdateTaskAgileMeta(ctx, f.rcA(), f.prjA, f.taskA3, agile.UpdateTaskAgileMetaCmd{
		SprintID: strPtr(sp.ID),
	})
	if err != nil || meta2.SprintID != sp.ID || meta2.StoryPoints != 5 || meta2.BugSeverity != "critical" {
		t.Fatalf("assign sprint via agile-meta lost fields: %+v err=%v", meta2, err)
	}

	// Start then close with unfinishedAction = "backlog".
	if _, err := f.svc.StartSprint(ctx, f.rcA(), f.prjA, sp.ID); err != nil {
		t.Fatalf("StartSprint: %v", err)
	}
	res, err := f.svc.CloseSprint(ctx, f.rcA(), f.prjA, sp.ID, agile.CloseSprintCmd{
		UnfinishedAction: agile.UnfinishedActionBacklog,
	})
	if err != nil || res.MovedCount != 1 {
		t.Fatalf("CloseSprint to backlog failed: %+v err=%v", res, err)
	}

	// TaskA3 should be back in backlog with storyPoints & bugSeverity intact.
	board, err := f.svc.GetSprintBoard(ctx, f.rcA(), f.prjA, "")
	if err != nil {
		t.Fatalf("GetSprintBoard: %v", err)
	}
	var found bool
	for _, b := range board.Backlog {
		if b.TaskID == f.taskA3 {
			found = true
			if b.StoryPoints != 5 || b.BugSeverity != "critical" {
				t.Fatalf("backlog metadata lost after close rollover: %+v", b)
			}
		}
	}
	if !found {
		t.Fatalf("expected taskA3 back in backlog, got %+v", board.Backlog)
	}

	// Validation bounds check.
	_, err = f.svc.UpdateTaskAgileMeta(ctx, f.rcA(), f.prjA, f.taskA3, agile.UpdateTaskAgileMetaCmd{
		StoryPoints: intPtr(201),
	})
	expectStatus(t, err, http.StatusBadRequest)
	_, err = f.svc.UpdateTaskAgileMeta(ctx, f.rcA(), f.prjA, f.taskA3, agile.UpdateTaskAgileMetaCmd{
		BugSeverity: strPtr("super_urgent"),
	})
	expectStatus(t, err, http.StatusBadRequest)
}

func TestBurndownSnapshotsAndVelocityLast6(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// Create 7 closed sprints sequentially to verify Velocity returns ONLY last 6 closed + active sprint.
	for i := 1; i <= 7; i++ {
		dayStart := fmt.Sprintf("2026-03-%02d", i*2-1)
		dayEnd := fmt.Sprintf("2026-03-%02d", i*2)
		f.setDateCST(2026, 3, i*2-1)
		sp, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
			Name:           fmt.Sprintf("Hist Sprint %d", i),
			StartDate:      dayStart,
			EndDate:        dayEnd,
			CapacityPoints: 15,
		})
		if err != nil {
			t.Fatalf("create hist sprint %d: %v", i, err)
		}
		// Reset taskA1 to todo, add to sprint with points = i*2, start, complete, close.
		f.setTaskStatus(t, f.tntA, f.prjA, f.taskA1, "todo")
		if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp.ID, f.taskA1, agile.UpsertSprintItemCmd{
			StoryPoints: intPtr(i * 2),
		}); err != nil {
			t.Fatalf("add hist item %d: %v", i, err)
		}
		if _, err := f.svc.StartSprint(ctx, f.rcA(), f.prjA, sp.ID); err != nil {
			t.Fatalf("start hist sprint %d: %v", i, err)
		}
		f.setTaskStatus(t, f.tntA, f.prjA, f.taskA1, "done")
		f.setDateCST(2026, 3, i*2)
		if _, err := f.svc.CloseSprint(ctx, f.rcA(), f.prjA, sp.ID, agile.CloseSprintCmd{
			UnfinishedAction: agile.UnfinishedActionBacklog,
		}); err != nil {
			t.Fatalf("close hist sprint %d: %v", i, err)
		}
	}

	// Now create an active sprint spanning 5 days (2026-05-01 .. 2026-05-05) and test CaptureDailySnapshots + GetBurndown.
	f.setDateCST(2026, 5, 1)
	f.setTaskStatus(t, f.tntA, f.prjA, f.taskA1, "todo")
	f.setTaskStatus(t, f.tntA, f.prjA, f.taskA2, "in_progress")
	activeSp, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
		Name:           "Active Sprint 8",
		StartDate:      "2026-05-01",
		EndDate:        "2026-05-05",
		CapacityPoints: 20,
	})
	if err != nil {
		t.Fatalf("create active sprint: %v", err)
	}
	if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, activeSp.ID, f.taskA1, agile.UpsertSprintItemCmd{StoryPoints: intPtr(8)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, activeSp.ID, f.taskA2, agile.UpsertSprintItemCmd{StoryPoints: intPtr(4)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.StartSprint(ctx, f.rcA(), f.prjA, activeSp.ID); err != nil {
		t.Fatal(err)
	}

	// Day 2 (2026-05-02): capture daily snapshot with no completion yet (12 remaining).
	f.setDateCST(2026, 5, 2)
	captured, err := f.svc.CaptureDailySnapshots(ctx)
	if err != nil || captured != 1 {
		t.Fatalf("CaptureDailySnapshots day 2: captured=%d err=%v", captured, err)
	}

	// Day 3 (2026-05-03): mark taskA2 (4 pts) done -> live point on today must show 8 remaining pts, 1 remaining task!
	f.setDateCST(2026, 5, 3)
	f.setTaskStatus(t, f.tntA, f.prjA, f.taskA2, "done")

	bd, err := f.svc.GetBurndown(ctx, f.rcA(), f.prjA, activeSp.ID)
	if err != nil {
		t.Fatalf("GetBurndown: %v", err)
	}
	if len(bd.Series) != 5 {
		t.Fatalf("expected 5 days in burndown series, got %d", len(bd.Series))
	}
	if bd.InitialPoints != 12 || bd.CurrentPoints != 8 || bd.InitialTasks != 2 || bd.CurrentTasks != 1 {
		t.Fatalf("unexpected burndown summary: %+v", bd)
	}
	// Ideal curve: 12, 9, 6, 3, 0
	if bd.Series[0].IdealPoints != 12 || bd.Series[2].IdealPoints != 6 || bd.Series[4].IdealPoints != 0 {
		t.Fatalf("unexpected ideal curve: %+v", bd.Series)
	}
	// Day 3 is today (live): actualPoints=8, actualTasks=1, isLive=true; Day 4 & 5 are future (nil).
	if bd.Series[2].ActualPoints == nil || *bd.Series[2].ActualPoints != 8 || !bd.Series[2].IsLive || !bd.Series[2].IsToday {
		t.Fatalf("expected live today point=8 on index 2, got %+v", bd.Series[2])
	}
	if bd.Series[3].ActualPoints != nil || bd.Series[4].ActualPoints != nil {
		t.Fatalf("expected nil actuals for future days, got day4=%+v day5=%+v", bd.Series[3], bd.Series[4])
	}

	// Velocity: last 6 closed (Hist Sprint 2..7 -> completed points 4,6,8,10,12,14 => avg 9.0) + Active Sprint 8.
	vel, err := f.svc.GetVelocity(ctx, f.rcA(), f.prjA)
	if err != nil {
		t.Fatalf("GetVelocity: %v", err)
	}
	if vel.ClosedSprintCount != 6 || len(vel.Sprints) != 7 {
		t.Fatalf("expected 6 closed + 1 active sprint in velocity, got closed=%d total=%d", vel.ClosedSprintCount, len(vel.Sprints))
	}
	if vel.Sprints[0].Name != "Hist Sprint 2" || vel.Sprints[5].Name != "Hist Sprint 7" || vel.Sprints[6].Name != "Active Sprint 8" {
		t.Fatalf("unexpected velocity sprint order: %+v", vel.Sprints)
	}
	if vel.AveragePoints != 9.0 || vel.AverageTasks != 1.0 {
		t.Fatalf("expected avgPoints=9.0 avgTasks=1.0, got pts=%.1f tasks=%.1f", vel.AveragePoints, vel.AverageTasks)
	}
	if vel.Sprints[6].CommittedPoints != 12 || vel.Sprints[6].CompletedPoints != 4 {
		t.Fatalf("unexpected active sprint velocity bar: %+v", vel.Sprints[6])
	}
}

func TestTenantIsolation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	spA, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
		Name:      "Tenant A Secret Sprint",
		StartDate: "2026-05-01",
		EndDate:   "2026-05-10",
	})
	if err != nil {
		t.Fatalf("CreateSprint A: %v", err)
	}

	// Tenant B must receive 404 on every read/write operation against Tenant A's project & sprint.
	_, err = f.svc.ListSprints(ctx, f.rcB(), f.prjA)
	expectStatus(t, err, http.StatusNotFound)

	_, err = f.svc.GetSprintBoard(ctx, f.rcB(), f.prjA, spA.ID)
	expectStatus(t, err, http.StatusNotFound)

	_, err = f.svc.UpdateSprint(ctx, f.rcB(), f.prjA, spA.ID, agile.UpdateSprintCmd{Name: strPtr("Hacked")})
	expectStatus(t, err, http.StatusNotFound)

	_, err = f.svc.StartSprint(ctx, f.rcB(), f.prjA, spA.ID)
	expectStatus(t, err, http.StatusNotFound)

	_, err = f.svc.AddSprintItem(ctx, f.rcB(), f.prjA, spA.ID, f.taskA1, agile.UpsertSprintItemCmd{StoryPoints: intPtr(3)})
	expectStatus(t, err, http.StatusNotFound)

	_, err = f.svc.GetBurndown(ctx, f.rcB(), f.prjA, spA.ID)
	expectStatus(t, err, http.StatusNotFound)

	_, err = f.svc.GetVelocity(ctx, f.rcB(), f.prjA)
	expectStatus(t, err, http.StatusNotFound)

	_, err = f.svc.GetTaskAgileMeta(ctx, f.rcB(), f.prjA, f.taskA1)
	expectStatus(t, err, http.StatusNotFound)
}

func TestAgileReadOnlyArchivedAndCompletedProjects(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	sp, err := f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
		Name:      "Sprint ReadOnly Guard",
		StartDate: "2026-05-01",
		EndDate:   "2026-05-10",
	})
	if err != nil {
		t.Fatalf("CreateSprint: %v", err)
	}
	if _, err := f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp.ID, f.taskA1, agile.UpsertSprintItemCmd{StoryPoints: intPtr(5)}); err != nil {
		t.Fatalf("AddSprintItem: %v", err)
	}

	for _, status := range []string{"completed", "archived"} {
		if _, err := f.bundle.ExecContext(ctx, `UPDATE phg_projects SET status = ? WHERE id = ?`, status, f.prjA); err != nil {
			t.Fatalf("set project status %s: %v", status, err)
		}

		// Reads must still succeed.
		if _, err := f.svc.ListSprints(ctx, f.rcA(), f.prjA); err != nil {
			t.Fatalf("ListSprints on %s project failed: %v", status, err)
		}
		if _, err := f.svc.GetSprintBoard(ctx, f.rcA(), f.prjA, sp.ID); err != nil {
			t.Fatalf("GetSprintBoard on %s project failed: %v", status, err)
		}
		if _, err := f.svc.GetTaskAgileMeta(ctx, f.rcA(), f.prjA, f.taskA1); err != nil {
			t.Fatalf("GetTaskAgileMeta on %s project failed: %v", status, err)
		}

		// All write operations must fail with 409 Conflict.
		_, err = f.svc.CreateSprint(ctx, f.rcA(), f.prjA, agile.CreateSprintCmd{
			Name: "Blocked", StartDate: "2026-05-11", EndDate: "2026-05-15",
		})
		expectStatus(t, err, http.StatusConflict)

		_, err = f.svc.UpdateSprint(ctx, f.rcA(), f.prjA, sp.ID, agile.UpdateSprintCmd{Name: strPtr("Blocked")})
		expectStatus(t, err, http.StatusConflict)

		_, err = f.svc.StartSprint(ctx, f.rcA(), f.prjA, sp.ID)
		expectStatus(t, err, http.StatusConflict)

		err = f.svc.DeleteSprint(ctx, f.rcA(), f.prjA, sp.ID)
		expectStatus(t, err, http.StatusConflict)

		_, err = f.svc.AddSprintItem(ctx, f.rcA(), f.prjA, sp.ID, f.taskA2, agile.UpsertSprintItemCmd{StoryPoints: intPtr(3)})
		expectStatus(t, err, http.StatusConflict)

		err = f.svc.RemoveSprintItem(ctx, f.rcA(), f.prjA, sp.ID, f.taskA1)
		expectStatus(t, err, http.StatusConflict)

		_, err = f.svc.UpdateTaskAgileMeta(ctx, f.rcA(), f.prjA, f.taskA1, agile.UpdateTaskAgileMetaCmd{StoryPoints: intPtr(8)})
		expectStatus(t, err, http.StatusConflict)
	}
}

// Clearing an item's story points inside a sprint must stick once the item leaves the sprint: the backlog copy
// used to keep the old estimate whenever the new metadata was empty, and loadLatestTaskMeta then revived it.
func TestClearedStoryPointsStayClearedAfterLeavingSprint(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	rc := f.rcA()
	newSprint := func(name string) string {
		sp, err := f.svc.CreateSprint(ctx, rc, f.prjA, agile.CreateSprintCmd{Name: name, StartDate: "2026-05-04", EndDate: "2026-05-08"})
		if err != nil {
			t.Fatalf("CreateSprint %s: %v", name, err)
		}
		return sp.ID
	}
	estimateThenClear := func(sprintID, taskID string) {
		for _, pts := range []int{5, 0} {
			if _, err := f.svc.AddSprintItem(ctx, rc, f.prjA, sprintID, taskID, agile.UpsertSprintItemCmd{StoryPoints: intPtr(pts)}); err != nil {
				t.Fatalf("AddSprintItem points=%d: %v", pts, err)
			}
		}
	}
	expectPoints := func(taskID string, want int, after string) {
		meta, err := f.svc.GetTaskAgileMeta(ctx, rc, f.prjA, taskID)
		if err != nil {
			t.Fatalf("GetTaskAgileMeta: %v", err)
		}
		if meta.SprintID != "" || meta.StoryPoints != want {
			t.Fatalf("after %s: want backlog item with %d points, got sprint=%q points=%d", after, want, meta.SprintID, meta.StoryPoints)
		}
	}

	sp1 := newSprint("移除场景")
	estimateThenClear(sp1, f.taskA1)
	if err := f.svc.RemoveSprintItem(ctx, rc, f.prjA, sp1, f.taskA1); err != nil {
		t.Fatalf("RemoveSprintItem: %v", err)
	}
	expectPoints(f.taskA1, 0, "removing the item")

	sp2 := newSprint("删除场景")
	estimateThenClear(sp2, f.taskA2)
	if err := f.svc.DeleteSprint(ctx, rc, f.prjA, sp2); err != nil {
		t.Fatalf("DeleteSprint: %v", err)
	}
	expectPoints(f.taskA2, 0, "deleting the sprint")

	sp3 := newSprint("结束场景")
	estimateThenClear(sp3, f.taskA4)
	if _, err := f.svc.StartSprint(ctx, rc, f.prjA, sp3); err != nil {
		t.Fatalf("StartSprint: %v", err)
	}
	if _, err := f.svc.CloseSprint(ctx, rc, f.prjA, sp3, agile.CloseSprintCmd{UnfinishedAction: agile.UnfinishedActionBacklog}); err != nil {
		t.Fatalf("CloseSprint: %v", err)
	}
	expectPoints(f.taskA4, 0, "closing the sprint into the backlog")
}
