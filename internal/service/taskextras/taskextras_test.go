package taskextras_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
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
	"github.com/tokeny-ai/phasegrid/internal/service/taskextras"
)

type revBroadcastRecord struct {
	tenantID  string
	projectID string
	kind      string
	newRev    int64
}

type mockBroadcaster struct {
	mu   sync.Mutex
	recs []revBroadcastRecord
}

func (m *mockBroadcaster) BroadcastExternalMutation(tenantID, projectID, kind string, newRev int64) {
	m.mu.Lock()
	m.recs = append(m.recs, revBroadcastRecord{tenantID, projectID, kind, newRev})
	m.mu.Unlock()
}

func (m *mockBroadcaster) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.recs)
}

type eventSink struct {
	mu  sync.Mutex
	evs []events.Event
}

func (s *eventSink) handle(_ context.Context, ev events.Event) {
	s.mu.Lock()
	s.evs = append(s.evs, ev)
	s.mu.Unlock()
}

func (s *eventSink) take(t *testing.T, bus *events.Bus) []events.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := bus.Drain(ctx); err != nil {
		t.Fatalf("drain events: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.evs
	s.evs = nil
	return out
}

type testEnv struct {
	ctx       context.Context
	bundle    *db.DBBundle
	bus       *events.Bus
	sink      *eventSink
	bcast     *mockBroadcaster
	prjSvc    *project.DomainService
	svc       *taskextras.Service
	nowMs     int64
	tenantID  string
	wsID      string
	otherTnt  string
	otherWsID string
	ownerID   string
	memberID  string
	viewerID  string
	ownerRC   reqctx.RequestContext
	memberRC  reqctx.RequestContext
	viewerRC  reqctx.RequestContext
	otherRC   reqctx.RequestContext
}

func setupEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	bundle, err := db.Open(ctx, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(t.TempDir(), "taskextras.db"),
		AutoMigrate: true,
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = bundle.Close() })

	bus := events.NewBus()
	sink := &eventSink{}
	bus.Subscribe(sink.handle)
	bcast := &mockBroadcaster{}

	env := &testEnv{
		ctx:    ctx,
		bundle: bundle,
		bus:    bus,
		sink:   sink,
		bcast:  bcast,
		nowMs:  time.Date(2026, 3, 2, 2, 0, 0, 0, time.UTC).UnixMilli(), // 2026-03-02 10:00 CST (Monday AM)
	}
	nowFn := func() int64 { return env.nowMs }

	env.prjSvc = project.NewService(project.ServiceDeps{
		DB:      bundle,
		Events:  bus,
		NowFunc: nowFn,
	})
	env.svc = taskextras.NewService(taskextras.Config{
		DB:          bundle,
		ProjectSvc:  env.prjSvc,
		Events:      bus,
		Broadcaster: bcast,
		NowFunc:     nowFn,
	})
	bus.Subscribe(env.svc.HandleDomainEvent)

	env.tenantID = id.MustNew(id.PrefixTenant)
	env.wsID = id.MustNew(id.PrefixWorkspace)
	env.ownerID = id.MustNew(id.PrefixUser)
	env.memberID = id.MustNew(id.PrefixUser)
	env.viewerID = id.MustNew(id.PrefixUser)

	env.otherTnt = id.MustNew(id.PrefixTenant)
	env.otherWsID = id.MustNew(id.PrefixWorkspace)
	otherUser := id.MustNew(id.PrefixUser)

	err = bundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		for _, tnt := range []struct{ id, slug, name string }{
			{env.tenantID, "acme-t1", "Acme"},
			{env.otherTnt, "other-t2", "Other"},
		} {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, 'ce', 'active', ?, ?)`,
				tnt.id, tnt.id, tnt.slug, tnt.name, env.nowMs, env.nowMs); err != nil {
				return err
			}
		}
		users := []struct{ id, tnt, email, name string }{
			{env.ownerID, env.tenantID, "owner@acme.cn", "Owner"},
			{env.memberID, env.tenantID, "member@acme.cn", "Member"},
			{env.viewerID, env.tenantID, "viewer@acme.cn", "Viewer"},
			{otherUser, env.otherTnt, "other@other.cn", "OtherUser"},
		}
		for _, u := range users {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?)`,
				u.id, u.tnt, u.email, u.name, env.nowMs, env.nowMs); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, 'main', 'Main WS', 1, ?, ?, ?)`,
			env.wsID, env.tenantID, env.ownerID, env.nowMs, env.nowMs); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms)
			VALUES (?, ?, 'other-ws', 'Other WS', 1, ?, ?, ?)`,
			env.otherWsID, env.otherTnt, otherUser, env.nowMs, env.nowMs); err != nil {
			return err
		}
		for _, m := range []struct{ ws, uid, tnt, role string }{
			{env.wsID, env.ownerID, env.tenantID, "owner"},
			{env.wsID, env.memberID, env.tenantID, "member"},
			{env.wsID, env.viewerID, env.tenantID, "viewer"},
			{env.otherWsID, otherUser, env.otherTnt, "owner"},
		} {
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?)`,
				m.ws, m.uid, m.tnt, m.role, env.nowMs, env.nowMs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed db: %v", err)
	}
	if _, err := env.prjSvc.EnsureTenantCalendars(ctx, env.tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.prjSvc.EnsureTenantCalendars(ctx, env.otherTnt); err != nil {
		t.Fatal(err)
	}

	env.ownerRC = reqctx.RequestContext{TenantID: env.tenantID, ActorID: env.ownerID, BoundWorkspace: env.wsID, WorkspaceRole: "owner", PrincipalType: reqctx.PrincipalUserJWT}
	env.memberRC = reqctx.RequestContext{TenantID: env.tenantID, ActorID: env.memberID, BoundWorkspace: env.wsID, WorkspaceRole: "member", PrincipalType: reqctx.PrincipalUserJWT}
	env.viewerRC = reqctx.RequestContext{TenantID: env.tenantID, ActorID: env.viewerID, BoundWorkspace: env.wsID, WorkspaceRole: "viewer", PrincipalType: reqctx.PrincipalUserJWT}
	env.otherRC = reqctx.RequestContext{TenantID: env.otherTnt, ActorID: otherUser, BoundWorkspace: env.otherWsID, WorkspaceRole: "owner", PrincipalType: reqctx.PrincipalUserJWT}
	return env
}

func TestComputeNextRecurrenceSlot_CalendarAware(t *testing.T) {
	cnCal := cpm.MustCompileDefaultChinaCalendar()
	stdCal, err := cpm.CompileCalendar(cpm.Standard5DayIntlConfig())
	if err != nil {
		t.Fatal(err)
	}

	mustSlot := func(iso string) int {
		s, err := cpm.ISODateToSlot(iso, "AM")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	fmtDate := func(slot int) string {
		d, _ := cpm.SlotToISODate(slot)
		return d
	}

	// 1. daily: normal Fri 2026-03-06 -> snaps over weekend to Mon 2026-03-09.
	next, err := taskextras.ComputeNextRecurrenceSlot(stdCal, mustSlot("2026-03-06"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleDaily, IntervalVal: 1,
	})
	if err != nil || fmtDate(next) != "2026-03-09" {
		t.Fatalf("daily weekend snap: got %s err=%v", fmtDate(next), err)
	}

	// 2. daily on CN calendar: Fri 2026-02-13 -> Sat 2026-02-14 is Spring Festival make-up workday!
	next, err = taskextras.ComputeNextRecurrenceSlot(cnCal, mustSlot("2026-02-13"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleDaily, IntervalVal: 1,
	})
	if err != nil || fmtDate(next) != "2026-02-14" {
		t.Fatalf("daily CN make-up workday: got %s err=%v", fmtDate(next), err)
	}

	// 3. workdays: Fri 2026-04-03 on CN calendar -> Qingming off Apr 4-6 -> Tue 2026-04-07.
	next, err = taskextras.ComputeNextRecurrenceSlot(cnCal, mustSlot("2026-04-03"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleWorkdays, IntervalVal: 1,
	})
	if err != nil || fmtDate(next) != "2026-04-07" {
		t.Fatalf("workdays Qingming skip: got %s err=%v", fmtDate(next), err)
	}

	// 4. workdays interval=2 across National Day (2026-10-01..10-07 off):
	// From Wed 2026-09-30 -> workday #1 is Thu 2026-10-08, workday #2 is Fri 2026-10-09.
	next, err = taskextras.ComputeNextRecurrenceSlot(cnCal, mustSlot("2026-09-30"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleWorkdays, IntervalVal: 2,
	})
	if err != nil || fmtDate(next) != "2026-10-09" {
		t.Fatalf("workdays National Day skip: got %s err=%v", fmtDate(next), err)
	}

	// 5. weekly: Mon+Wed+Fri mask (2 + 8 + 32 = 42), interval=1.
	monWedFri := (1 << 1) | (1 << 3) | (1 << 5)
	next, err = taskextras.ComputeNextRecurrenceSlot(stdCal, mustSlot("2026-03-02"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleWeekly, IntervalVal: 1, WeekdaysMask: monWedFri,
	})
	if err != nil || fmtDate(next) != "2026-03-04" {
		t.Fatalf("weekly Mon->Wed: got %s err=%v", fmtDate(next), err)
	}
	next, err = taskextras.ComputeNextRecurrenceSlot(stdCal, mustSlot("2026-03-06"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleWeekly, IntervalVal: 2, WeekdaysMask: monWedFri,
	})
	if err != nil || fmtDate(next) != "2026-03-16" {
		t.Fatalf("weekly Fri + interval 2 -> Mon 2 weeks later: got %s err=%v", fmtDate(next), err)
	}
	// Weekly Monday landing on Qingming holiday 2026-04-06 snaps forward to Tue 2026-04-07.
	next, err = taskextras.ComputeNextRecurrenceSlot(cnCal, mustSlot("2026-03-30"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleWeekly, IntervalVal: 1, WeekdaysMask: 1 << 1,
	})
	if err != nil || fmtDate(next) != "2026-04-07" {
		t.Fatalf("weekly holiday snap: got %s err=%v", fmtDate(next), err)
	}

	// 6. monthly: Jan 31 -> Feb 28 (2026 non-leap, Sat -> snaps Mon 2026-03-02 on stdCal) & 2028-01-31 -> 2028-02-29 (Tue leap year!).
	next, err = taskextras.ComputeNextRecurrenceSlot(stdCal, mustSlot("2028-01-31"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleMonthly, IntervalVal: 1, MonthDay: 31,
	})
	if err != nil || fmtDate(next) != "2028-02-29" {
		t.Fatalf("monthly leap year clamp: got %s err=%v", fmtDate(next), err)
	}
	// Monthly 1st landing on Labor Day (2026-05-01..05-05 off) -> snaps to Wed 2026-05-06!
	next, err = taskextras.ComputeNextRecurrenceSlot(cnCal, mustSlot("2026-04-01"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleMonthly, IntervalVal: 1, MonthDay: 1,
	})
	if err != nil || fmtDate(next) != "2026-05-06" {
		t.Fatalf("monthly Labor Day snap: got %s err=%v", fmtDate(next), err)
	}

	// 7. every_n_days: Wed 2026-03-04 + 3 days = Sat 2026-03-07 -> snaps to Mon 2026-03-09.
	next, err = taskextras.ComputeNextRecurrenceSlot(stdCal, mustSlot("2026-03-04"), taskextras.RecurrenceSpec{
		RuleType: taskextras.RuleEveryNDays, IntervalVal: 3,
	})
	if err != nil || fmtDate(next) != "2026-03-09" {
		t.Fatalf("every_n_days snap: got %s err=%v", fmtDate(next), err)
	}

	// 8. IsCalendarRecurrenceDue with leadWorkdays across weekend:
	// Target Mon 2026-03-09 AM with 2 lead workdays => due starting Thu 2026-03-05 AM.
	target := mustSlot("2026-03-09")
	if taskextras.IsCalendarRecurrenceDue(stdCal, mustSlot("2026-03-04"), target, 2) {
		t.Fatal("Wed Mar 4 must not be due for Mon Mar 9 with 2 lead workdays")
	}
	if !taskextras.IsCalendarRecurrenceDue(stdCal, mustSlot("2026-03-05"), target, 2) {
		t.Fatal("Thu Mar 5 must be due for Mon Mar 9 with 2 lead workdays")
	}
}

func TestChecklistCRUDReorderEventsAndDriveProgress(t *testing.T) {
	env := setupEnv(t)
	prj, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "CHK-1", Name: "清单项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dTask, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID: prj.ID, Title: "发布前核查",
	})
	if err != nil {
		t.Fatal(err)
	}
	taskID := dTask.CreatedID
	_ = env.sink.take(t, env.bus)

	// Viewer cannot write; cross-tenant cannot read.
	if _, err := env.svc.CreateChecklistItem(env.ctx, env.viewerRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskID, Title: "无权写入",
	}); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected viewer 403, got %v", err)
	}
	if _, err := env.svc.ListChecklist(env.ctx, env.otherRC, prj.ID, taskID); !errs.IsCode(err, project.CodeProjectNotFound) {
		t.Fatalf("expected cross-tenant 404, got %v", err)
	}

	// Create 3 items (1st assigned to memberID -> emits checklist.item_assigned).
	dueSlot := prj.AnchorStartSlot + 4
	r1, err := env.svc.CreateChecklistItem(env.ctx, env.ownerRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskID, Title: "数据库备份", AssigneeID: &env.memberID, DueSlot: &dueSlot,
	})
	if err != nil || r1.Item == nil {
		t.Fatalf("create item 1: %v", err)
	}
	r2, err := env.svc.CreateChecklistItem(env.ctx, env.ownerRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskID, Title: "灰度回归测试",
	})
	if err != nil {
		t.Fatal(err)
	}
	r3, err := env.svc.CreateChecklistItem(env.ctx, env.ownerRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskID, Title: "更新发布文档",
	})
	if err != nil {
		t.Fatal(err)
	}

	evs := env.sink.take(t, env.bus)
	assignedCount := 0
	for _, ev := range evs {
		if ev.Type == events.ChecklistItemAssigned {
			assignedCount++
			p, ok := ev.Payload.(events.ChecklistItemAssignedPayload)
			if !ok || p.AssigneeID != env.memberID || p.TaskID != taskID || p.ItemID != r1.Item.ID {
				t.Fatalf("unexpected ChecklistItemAssigned payload: %+v", ev.Payload)
			}
		}
	}
	if assignedCount != 1 {
		t.Fatalf("expected 1 checklist.item_assigned event, got %d", assignedCount)
	}

	// Reorder: [r3, r1, r2].
	reordered, err := env.svc.ReorderChecklist(env.ctx, env.memberRC, prj.ID, taskID, []string{r3.Item.ID, r1.Item.ID, r2.Item.ID})
	if err != nil {
		t.Fatal(err)
	}
	gotOrder := []string{reordered.Items[0].ID, reordered.Items[1].ID, reordered.Items[2].ID}
	if !slices.Equal(gotOrder, []string{r3.Item.ID, r1.Item.ID, r2.Item.ID}) {
		t.Fatalf("unexpected reorder: %v", gotOrder)
	}

	// Enable driveProgress and verify task progressPct syncs on every done toggle.
	view, err := env.svc.SetChecklistDriveProgress(env.ctx, env.memberRC, prj.ID, taskID, true)
	if err != nil || !view.DriveProgress {
		t.Fatalf("enable driveProgress: %v %+v", err, view)
	}

	doneTrue := true
	bcastBefore := env.bcast.count()
	res1, err := env.svc.UpdateChecklistItem(env.ctx, env.memberRC, taskextras.UpdateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskID, ItemID: r1.Item.ID, Done: &doneTrue,
	})
	if err != nil || res1.ProgressPct != 33 || res1.NewRev == 0 {
		t.Fatalf("1/3 done must sync 33%%: %+v err=%v", res1, err)
	}
	if env.bcast.count() <= bcastBefore {
		t.Fatal("expected rev broadcast when driveProgress updates task")
	}
	taskNow, _ := env.prjSvc.GetTask(env.ctx, env.memberRC, prj.ID, taskID)
	if taskNow.ProgressPct != 33 {
		t.Fatalf("expected task progressPct=33, got %d", taskNow.ProgressPct)
	}

	// Complete items 2 & 3 -> 67%, then 100% (auto-done).
	ownerPtr := &env.ownerID
	res2, err := env.svc.UpdateChecklistItem(env.ctx, env.memberRC, taskextras.UpdateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskID, ItemID: r2.Item.ID, Done: &doneTrue, AssigneeID: &ownerPtr,
	})
	if err != nil || res2.ProgressPct != 67 {
		t.Fatalf("2/3 done must sync 67%%: %+v err=%v", res2, err)
	}
	// Verify reassignment event fired for r2.
	evs = env.sink.take(t, env.bus)
	foundReassign := false
	for _, ev := range evs {
		if ev.Type == events.ChecklistItemAssigned && ev.TargetID == r2.Item.ID {
			foundReassign = true
		}
	}
	if !foundReassign {
		t.Fatal("expected checklist.item_assigned on assignee update")
	}

	res3, err := env.svc.UpdateChecklistItem(env.ctx, env.memberRC, taskextras.UpdateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskID, ItemID: r3.Item.ID, Done: &doneTrue,
	})
	if err != nil || res3.ProgressPct != 100 {
		t.Fatalf("3/3 done must sync 100%%: %+v err=%v", res3, err)
	}
	taskNow, _ = env.prjSvc.GetTask(env.ctx, env.memberRC, prj.ID, taskID)
	if taskNow.ProgressPct != 100 || taskNow.Status != project.StatusDone {
		t.Fatalf("expected task progressPct=100 & status=done, got pct=%d status=%s", taskNow.ProgressPct, taskNow.Status)
	}

	// Summary task cannot enable driveProgress.
	child, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID: prj.ID, ParentTaskID: &taskID, Title: "子任务",
	})
	if err != nil || child.CreatedID == "" {
		t.Fatal(err)
	}
	if _, err := env.svc.SetChecklistDriveProgress(env.ctx, env.memberRC, prj.ID, taskID, true); !errs.IsCode(err, project.CodeSummaryImmutableField) {
		t.Fatalf("expected summary driveProgress rejection, got %v", err)
	}
}

func TestRecurrenceOnCompleteAndCalendarAhead(t *testing.T) {
	env := setupEnv(t)
	prj, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "REC-1", Name: "重复任务项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// --- Part A: on_complete ---
	dur := 4
	dA, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID:        prj.ID,
		Title:            "每周安全巡检",
		Description:      "检查生产告警与日志",
		Priority:         project.PriorityHigh,
		ItemType:         project.ItemTypeTask,
		AssigneeID:       &env.memberID,
		DurationHalfDays: &dur,
	})
	if err != nil {
		t.Fatal(err)
	}
	taskA := dA.CreatedID

	// Add 2 checklist items (mark 1 done) and driveProgress=true.
	c1, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskA, Title: "检查 WAF 日志",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskA, Title: "确认证书有效期",
	}); err != nil {
		t.Fatal(err)
	}
	doneTrue := true
	if _, err := env.svc.UpdateChecklistItem(env.ctx, env.memberRC, taskextras.UpdateChecklistItemCmd{
		ProjectID: prj.ID, TaskID: taskA, ItemID: c1.Item.ID, Done: &doneTrue,
	}); err != nil {
		t.Fatal(err)
	}

	// Attach weekly Monday recurrence (2026-03-02 Mon -> next 2026-03-09 Mon).
	rec, err := env.svc.UpsertRecurrence(env.ctx, env.memberRC, taskextras.UpsertRecurrenceCmd{
		ProjectID:    prj.ID,
		TaskID:       taskA,
		RuleType:     taskextras.RuleWeekly,
		IntervalVal:  1,
		WeekdaysMask: 1 << 1, // Monday
		TriggerMode:  taskextras.TriggerOnComplete,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantFirstSlot, _ := cpm.ISODateToSlot("2026-03-09", "AM")
	if rec.NextRunSlot != wantFirstSlot {
		d, _ := cpm.SlotToISODate(rec.NextRunSlot)
		t.Fatalf("expected nextRunSlot 2026-03-09, got %s", d)
	}
	_ = env.sink.take(t, env.bus)

	// Transition Task A -> in_progress -> done.
	if _, err := env.prjSvc.TransitionTaskStatus(env.ctx, env.memberRC, project.TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: taskA, TargetStatus: project.StatusInProgress,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.prjSvc.TransitionTaskStatus(env.ctx, env.memberRC, project.TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: taskA, TargetStatus: project.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}

	evs := env.sink.take(t, env.bus)
	var genPayload events.TaskRecurrenceGeneratedPayload
	genEvents := 0
	for _, ev := range evs {
		if ev.Type == events.TaskRecurrenceGenerated {
			genEvents++
			genPayload = ev.Payload.(events.TaskRecurrenceGeneratedPayload)
		}
	}
	if genEvents != 1 || genPayload.GeneratedTaskID == "" || genPayload.StartSlot != wantFirstSlot {
		t.Fatalf("expected 1 recurrence_generated at %d, got count=%d payload=%+v", wantFirstSlot, genEvents, genPayload)
	}

	// Inspect generated Task B and its reset checklist!
	taskB, err := env.prjSvc.GetTask(env.ctx, env.memberRC, prj.ID, genPayload.GeneratedTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if taskB.Title != "每周安全巡检" || taskB.Priority != project.PriorityHigh || taskB.DurationHalfDays != 4 ||
		taskB.Status != project.StatusTodo || taskB.ConstraintStartSlot != wantFirstSlot ||
		taskB.AssigneeID == nil || *taskB.AssigneeID != env.memberID {
		t.Fatalf("generated task B mismatch: %+v", taskB)
	}
	chkB, err := env.svc.ListChecklist(env.ctx, env.memberRC, prj.ID, taskB.ID)
	if err != nil || len(chkB.Items) != 2 || chkB.DoneCount != 0 {
		t.Fatalf("generated task B checklist must have 2 undone items, got %+v err=%v", chkB, err)
	}

	// Completing Task B continues the recurrence chain and generates Task C (2026-03-16)!
	if _, err := env.prjSvc.TransitionTaskStatus(env.ctx, env.memberRC, project.TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: taskB.ID, TargetStatus: project.StatusInProgress,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.prjSvc.TransitionTaskStatus(env.ctx, env.memberRC, project.TransitionTaskCmd{
		ProjectID: prj.ID, TaskID: taskB.ID, TargetStatus: project.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	evs2 := env.sink.take(t, env.bus)
	wantSecondSlot, _ := cpm.ISODateToSlot("2026-03-16", "AM")
	foundC := false
	for _, ev := range evs2 {
		if ev.Type == events.TaskRecurrenceGenerated {
			p := ev.Payload.(events.TaskRecurrenceGeneratedPayload)
			if p.StartSlot == wantSecondSlot && p.GeneratedTaskID != taskB.ID {
				foundC = true
			}
		}
	}
	if !foundC {
		t.Fatalf("expected chained task C at 2026-03-16, got events %+v", evs2)
	}

	// --- Part B: calendar_ahead ---
	dCal, err := env.prjSvc.CreateTask(env.ctx, env.ownerRC, project.CreateTaskCmd{
		ProjectID: prj.ID, Title: "月度账单核对",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Current fake clock is Mon 2026-03-02 AM; schedule nextRunSlot = Wed 2026-03-04 AM with leadWorkdays=2 => due right now!
	dueTargetSlot, _ := cpm.ISODateToSlot("2026-03-04", "AM")
	if _, err := env.svc.UpsertRecurrence(env.ctx, env.ownerRC, taskextras.UpsertRecurrenceCmd{
		ProjectID:    prj.ID,
		TaskID:       dCal.CreatedID,
		RuleType:     taskextras.RuleMonthly,
		IntervalVal:  1,
		MonthDay:     4,
		TriggerMode:  taskextras.TriggerCalendarAhead,
		LeadWorkdays: 2,
		NextRunSlot:  &dueTargetSlot,
	}); err != nil {
		t.Fatal(err)
	}
	_ = env.sink.take(t, env.bus)

	count, err := env.svc.ScanDueCalendarRecurrences(env.ctx)
	if err != nil || count != 1 {
		t.Fatalf("expected 1 calendar_ahead task generated, got count=%d err=%v", count, err)
	}
	// Running scan again immediately must generate 0 (next_run_slot advanced to April!).
	count2, err := env.svc.ScanDueCalendarRecurrences(env.ctx)
	if err != nil || count2 != 0 {
		t.Fatalf("expected 0 on immediate re-scan, got count=%d err=%v", count2, err)
	}
	recCal, err := env.svc.GetRecurrence(env.ctx, env.ownerRC, prj.ID, dCal.CreatedID)
	if err != nil || recCal == nil || recCal.LastGeneratedTaskID == "" {
		t.Fatalf("expected updated calendar recurrence, got %+v err=%v", recCal, err)
	}
	nextDate, _ := cpm.SlotToISODate(recCal.NextRunSlot)
	// April 4, 2026 is Qingming holiday (Apr 4-6 off) => snaps to Tue 2026-04-07!
	if nextDate != "2026-04-07" {
		t.Fatalf("expected April 4 Qingming snap to 2026-04-07, got %s", nextDate)
	}
}

func TestTaskTemplatesSaveApplyAndTenantIsolation(t *testing.T) {
	env := setupEnv(t)
	prj1, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "TPL-1", Name: "源项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	prj2, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "TPL-2", Name: "目标项目", AnchorStartDate: "2026-03-09", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Build a task subtree in prj1: root -> (sub1 -> FS -> sub2) + checklists.
	dRoot, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID: prj1.ID, Title: "版本发布流程", Priority: project.PriorityHigh,
	})
	if err != nil {
		t.Fatal(err)
	}
	dur2 := 2
	dur4 := 4
	dSub1, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID: prj1.ID, ParentTaskID: &dRoot.CreatedID, Title: "构建与冒烟测试", DurationHalfDays: &dur2, ItemType: project.ItemTypeSubtask,
	})
	if err != nil {
		t.Fatal(err)
	}
	dSub2, err := env.prjSvc.CreateTask(env.ctx, env.memberRC, project.CreateTaskCmd{
		ProjectID: prj1.ID, ParentTaskID: &dRoot.CreatedID, Title: "灰度放量与验收", DurationHalfDays: &dur4, ItemType: project.ItemTypeSubtask,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.prjSvc.LinkDependency(env.ctx, env.memberRC, project.LinkDependencyCmd{
		ProjectID: prj1.ID, PredTaskID: dSub1.CreatedID, SuccTaskID: dSub2.CreatedID, DepType: cpm.DepFS, LagHalfDays: 0,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj1.ID, TaskID: dSub1.CreatedID, Title: "核对构建产物 SHA256",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prj1.ID, TaskID: dSub2.CreatedID, Title: "核对监控指标无异常",
	}); err != nil {
		t.Fatal(err)
	}

	// Save subtree as workspace template.
	tpl, err := env.svc.SaveTaskAsTemplate(env.ctx, env.memberRC, taskextras.SaveTaskAsTemplateCmd{
		ProjectID: prj1.ID, TaskID: dRoot.CreatedID, Name: "标准版本上线模板", Category: "研发交付",
	})
	if err != nil {
		t.Fatalf("SaveTaskAsTemplate: %v", err)
	}
	if tpl.TaskCount != 3 || tpl.ChecklistCount != 2 || len(tpl.Payload.Dependencies) != 1 {
		t.Fatalf("unexpected saved template structure: %+v", tpl)
	}

	// Viewer can list, cannot update/delete; other tenant cannot list.
	list, err := env.svc.ListTemplates(env.ctx, env.viewerRC, env.wsID, "研发交付")
	if err != nil || len(list) != 1 {
		t.Fatalf("viewer list templates: len=%d err=%v", len(list), err)
	}
	if _, err := env.svc.ListTemplates(env.ctx, env.otherRC, env.wsID, ""); err == nil {
		t.Fatal("other tenant must not list workspace templates")
	}
	if err := env.svc.DeleteTemplate(env.ctx, env.viewerRC, env.wsID, tpl.ID); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("viewer delete must fail 403, got %v", err)
	}

	// Apply template into prj2 with prefix & assignee.
	startSlot, _ := cpm.ISODateToSlot("2026-03-10", "AM")
	applied, err := env.svc.ApplyTemplate(env.ctx, env.memberRC, taskextras.ApplyTaskTemplateCmd{
		ProjectID:   prj2.ID,
		TemplateID:  tpl.ID,
		AssigneeID:  &env.memberID,
		StartSlot:   &startSlot,
		TitlePrefix: "【v2.1】",
	})
	if err != nil {
		t.Fatalf("ApplyTemplate: %v", err)
	}
	if len(applied.CreatedTaskIDs) != 3 || applied.CreatedDepCount != 1 || applied.CreatedChecklistCount != 2 || applied.NewRev <= 1 {
		t.Fatalf("unexpected ApplyTemplate result: %+v", applied)
	}
	appliedRoot, err := env.prjSvc.GetTask(env.ctx, env.memberRC, prj2.ID, applied.RootTaskID)
	if err != nil || appliedRoot.Title != "【v2.1】 版本发布流程" || appliedRoot.IsSummary != 1 {
		t.Fatalf("unexpected applied root task: %+v err=%v", appliedRoot, err)
	}
	// Verify checklist items exist on the applied subtask.
	sub1Chk, err := env.svc.ListChecklist(env.ctx, env.memberRC, prj2.ID, applied.CreatedTaskIDs[1])
	if err != nil || len(sub1Chk.Items) != 1 || sub1Chk.Items[0].Title != "核对构建产物 SHA256" {
		t.Fatalf("unexpected applied checklist: %+v err=%v", sub1Chk, err)
	}

	// Cross-tenant cannot apply this template.
	otherPrj, err := env.prjSvc.CreateProject(env.ctx, env.otherRC, project.CreateProjectCmd{
		WorkspaceID: env.otherWsID, Code: "OTH-1", Name: "其他租户项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ApplyTemplate(env.ctx, env.otherRC, taskextras.ApplyTaskTemplateCmd{
		ProjectID: otherPrj.ID, TemplateID: tpl.ID,
	}); !errs.IsCode(err, taskextras.CodeNotFound) {
		t.Fatalf("expected cross-tenant apply 404, got %v", err)
	}

	// Update and delete template cleanly.
	newName := "标准版本上线模板 v2"
	upd, err := env.svc.UpdateTemplate(env.ctx, env.ownerRC, taskextras.UpdateTaskTemplateCmd{
		WorkspaceID: env.wsID, TemplateID: tpl.ID, Name: &newName,
	})
	if err != nil || upd.Name != newName {
		t.Fatalf("update template: %+v err=%v", upd, err)
	}
	if err := env.svc.DeleteTemplate(env.ctx, env.ownerRC, env.wsID, tpl.ID); err != nil {
		t.Fatalf("delete template: %v", err)
	}
}

func TestTaskExtrasSecurityHardeningP1(t *testing.T) {
	env := setupEnv(t)
	prjPub, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "SEC-PUB", Name: "公开项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	prjPriv, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "SEC-PRIV", Name: "私密项目", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.bundle.ExecContext(env.ctx, `UPDATE phg_projects SET visibility = 'private' WHERE id = ?`, prjPriv.ID); err != nil {
		t.Fatal(err)
	}

	dPub, err := env.prjSvc.CreateTask(env.ctx, env.ownerRC, project.CreateTaskCmd{ProjectID: prjPub.ID, Title: "公开任务"})
	if err != nil {
		t.Fatal(err)
	}
	dPriv, err := env.prjSvc.CreateTask(env.ctx, env.ownerRC, project.CreateTaskCmd{ProjectID: prjPriv.ID, Title: "私密任务"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Non-member cannot read or write private project checklists/recurrences -> uniform 404.
	if _, err := env.svc.ListChecklist(env.ctx, env.memberRC, prjPriv.ID, dPriv.CreatedID); !errs.IsCode(err, project.CodeProjectNotFound) {
		t.Fatalf("expected 404 for non-member reading private project checklist, got %v", err)
	}
	if _, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prjPriv.ID, TaskID: dPriv.CreatedID, Title: "偷看私密项目",
	}); !errs.IsCode(err, project.CodeProjectNotFound) {
		t.Fatalf("expected 404 for non-member writing private project checklist, got %v", err)
	}

	// 2. Elevate workspace viewer -> project editor on prjPriv: can now read AND write checklist!
	if _, err := env.bundle.ExecContext(env.ctx, `
		INSERT INTO phg_project_members (project_id, user_id, tenant_id, role, created_by, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'editor', ?, ?, ?)`,
		prjPriv.ID, env.viewerID, env.tenantID, env.ownerID, env.nowMs, env.nowMs); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.CreateChecklistItem(env.ctx, env.viewerRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prjPriv.ID, TaskID: dPriv.CreatedID, Title: "提权编辑可写清单",
	}); err != nil {
		t.Fatalf("elevated viewer->editor should write private checklist, got %v", err)
	}

	// 3. Demote workspace member -> project viewer on prjPub: can read, CANNOT write -> 403.
	if _, err := env.bundle.ExecContext(env.ctx, `
		INSERT INTO phg_project_members (project_id, user_id, tenant_id, role, created_by, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'viewer', ?, ?, ?)`,
		prjPub.ID, env.memberID, env.tenantID, env.ownerID, env.nowMs, env.nowMs); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ListChecklist(env.ctx, env.memberRC, prjPub.ID, dPub.CreatedID); err != nil {
		t.Fatalf("demoted member->viewer should still read checklist: %v", err)
	}
	if _, err := env.svc.CreateChecklistItem(env.ctx, env.memberRC, taskextras.CreateChecklistItemCmd{
		ProjectID: prjPub.ID, TaskID: dPub.CreatedID, Title: "降权不可写",
	}); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for demoted member->viewer writing checklist, got %v", err)
	}

	// 4. Project-scoped API key cannot mutate workspace templates, but can list & apply to allowed project.
	ownerTpl, err := env.svc.CreateTemplate(env.ctx, env.ownerRC, taskextras.CreateTaskTemplateCmd{
		WorkspaceID: env.wsID,
		Name:        "空间模板",
		Payload: taskextras.TaskTemplatePayload{
			RootTask: taskextras.TaskTemplateTaskSpec{Key: "root", Title: "模板根任务", DurationHalfDays: 2},
		},
	})
	if err != nil {
		t.Fatalf("owner CreateTemplate: %v", err)
	}
	scopedKeyRC := reqctx.RequestContext{
		TenantID:        env.tenantID,
		ActorID:         env.ownerID,
		BoundWorkspace:  env.wsID,
		PrincipalType:   reqctx.PrincipalAPIKey,
		KeyID:           "key_scoped",
		AllowedScopes:   []string{"project:read", "task:read", "task:write"},
		AllowedProjects: []string{prjPub.ID},
	}
	if _, err := env.svc.CreateTemplate(env.ctx, scopedKeyRC, taskextras.CreateTaskTemplateCmd{
		WorkspaceID: env.wsID,
		Name:        "越权模板",
		Payload: taskextras.TaskTemplatePayload{
			RootTask: taskextras.TaskTemplateTaskSpec{Key: "root", Title: "x", DurationHalfDays: 2},
		},
	}); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for project-scoped key CreateTemplate, got %v", err)
	}
	updName := "篡改名称"
	if _, err := env.svc.UpdateTemplate(env.ctx, scopedKeyRC, taskextras.UpdateTaskTemplateCmd{
		WorkspaceID: env.wsID, TemplateID: ownerTpl.ID, Name: &updName,
	}); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for project-scoped key UpdateTemplate, got %v", err)
	}
	if err := env.svc.DeleteTemplate(env.ctx, scopedKeyRC, env.wsID, ownerTpl.ID); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for project-scoped key DeleteTemplate, got %v", err)
	}
	if _, err := env.svc.SaveTaskAsTemplate(env.ctx, scopedKeyRC, taskextras.SaveTaskAsTemplateCmd{
		ProjectID: prjPub.ID, TaskID: dPub.CreatedID, Name: "越权保存模板",
	}); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for project-scoped key SaveTaskAsTemplate, got %v", err)
	}
	if list, err := env.svc.ListTemplates(env.ctx, scopedKeyRC, env.wsID, ""); err != nil || len(list) != 1 {
		t.Fatalf("project-scoped key should still ListTemplates: len=%d err=%v", len(list), err)
	}
	if _, err := env.svc.ApplyTemplate(env.ctx, scopedKeyRC, taskextras.ApplyTaskTemplateCmd{
		ProjectID: prjPub.ID, TemplateID: ownerTpl.ID,
	}); err != nil {
		t.Fatalf("project-scoped key should ApplyTemplate to allowed project: %v", err)
	}
	if _, err := env.svc.ApplyTemplate(env.ctx, scopedKeyRC, taskextras.ApplyTaskTemplateCmd{
		ProjectID: prjPriv.ID, TemplateID: ownerTpl.ID,
	}); !errs.IsCode(err, "PHG_AUTH_FORBIDDEN") {
		t.Fatalf("expected 403 for project-scoped key ApplyTemplate to unlisted project, got %v", err)
	}
}

func (env *testEnv) projectRev(t *testing.T, projectID string) int64 {
	t.Helper()
	var rev int64
	if err := env.bundle.QueryRowContext(env.ctx, `SELECT rev FROM phg_projects WHERE id = ?`, projectID).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	return rev
}

func TestApplyTemplateRecomputesOnceAndPublishesOneEvent(t *testing.T) {
	env := setupEnv(t)
	prj, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
		WorkspaceID: env.wsID, Code: "TPL-B", Name: "批量套用", AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dueOff := 1
	subtasks := make([]taskextras.TaskTemplateTaskSpec, 0, 6)
	var deps []taskextras.TaskTemplateDepSpec
	for i := range 6 {
		key := "s" + string(rune('a'+i))
		spec := taskextras.TaskTemplateTaskSpec{Key: key, ParentKey: "root", Title: "步骤 " + key, DurationHalfDays: 2, ItemType: project.ItemTypeSubtask}
		if i == 0 {
			spec.Checklist = []taskextras.TaskTemplateChecklistItem{{Title: "开工检查", DueOffDays: &dueOff}}
		} else {
			deps = append(deps, taskextras.TaskTemplateDepSpec{PredKey: subtasks[i-1].Key, SuccKey: key, DepType: string(cpm.DepFS)})
		}
		subtasks = append(subtasks, spec)
	}
	tpl, err := env.svc.CreateTemplate(env.ctx, env.memberRC, taskextras.CreateTaskTemplateCmd{
		WorkspaceID: env.wsID, Name: "六步流程",
		Payload: taskextras.TaskTemplatePayload{
			RootTask:     taskextras.TaskTemplateTaskSpec{Key: "root", Title: "流程", DurationHalfDays: 2},
			Subtasks:     subtasks,
			Dependencies: deps,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = env.sink.take(t, env.bus)
	revBefore := env.projectRev(t, prj.ID)

	startSlot, _ := cpm.ISODateToSlot("2026-03-10", "AM")
	applied, err := env.svc.ApplyTemplate(env.ctx, env.memberRC, taskextras.ApplyTaskTemplateCmd{
		ProjectID: prj.ID, TemplateID: tpl.ID, StartSlot: &startSlot,
	})
	if err != nil {
		t.Fatalf("ApplyTemplate: %v", err)
	}
	if len(applied.CreatedTaskIDs) != 7 || applied.CreatedDepCount != 5 || applied.CreatedChecklistCount != 1 {
		t.Fatalf("unexpected result: %+v", applied)
	}
	// One mutation: a single rev bump instead of one per task and dependency.
	if applied.NewRev != revBefore+1 || env.projectRev(t, prj.ID) != revBefore+1 {
		t.Fatalf("expected exactly one rev bump from %d, got result rev %d", revBefore, applied.NewRev)
	}

	var imported []events.Event
	for _, ev := range env.sink.take(t, env.bus) {
		switch ev.Type {
		case events.ProjectImported:
			imported = append(imported, ev)
		case events.TaskCreated, events.DependencyLinked:
			t.Fatalf("template apply must not publish per-item %s events", ev.Type)
		}
	}
	if len(imported) != 1 {
		t.Fatalf("expected one project.imported event, got %d", len(imported))
	}
	if p := imported[0].Payload.(events.ImportPayload); p.Format != "task_template" || len(p.CreatedTaskIDs) != 7 || p.CreatedDepCount != 5 || p.NewRev != applied.NewRev {
		t.Fatalf("unexpected import payload: %+v", p)
	}

	// The schedule is still computed: the FS chain starts at the requested slot and the checklist
	// due date is offset from the scheduled start of its task.
	first, err := env.prjSvc.GetTask(env.ctx, env.memberRC, prj.ID, applied.CreatedTaskIDs[1])
	if err != nil || first.StartSlot != startSlot {
		t.Fatalf("first step must start at %d, got %+v err=%v", startSlot, first, err)
	}
	last, err := env.prjSvc.GetTask(env.ctx, env.memberRC, prj.ID, applied.CreatedTaskIDs[6])
	if err != nil || last.StartSlot <= first.StartSlot {
		t.Fatalf("dependency chain not scheduled: first=%d last=%+v err=%v", first.StartSlot, last, err)
	}
	chk, err := env.svc.ListChecklist(env.ctx, env.memberRC, prj.ID, first.ID)
	if err != nil || len(chk.Items) != 1 || chk.Items[0].DueSlot == nil || *chk.Items[0].DueSlot != startSlot+2 {
		t.Fatalf("checklist due slot must be start+1 day, got %+v err=%v", chk, err)
	}
}

func TestCalendarRecurrenceScanSkipsStaleRulesAndBacksOffFailures(t *testing.T) {
	env := setupEnv(t)
	newProject := func(code string) string {
		t.Helper()
		prj, err := env.prjSvc.CreateProject(env.ctx, env.ownerRC, project.CreateProjectCmd{
			WorkspaceID: env.wsID, Code: code, Name: code, AnchorStartDate: "2026-03-02", AnchorStartHalf: "AM", StartImmediately: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return prj.ID
	}
	todaySlot, _ := cpm.ISODateToSlot("2026-03-02", "AM")
	addRule := func(projectID, title string, nextSlot int) (taskID string) {
		t.Helper()
		d, err := env.prjSvc.CreateTask(env.ctx, env.ownerRC, project.CreateTaskCmd{ProjectID: projectID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.svc.UpsertRecurrence(env.ctx, env.ownerRC, taskextras.UpsertRecurrenceCmd{
			ProjectID: projectID, TaskID: d.CreatedID, RuleType: taskextras.RuleDaily, IntervalVal: 1,
			TriggerMode: taskextras.TriggerCalendarAhead, NextRunSlot: &nextSlot,
		}); err != nil {
			t.Fatalf("upsert recurrence: %v", err)
		}
		return d.CreatedID
	}

	// More stale rules than one scan page, all ordered ahead of the due rule, in a project that is then archived.
	archived := newProject("REC-ARCH")
	for i := range 205 {
		addRule(archived, fmt.Sprintf("归档项目任务 %d", i), todaySlot)
	}
	if _, err := env.bundle.ExecContext(env.ctx, `UPDATE phg_projects SET status = 'archived' WHERE id = ?`, archived); err != nil {
		t.Fatal(err)
	}

	active := newProject("REC-LIVE")
	tomorrow := todaySlot + 2
	addRule(active, "每日站会", tomorrow)
	// Two rules whose generation fails: the trimmed title is empty, which task creation rejects.
	retried := addRule(active, "待修复任务", tomorrow)
	broken := addRule(active, "损坏任务", tomorrow)
	if _, err := env.bundle.ExecContext(env.ctx, `UPDATE phg_tasks SET title = '   ' WHERE id IN (?, ?)`, retried, broken); err != nil {
		t.Fatal(err)
	}
	env.nowMs += (24 * time.Hour).Milliseconds() // 2026-03-03 10:00 CST: tomorrow's occurrences are due

	scan := func() int {
		t.Helper()
		n, err := env.svc.ScanDueCalendarRecurrences(env.ctx)
		if err != nil {
			t.Fatalf("scan: %v", err)
		}
		return n
	}
	if n := scan(); n != 1 {
		t.Fatalf("the due rule must be generated despite %d stale rules ahead of it, got %d", 205, n)
	}

	// A failed rule backs off: fixing it does not retry it until the backoff elapses.
	if _, err := env.bundle.ExecContext(env.ctx, `UPDATE phg_tasks SET title = '已修复任务' WHERE id = ?`, retried); err != nil {
		t.Fatal(err)
	}
	if n := scan(); n != 0 {
		t.Fatalf("failed rules must back off, got %d generated", n)
	}
	env.nowMs += (16 * time.Minute).Milliseconds()
	if n := scan(); n != 1 {
		t.Fatalf("fixed rule must be retried after its backoff, got %d", n)
	}

	enabled := func(taskID string) bool {
		t.Helper()
		rec, err := env.svc.GetRecurrence(env.ctx, env.ownerRC, active, taskID)
		if err != nil || rec == nil {
			t.Fatalf("get recurrence: %+v err=%v", rec, err)
		}
		return rec.Enabled
	}
	// The broken rule has failed twice; six more failures disable it.
	for failures := 3; failures <= 8; failures++ {
		env.nowMs += (25 * time.Hour).Milliseconds()
		scan()
		if want := failures < 8; enabled(broken) != want {
			t.Fatalf("after %d failures enabled=%v, want %v", failures, !want, want)
		}
	}
}
