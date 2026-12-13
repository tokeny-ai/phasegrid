package portfolio_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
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
	"github.com/tokeny-ai/phasegrid/internal/service/portfolio"
)

type spyBroadcaster struct {
	mu    sync.Mutex
	calls []string
}

func (s *spyBroadcaster) BroadcastExternalMutation(tenantID, projectID, kind string, newRev int64) {
	s.mu.Lock()
	s.calls = append(s.calls, projectID+":"+kind)
	s.mu.Unlock()
}

type testFixture struct {
	db      *db.DBBundle
	bus     *events.Bus
	prjSvc  *project.DomainService
	ptfSvc  *portfolio.Service
	collab  *spyBroadcaster
	tenantA string
	wsA     string
	ownerA  string
	memberA string
	viewerA string
	tenantB string
	wsB     string
	ownerB  string
	nowMs   int64
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	ctx := context.Background()
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(t.TempDir(), "portfolio_test.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	// Fixed deterministic instant: 2026-05-12 10:00 Asia/Shanghai (Tuesday)
	fixedNow := time.Date(2026, 5, 12, 2, 0, 0, 0, time.UTC).UnixMilli()
	nowFn := func() int64 { return fixedNow }

	bus := events.NewBus()
	idGen := id.NewGenerator()
	prjSvc := project.NewService(project.ServiceDeps{
		DB:      bundle,
		IDGen:   idGen,
		Events:  bus,
		NowFunc: nowFn,
	})
	spy := &spyBroadcaster{}
	ptfSvc := portfolio.NewService(portfolio.Config{
		DB:      bundle,
		Project: prjSvc,
		Collab:  spy,
		Events:  bus,
		NowFunc: nowFn,
	})
	bus.Subscribe(ptfSvc.HandleEvent)
	prjSvc.SetCrossDepCycleChecker(ptfSvc)

	f := &testFixture{
		db:      bundle,
		bus:     bus,
		prjSvc:  prjSvc,
		ptfSvc:  ptfSvc,
		collab:  spy,
		tenantA: idGen.MustNew(id.PrefixTenant),
		wsA:     idGen.MustNew(id.PrefixWorkspace),
		ownerA:  idGen.MustNew(id.PrefixUser),
		memberA: idGen.MustNew(id.PrefixUser),
		viewerA: idGen.MustNew(id.PrefixUser),
		tenantB: idGen.MustNew(id.PrefixTenant),
		wsB:     idGen.MustNew(id.PrefixWorkspace),
		ownerB:  idGen.MustNew(id.PrefixUser),
		nowMs:   fixedNow,
	}

	seedTenant := func(tntID, slug, wsID, ownerID, email string) {
		if _, err := bundle.ExecContext(ctx, `
			INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, 'enterprise', 'active', ?, ?)`,
			tntID, tntID, slug, "Tenant-"+slug, fixedNow, fixedNow); err != nil {
			t.Fatalf("seed tenant: %v", err)
		}
		if _, err := bundle.ExecContext(ctx, `
			INSERT INTO phg_users (id, tenant_id, email, display_name, avatar_color, status, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, '#4F46E5', 'active', ?, ?)`,
			ownerID, tntID, email, "负责人-"+slug, fixedNow, fixedNow); err != nil {
			t.Fatalf("seed owner: %v", err)
		}
		if _, err := bundle.ExecContext(ctx, `
			INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, status, settings_json, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, 'main', '主工作空间', 1, 'active', '{"folders":[{"id":"fld_core","name":"核心产品线","position":0}]}', ?, ?, ?)`,
			wsID, tntID, ownerID, fixedNow, fixedNow); err != nil {
			t.Fatalf("seed ws: %v", err)
		}
		if _, err := bundle.ExecContext(ctx, `
			INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, 'owner', ?, ?)`,
			wsID, ownerID, tntID, fixedNow, fixedNow); err != nil {
			t.Fatalf("seed ws owner: %v", err)
		}
		if _, err := prjSvc.EnsureTenantCalendars(ctx, tntID); err != nil {
			t.Fatalf("ensure calendars: %v", err)
		}
	}

	seedTenant(f.tenantA, "alpha", f.wsA, f.ownerA, "owner@alpha.test")
	seedTenant(f.tenantB, "beta", f.wsB, f.ownerB, "owner@beta.test")

	// Add memberA and viewerA to wsA.
	for _, u := range []struct {
		id, email, name, role string
	}{
		{f.memberA, "dev@alpha.test", "张工程师", "member"},
		{f.viewerA, "view@alpha.test", "李访客", "viewer"},
	} {
		if _, err := bundle.ExecContext(ctx, `
			INSERT INTO phg_users (id, tenant_id, email, display_name, avatar_color, status, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, '#059669', 'active', ?, ?)`,
			u.id, f.tenantA, u.email, u.name, fixedNow, fixedNow); err != nil {
			t.Fatalf("seed user %s: %v", u.role, err)
		}
		if _, err := bundle.ExecContext(ctx, `
			INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?)`,
			f.wsA, u.id, f.tenantA, u.role, fixedNow, fixedNow); err != nil {
			t.Fatalf("seed ws member %s: %v", u.role, err)
		}
	}

	return f
}

func (f *testFixture) rcOwnerA() reqctx.RequestContext {
	return reqctx.RequestContext{TenantID: f.tenantA, ActorID: f.ownerA, PrincipalType: reqctx.PrincipalUserJWT}
}

func (f *testFixture) rcViewerA() reqctx.RequestContext {
	return reqctx.RequestContext{TenantID: f.tenantA, ActorID: f.viewerA, PrincipalType: reqctx.PrincipalUserJWT}
}

func (f *testFixture) rcOwnerB() reqctx.RequestContext {
	return reqctx.RequestContext{TenantID: f.tenantB, ActorID: f.ownerB, PrincipalType: reqctx.PrincipalUserJWT}
}

func intPtr(v int) *int { return &v }

func TestPortfolioCRUDTenantIsolationAndOverview(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rc := f.rcOwnerA()

	p1, err := f.prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:            f.wsA,
		Code:                   "PRJ-A",
		Name:                   "核心网关升级",
		AnchorStartDate:        "2026-05-06",
		FolderID:               "fld_core",
		StartImmediately:       true,
		CaptureInitialBaseline: true,
	})
	if err != nil {
		t.Fatalf("create p1: %v", err)
	}
	p2, err := f.prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             "PRJ-B",
		Name:             "数据中台重构",
		AnchorStartDate:  "2026-05-11",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create p2: %v", err)
	}

	// Add a milestone & task to p1.
	tSlot, _ := cpm.ISODateToSlot("2026-05-20", "PM")
	if _, err := f.prjSvc.CreateMilestone(ctx, rc, project.CreateMilestoneCmd{
		ProjectID:  p1.ID,
		Name:       "网关灰度发布",
		TargetSlot: tSlot,
	}); err != nil {
		t.Fatalf("create milestone: %v", err)
	}
	if _, err := f.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
		ProjectID:        p1.ID,
		Title:            "核心协议实现",
		AssigneeID:       &f.memberA,
		DurationHalfDays: intPtr(6),
		AllocationPct:    100,
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	// Viewer cannot create portfolio.
	if _, err := f.ptfSvc.CreatePortfolio(ctx, f.rcViewerA(), f.wsA, portfolio.CreatePortfolioCmd{Name: "无权创建"}); err == nil {
		t.Fatal("expected viewer to be forbidden from creating portfolio")
	}

	// Owner creates portfolio with p1.
	pf, err := f.ptfSvc.CreatePortfolio(ctx, rc, f.wsA, portfolio.CreatePortfolioCmd{
		Name:                "Q2 核心战役",
		Description:         "重点交付项目集",
		HourlyCostRateCents: 20000, // 200 CNY/h
		ProjectIDs:          []string{p1.ID},
	})
	if err != nil {
		t.Fatalf("create portfolio: %v", err)
	}
	if pf.ProjectCount != 1 || pf.HourlyCostRateCents != 20000 {
		t.Fatalf("unexpected portfolio: %+v", pf)
	}

	// Add p2 to portfolio, then remove p2.
	pf, err = f.ptfSvc.AddPortfolioProject(ctx, rc, f.wsA, pf.ID, p2.ID)
	if err != nil || pf.ProjectCount != 2 {
		t.Fatalf("add project failed: %v %+v", err, pf)
	}
	pf, err = f.ptfSvc.RemovePortfolioProject(ctx, rc, f.wsA, pf.ID, p2.ID)
	if err != nil || pf.ProjectCount != 1 {
		t.Fatalf("remove project failed: %v %+v", err, pf)
	}

	// Tenant B must not access Tenant A's workspace/portfolio.
	if _, err := f.ptfSvc.ListPortfolios(ctx, f.rcOwnerB(), f.wsA); err == nil {
		t.Fatal("expected cross-tenant access to be rejected")
	}

	// Overview scoped by portfolioId shows only p1, with folder name, milestones, plannedHours, and 0 open RAID (resilient!).
	ov, err := f.ptfSvc.GetPortfolioOverview(ctx, rc, f.wsA, portfolio.OverviewQuery{PortfolioID: pf.ID})
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if ov.Summary.TotalProjects != 1 || len(ov.Projects) != 1 {
		t.Fatalf("expected 1 project in portfolio overview, got %+v", ov.Summary)
	}
	card := ov.Projects[0]
	if card.FolderName != "核心产品线" || card.MilestonesTotal != 1 || card.PlannedHours != 24 {
		t.Fatalf("unexpected overview card: %+v", card)
	}

	// Cross-project Gantt includes project bar + milestone + critical path task.
	gantt, err := f.ptfSvc.GetCrossProjectGantt(ctx, rc, f.wsA, pf.ID)
	if err != nil {
		t.Fatalf("gantt: %v", err)
	}
	if len(gantt.Projects) != 1 || len(gantt.Projects[0].Milestones) != 1 || len(gantt.Projects[0].CriticalTasks) == 0 {
		t.Fatalf("unexpected gantt response: %+v", gantt.Projects)
	}
}

func TestCrossProjectWorkloadCombinesAssigneeAndCollaborators(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rc := f.rcOwnerA()

	p1, err := f.prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             "WLD-1",
		Name:             "项目一",
		AnchorStartDate:  "2026-05-11", // Monday
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create p1: %v", err)
	}
	p2, err := f.prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             "WLD-2",
		Name:             "项目二",
		AnchorStartDate:  "2026-05-11", // Same Monday
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create p2: %v", err)
	}

	// memberA is primary assignee (80%) on p1 task during 2026-05-11..05-13.
	t1Delta, err := f.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
		ProjectID:        p1.ID,
		Title:            "网关压测",
		AssigneeID:       &f.memberA,
		AllocationPct:    80,
		DurationHalfDays: intPtr(6),
	})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}

	// ownerA is primary assignee on p2 task, AND memberA is added as collaborator (50%) -> total 130% overload!
	t2Delta, err := f.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
		ProjectID:        p2.ID,
		Title:            "联调支持",
		AssigneeID:       &f.ownerA,
		AllocationPct:    60,
		DurationHalfDays: intPtr(6),
	})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}
	if _, err := f.prjSvc.SetTaskCollaborator(ctx, rc, p2.ID, t2Delta.CreatedID, f.memberA, 50); err != nil {
		t.Fatalf("set collaborator: %v", err)
	}

	wl, err := f.ptfSvc.GetCrossProjectWorkload(ctx, rc, f.wsA, 4, "2026-05-11", "")
	if err != nil {
		t.Fatalf("workload: %v", err)
	}
	if wl.Summary.OverloadedMemberCount != 1 || wl.Summary.PeakLoadPct != 130 {
		t.Fatalf("expected 1 overloaded member at 130%%, got %+v", wl.Summary)
	}
	var memRow *portfolio.CrossMemberWorkloadRow
	for i := range wl.Members {
		if wl.Members[i].UserID == f.memberA {
			memRow = &wl.Members[i]
			break
		}
	}
	if memRow == nil || !memRow.Cells[0].IsOverloaded || memRow.Cells[0].PeakLoadPct != 130 {
		t.Fatalf("expected memberA week 0 overloaded at 130%%, got %+v", memRow)
	}
	if len(memRow.Cells[0].CollidingTasks) != 2 {
		t.Fatalf("expected 2 colliding tasks across projects, got %+v", memRow.Cells[0].CollidingTasks)
	}
	roles := map[string]bool{}
	ids := map[string]bool{}
	for _, ct := range memRow.Cells[0].CollidingTasks {
		roles[ct.Role] = true
		ids[ct.TaskID] = true
	}
	if !roles["assignee"] || !roles["collaborator"] || !ids[t1Delta.CreatedID] || !ids[t2Delta.CreatedID] {
		t.Fatalf("expected both assignee and collaborator colliding tasks, got %+v", memRow.Cells[0].CollidingTasks)
	}
}

func TestCrossProjectDependencyCycleDetectionAndEventAlignment(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rc := f.rcOwnerA()

	var evMu sync.Mutex
	var delayedEvents []events.Event
	unsub := f.bus.Subscribe(func(_ context.Context, ev events.Event) {
		if ev.Type == events.CrossDepDelayed {
			evMu.Lock()
			delayedEvents = append(delayedEvents, ev)
			evMu.Unlock()
		}
	})
	defer unsub()

	p1, err := f.prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             "UP-1",
		Name:             "上游基础服务",
		AnchorStartDate:  "2026-05-11",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create p1: %v", err)
	}
	p2, err := f.prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             "DN-1",
		Name:             "下游业务前端",
		AnchorStartDate:  "2026-05-11",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create p2: %v", err)
	}

	t1Mut, err := f.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
		ProjectID:        p1.ID,
		Title:            "开放鉴权 API",
		AssigneeID:       &f.ownerA,
		DurationHalfDays: intPtr(4), // 2 workdays
	})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	t2Mut, err := f.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
		ProjectID:        p2.ID,
		Title:            "接入鉴权登录页",
		AssigneeID:       &f.memberA,
		DurationHalfDays: intPtr(4),
	})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}

	// Same-project dependency must be rejected.
	if _, err := f.ptfSvc.CreateCrossDep(ctx, rc, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID:  p1.ID,
		PredTargetType: portfolio.PredTargetTask,
		PredTargetID:   t1Mut.CreatedID,
		SuccProjectID:  p1.ID,
		SuccTaskID:     t1Mut.CreatedID,
		DepType:        portfolio.CrossDepFS,
	}); err == nil {
		t.Fatal("expected same-project cross-dep to be rejected")
	}

	// Create valid cross-project FS dependency: P1.T1 -> P2.T2.
	cd, err := f.ptfSvc.CreateCrossDep(ctx, rc, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID:  p1.ID,
		PredTargetType: portfolio.PredTargetTask,
		PredTargetID:   t1Mut.CreatedID,
		SuccProjectID:  p2.ID,
		SuccTaskID:     t2Mut.CreatedID,
		DepType:        portfolio.CrossDepFS,
		LagHalfDays:    0,
	})
	if err != nil {
		t.Fatalf("create cross dep: %v", err)
	}
	if cd.PredProjectCode != "UP-1" || cd.SuccProjectCode != "DN-1" {
		t.Fatalf("unexpected cross dep dto: %+v", cd)
	}

	// Reverse cross-project dependency P2.T2 -> P1.T1 must be rejected as cycle!
	if _, err := f.ptfSvc.CreateCrossDep(ctx, rc, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID:  p2.ID,
		PredTargetType: portfolio.PredTargetTask,
		PredTargetID:   t2Mut.CreatedID,
		SuccProjectID:  p1.ID,
		SuccTaskID:     t1Mut.CreatedID,
		DepType:        portfolio.CrossDepFS,
	}); err == nil {
		t.Fatal("expected cross-project cycle to be rejected")
	}

	// Verify initial alignment moved T2 to start at or after T1's end.
	t1After, _ := f.prjSvc.GetTask(ctx, rc, p1.ID, t1Mut.CreatedID)
	t2After, _ := f.prjSvc.GetTask(ctx, rc, p2.ID, t2Mut.CreatedID)
	if t2After.StartSlot < t1After.EndSlot {
		t.Fatalf("expected T2 start (%d) >= T1 end (%d) after initial alignment", t2After.StartSlot, t1After.EndSlot)
	}

	// Clear captured events, then reschedule P1.T1 later by 4 working days -> subscriber must push P2.T2 & emit crossdep.delayed!
	_ = f.bus.Drain(ctx)
	evMu.Lock()
	delayedEvents = nil
	evMu.Unlock()

	laterSlot, _ := cpm.ISODateToSlot("2026-05-18", "AM")
	if _, err := f.prjSvc.RescheduleTask(ctx, rc, project.RescheduleTaskCmd{
		ProjectID:           p1.ID,
		TaskID:              t1Mut.CreatedID,
		ConstraintStartSlot: laterSlot,
	}); err != nil {
		t.Fatalf("reschedule t1: %v", err)
	}
	if err := f.bus.Drain(ctx); err != nil {
		t.Fatalf("drain bus: %v", err)
	}

	t1Delayed, _ := f.prjSvc.GetTask(ctx, rc, p1.ID, t1Mut.CreatedID)
	t2Delayed, _ := f.prjSvc.GetTask(ctx, rc, p2.ID, t2Mut.CreatedID)
	if t2Delayed.StartSlot < t1Delayed.EndSlot {
		t.Fatalf("expected event subscriber to push T2 start (%d) >= T1 end (%d)", t2Delayed.StartSlot, t1Delayed.EndSlot)
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(delayedEvents) == 0 {
		t.Fatal("expected crossdep.delayed event to be published when upstream slips")
	}
	pl, ok := delayedEvents[0].Payload.(events.CrossDepDelayedPayload)
	if !ok {
		t.Fatalf("unexpected payload type: %T", delayedEvents[0].Payload)
	}
	if pl.SuccessorProjectID != p2.ID || pl.SuccessorTaskID != t2Mut.CreatedID || pl.PredecessorProjectID != p1.ID || pl.PredecessorTitle != "开放鉴权 API" || pl.ShiftHalfDays <= 0 || pl.SuccessorAssigneeID != f.memberA {
		t.Fatalf("unexpected CrossDepDelayedPayload: %+v", pl)
	}
	f.collab.mu.Lock()
	broadcastCount := len(f.collab.calls)
	f.collab.mu.Unlock()
	if broadcastCount == 0 {
		t.Fatal("expected Collab.BroadcastExternalMutation to be called on cross-project alignment")
	}
}

func TestReportsEVMSPICPICFDSnapshotsAndExports(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rc := f.rcOwnerA()

	p, err := f.prjSvc.CreateProject(ctx, rc, project.CreateProjectCmd{
		WorkspaceID:            f.wsA,
		Code:                   "RPT-1",
		Name:                   "=报表测试项目",
		AnchorStartDate:        "2026-05-06", // Before today (2026-05-12)
		StartImmediately:       true,
		CaptureInitialBaseline: true,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	// Create 2 leaf tasks: 1 completed with actual dates, 1 in progress.
	actStart, _ := cpm.ISODateToSlot("2026-05-06", "AM")
	actEnd, _ := cpm.ISODateToSlot("2026-05-08", "AM")
	t1, err := f.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
		ProjectID:        p.ID,
		Title:            "架构设计",
		Status:           project.StatusDone,
		AssigneeID:       &f.memberA,
		DurationHalfDays: intPtr(4), // 16h
		ActualStartSlot:  &actStart,
		ActualEndSlot:    &actEnd,
	})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if _, err := f.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
		ProjectID:        p.ID,
		Title:            "+后端接口联调",
		Status:           project.StatusInProgress,
		AssigneeID:       &f.memberA,
		DurationHalfDays: intPtr(4), // 16h
		ProgressPct:      intPtr(50),
	}); err != nil {
		t.Fatalf("create t2: %v", err)
	}
	mSlot, _ := cpm.ISODateToSlot("2026-05-20", "AM")
	if _, err := f.prjSvc.CreateMilestone(ctx, rc, project.CreateMilestoneCmd{
		ProjectID:  p.ID,
		Name:       "Alpha 提测",
		TargetSlot: mSlot,
	}); err != nil {
		t.Fatalf("create milestone: %v", err)
	}

	// Seed a historical snapshot + capture daily snapshot for CFD verification.
	if err := f.ptfSvc.CaptureProjectSnapshot(ctx, f.tenantA, p.ID, "2026-05-10"); err != nil {
		t.Fatalf("capture historical snapshot: %v", err)
	}
	cnt, err := f.ptfSvc.CaptureDailyReportSnapshots(ctx)
	if err != nil || cnt < 1 {
		t.Fatalf("CaptureDailyReportSnapshots failed: cnt=%d err=%v", cnt, err)
	}

	// Insert timesheet entry (12 hours = 720 minutes) so AC = 12h.
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_timesheet_entries (
			id, tenant_id, workspace_id, project_id, task_id, user_id, category,
			work_date, minutes, note, status, created_at_ms, updated_at_ms
		) VALUES ('tse_01j9x8k7c0d2e4f6g8h0', ?, ?, ?, ?, ?, 'project', '2026-05-11', 720, '开发', 'approved', ?, ?)`,
		f.tenantA, f.wsA, p.ID, t1.CreatedID, f.memberA, f.nowMs, f.nowMs); err != nil {
		t.Fatalf("seed timesheet: %v", err)
	}

	// 1. Without any portfolio cost rate -> SPI is computed, CPI MUST be nil (omitted per D09 §7 #5)!
	repNoCost, err := f.ptfSvc.GetProjectReport(ctx, rc, p.ID, "")
	if err != nil {
		t.Fatalf("GetProjectReport (no cost): %v", err)
	}
	if repNoCost.EVM.CostEnabled || repNoCost.EVM.CPI != nil {
		t.Fatalf("expected CPI to be nil when cost rate is 0, got %+v", repNoCost.EVM)
	}
	if repNoCost.EVM.PlannedHours != 32 || repNoCost.EVM.EVHours != 24 || repNoCost.EVM.ACHours != 12 {
		t.Fatalf("unexpected EVM hours: %+v", repNoCost.EVM)
	}
	if repNoCost.EVM.SPI <= 0 {
		t.Fatalf("expected positive SPI, got %v", repNoCost.EVM.SPI)
	}
	if len(repNoCost.CFD) < 2 {
		t.Fatalf("expected historical + today CFD points, got %+v", repNoCost.CFD)
	}
	if len(repNoCost.Burndown) < 2 {
		t.Fatalf("expected burndown series, got %+v", repNoCost.Burndown)
	}
	if len(repNoCost.Members) != 1 || repNoCost.Members[0].CompletionRatePct != 50 {
		t.Fatalf("unexpected member report: %+v", repNoCost.Members)
	}

	// 2. Create portfolio with hourlyCostRateCents = 25000 (250 CNY/h) -> CPI = EV/AC = 24/12 = 2.0!
	pf, err := f.ptfSvc.CreatePortfolio(ctx, rc, f.wsA, portfolio.CreatePortfolioCmd{
		Name:                "成本核算组合",
		HourlyCostRateCents: 25000,
		ProjectIDs:          []string{p.ID},
	})
	if err != nil {
		t.Fatalf("create cost portfolio: %v", err)
	}
	repWithCost, err := f.ptfSvc.GetProjectReport(ctx, rc, p.ID, pf.ID)
	if err != nil {
		t.Fatalf("GetProjectReport (with cost): %v", err)
	}
	if !repWithCost.EVM.CostEnabled || repWithCost.EVM.CPI == nil || *repWithCost.EVM.CPI != 2.0 {
		t.Fatalf("expected CPI=2.0 with cost rate enabled, got %+v", repWithCost.EVM)
	}
	if repWithCost.EVM.ActualCostCny == nil || *repWithCost.EVM.ActualCostCny != 3000.0 {
		t.Fatalf("expected ActualCostCny=3000, got %+v", repWithCost.EVM.ActualCostCny)
	}

	// 3. Workspace aggregate report works cleanly.
	wsRep, err := f.ptfSvc.GetWorkspaceReport(ctx, rc, f.wsA, pf.ID)
	if err != nil {
		t.Fatalf("GetWorkspaceReport: %v", err)
	}
	if wsRep.ProjectCount != 1 || wsRep.EVM.CPI == nil || *wsRep.EVM.CPI != 2.0 {
		t.Fatalf("unexpected workspace report: %+v", wsRep)
	}

	// 4. Export XLSX: valid zip archive with 4 worksheets + formula injection neutralized.
	xlsxRes, err := f.ptfSvc.ExportProjectReport(ctx, rc, p.ID, "xlsx", pf.ID)
	if err != nil {
		t.Fatalf("export xlsx: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(xlsxRes.Data), int64(len(xlsxRes.Data)))
	if err != nil {
		t.Fatalf("invalid xlsx zip: %v", err)
	}
	sheetCount := 0
	var sheet1Body, sheet4Body string
	for _, zf := range zr.File {
		if strings.HasPrefix(zf.Name, "xl/worksheets/sheet") {
			sheetCount++
		}
		if zf.Name == "xl/worksheets/sheet1.xml" || zf.Name == "xl/worksheets/sheet4.xml" {
			rcF, _ := zf.Open()
			b, _ := io.ReadAll(rcF)
			_ = rcF.Close()
			if zf.Name == "xl/worksheets/sheet1.xml" {
				sheet1Body = string(b)
			} else {
				sheet4Body = string(b)
			}
		}
	}
	if sheetCount != 4 {
		t.Fatalf("expected 4 worksheets in report xlsx, got %d", sheetCount)
	}
	if !strings.Contains(sheet1Body, "&#39;=报表测试项目") || !strings.Contains(sheet4Body, "&#39;+后端接口联调") {
		t.Fatalf("expected OWASP formula injection prefix in exported sheets:\nsheet1=%s\nsheet4=%s", sheet1Body, sheet4Body)
	}

	// 5. Export PDF: valid zero-dependency vector %PDF-1.4 document.
	pdfRes, err := f.ptfSvc.ExportProjectReport(ctx, rc, p.ID, "pdf", pf.ID)
	if err != nil {
		t.Fatalf("export pdf: %v", err)
	}
	if !bytes.HasPrefix(pdfRes.Data, []byte("%PDF-1.4")) || !bytes.Contains(pdfRes.Data, []byte("%%EOF")) || !bytes.Contains(pdfRes.Data, []byte("/FlateDecode")) {
		t.Fatalf("exported PDF failed structural verification (len=%d)", len(pdfRes.Data))
	}
}

func TestPortfolioSecurityHardeningP0P2(t *testing.T) {
	f := newTestFixture(t)
	ctx := context.Background()
	rcOwner := f.rcOwnerA()
	rcMember := reqctx.RequestContext{TenantID: f.tenantA, ActorID: f.memberA, PrincipalType: reqctx.PrincipalUserJWT}
	rcViewer := f.rcViewerA()

	pPub, err := f.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             "PUB-1",
		Name:             "公开项目",
		AnchorStartDate:  "2026-05-11",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create pPub: %v", err)
	}
	pPub2, err := f.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             "PUB-2",
		Name:             "公开项目二",
		AnchorStartDate:  "2026-05-11",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create pPub2: %v", err)
	}
	pPriv, err := f.prjSvc.CreateProject(ctx, rcOwner, project.CreateProjectCmd{
		WorkspaceID:      f.wsA,
		Code:             "SEC-1",
		Name:             "机密项目",
		AnchorStartDate:  "2026-05-11",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create pPriv: %v", err)
	}
	if _, err := f.db.ExecContext(ctx, `UPDATE phg_projects SET visibility = 'private' WHERE tenant_id = ? AND id = ?`, f.tenantA, pPriv.ID); err != nil {
		t.Fatalf("mark pPriv private: %v", err)
	}

	tPub, _ := f.prjSvc.CreateTask(ctx, rcOwner, project.CreateTaskCmd{ProjectID: pPub.ID, Title: "公开前置任务", DurationHalfDays: intPtr(2)})
	tPub2, _ := f.prjSvc.CreateTask(ctx, rcOwner, project.CreateTaskCmd{ProjectID: pPub2.ID, Title: "公开后置任务", DurationHalfDays: intPtr(2)})
	tPriv, _ := f.prjSvc.CreateTask(ctx, rcOwner, project.CreateTaskCmd{ProjectID: pPriv.ID, Title: "机密任务", DurationHalfDays: intPtr(2)})

	// 1. P0-4 & overview TotalCrossDeps: cross-dep involving private project must be hidden from non-member memberA!
	if _, err := f.ptfSvc.CreateCrossDep(ctx, rcOwner, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID:  pPriv.ID,
		PredTargetType: portfolio.PredTargetTask,
		PredTargetID:   tPriv.CreatedID,
		SuccProjectID:  pPub.ID,
		SuccTaskID:     tPub.CreatedID,
		DepType:        portfolio.CrossDepFS,
	}); err != nil {
		t.Fatalf("owner create private cross-dep: %v", err)
	}
	if list, err := f.ptfSvc.ListWorkspaceCrossDeps(ctx, rcMember, f.wsA, ""); err != nil || len(list) != 0 {
		t.Fatalf("expected 0 visible cross-deps for non-member, got len=%d err=%v", len(list), err)
	}
	if list, err := f.ptfSvc.ListProjectCrossDeps(ctx, rcMember, pPub.ID); err != nil || len(list) != 0 {
		t.Fatalf("expected 0 visible project cross-deps for non-member, got len=%d err=%v", len(list), err)
	}
	ovMem, err := f.ptfSvc.GetPortfolioOverview(ctx, rcMember, f.wsA, portfolio.OverviewQuery{})
	if err != nil || ovMem.Summary.TotalCrossDeps != 0 {
		t.Fatalf("expected TotalCrossDeps=0 for non-member, got %+v err=%v", ovMem, err)
	}
	ovOwn, err := f.ptfSvc.GetPortfolioOverview(ctx, rcOwner, f.wsA, portfolio.OverviewQuery{})
	if err != nil || ovOwn.Summary.TotalCrossDeps != 1 {
		t.Fatalf("expected TotalCrossDeps=1 for owner, got %+v err=%v", ovOwn, err)
	}

	// 2. P2-6: Workspace viewer elevated to editor on pPub2 CAN create/delete cross-dep into pPub2;
	// DeleteCrossDep rejects completed/archived succPrj with 409!
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'editor', ?, ?)`, f.tenantA, pPub2.ID, f.viewerA, f.nowMs, f.nowMs); err != nil {
		t.Fatalf("elevate viewerA on pPub2: %v", err)
	}
	cd2, err := f.ptfSvc.CreateCrossDep(ctx, rcViewer, f.wsA, portfolio.CreateCrossDepCmd{
		PredProjectID:  pPub.ID,
		PredTargetType: portfolio.PredTargetTask,
		PredTargetID:   tPub.CreatedID,
		SuccProjectID:  pPub2.ID,
		SuccTaskID:     tPub2.CreatedID,
		DepType:        portfolio.CrossDepFS,
	})
	if err != nil {
		t.Fatalf("expected elevated viewer to create cross-dep into pPub2, got %v", err)
	}
	// Mark pPub2 completed -> DeleteCrossDep must return 409 Conflict!
	if _, err := f.db.ExecContext(ctx, `UPDATE phg_projects SET status = ? WHERE tenant_id = ? AND id = ?`, project.ProjectCompleted, f.tenantA, pPub2.ID); err != nil {
		t.Fatalf("mark pPub2 completed: %v", err)
	}
	if _, err := f.ptfSvc.DeleteCrossDep(ctx, rcViewer, f.wsA, cd2.ID, true); err == nil || errs.FromError(err).HTTPStatus != 409 {
		t.Fatalf("expected 409 deleting cross-dep on completed succPrj, got %v", err)
	}
	// Restore active -> elevated viewer can delete it cleanly.
	_, _ = f.db.ExecContext(ctx, `UPDATE phg_projects SET status = 'active' WHERE tenant_id = ? AND id = ?`, f.tenantA, pPub2.ID)
	if _, err := f.ptfSvc.DeleteCrossDep(ctx, rcViewer, f.wsA, cd2.ID, true); err != nil {
		t.Fatalf("expected elevated viewer to delete cross-dep on active succPrj, got %v", err)
	}

	// 3. P2-1: Portfolio project visibility, UpdatePortfolio preserving invisible private projects, & scoped key rejection!
	pf, err := f.ptfSvc.CreatePortfolio(ctx, rcOwner, f.wsA, portfolio.CreatePortfolioCmd{
		Name:       "混合项目集",
		ProjectIDs: []string{pPub.ID, pPriv.ID},
	})
	if err != nil {
		t.Fatalf("owner create mixed portfolio: %v", err)
	}
	// Non-member cannot add or remove invisible pPriv
	if _, err := f.ptfSvc.AddPortfolioProject(ctx, rcMember, f.wsA, pf.ID, pPriv.ID); err == nil || errs.FromError(err).HTTPStatus != 404 {
		t.Fatalf("expected 404 adding invisible private project, got %v", err)
	}
	if _, err := f.ptfSvc.RemovePortfolioProject(ctx, rcMember, f.wsA, pf.ID, pPriv.ID); err == nil || errs.FromError(err).HTTPStatus != 404 {
		t.Fatalf("expected 404 removing invisible private project, got %v", err)
	}
	// Non-member updates portfolio ProjectIDs to [pPub2.ID] -> pPriv MUST be preserved!
	replaceIDs := []string{pPub2.ID}
	if _, err := f.ptfSvc.UpdatePortfolio(ctx, rcMember, f.wsA, pf.ID, portfolio.UpdatePortfolioCmd{
		ProjectIDs: &replaceIDs,
	}); err != nil {
		t.Fatalf("member UpdatePortfolio: %v", err)
	}
	ownerView, err := f.ptfSvc.GetPortfolio(ctx, rcOwner, f.wsA, pf.ID)
	if err != nil {
		t.Fatalf("owner GetPortfolio: %v", err)
	}
	hasPriv := false
	hasPub2 := false
	for _, pid := range ownerView.ProjectIDs {
		if pid == pPriv.ID {
			hasPriv = true
		}
		if pid == pPub2.ID {
			hasPub2 = true
		}
	}
	if !hasPriv || !hasPub2 {
		t.Fatalf("expected UpdatePortfolio by non-member to preserve invisible private project %s and set %s, got %v", pPriv.ID, pPub2.ID, ownerView.ProjectIDs)
	}

	// Project-scoped API key cannot create/update/delete/add/remove portfolio
	scopedKey := reqctx.RequestContext{
		TenantID:        f.tenantA,
		ActorID:         f.ownerA,
		PrincipalType:   reqctx.PrincipalAPIKey,
		BoundWorkspace:  f.wsA,
		AllowedScopes:   []string{"project:read", "task:write"},
		AllowedProjects: []string{pPub.ID},
	}
	if _, err := f.ptfSvc.CreatePortfolio(ctx, scopedKey, f.wsA, portfolio.CreatePortfolioCmd{Name: "KeyDenied"}); err == nil || errs.FromError(err).HTTPStatus != 403 {
		t.Fatalf("expected 403 CreatePortfolio with scoped key, got %v", err)
	}
	if err := f.ptfSvc.DeletePortfolio(ctx, scopedKey, f.wsA, pf.ID); err == nil || errs.FromError(err).HTTPStatus != 403 {
		t.Fatalf("expected 403 DeletePortfolio with scoped key, got %v", err)
	}

	// 4. SQL #1: Idempotent CaptureProjectSnapshot twice on the same date succeeds cleanly!
	if err := f.ptfSvc.CaptureProjectSnapshot(ctx, f.tenantA, pPub.ID, "2026-05-12"); err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	if err := f.ptfSvc.CaptureProjectSnapshot(ctx, f.tenantA, pPub.ID, "2026-05-12"); err != nil {
		t.Fatalf("second idempotent snapshot: %v", err)
	}
}
