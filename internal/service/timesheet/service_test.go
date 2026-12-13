package timesheet_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/governance"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

type fixture struct {
	db      *db.DBBundle
	bus     *events.Bus
	gov     *governance.Service
	svc     *timesheet.Service
	tntA    string
	tntB    string
	wsA     string
	wsB     string
	ownerA  string
	memberA string
	prjOwnA string
	viewerA string
	userB   string
	prjA1   string
	prjA2   string
	taskA1  string // duration=4 half-days (2d), allocation=100% => 16h planned
	taskA2  string // override=25 tenths => 2.5h planned
	taskA3  string // in prjA2 owned by prjOwnA, duration=2 half-days, allocation=50% => 4h planned
	prjB    string
	taskB   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureWith(t, db.Config{
		Driver:      "sqlite",
		FilePath:    filepath.Join(t.TempDir(), "ts.db"),
		AutoMigrate: true,
	}, "")
}

// newFixtureWith seeds the fixture on any engine; suffix keeps globally unique slugs and emails apart when
// several runs share one MySQL database.
func newFixtureWith(t *testing.T, cfg db.Config, suffix string) *fixture {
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
		DB:        bundle,
		Mode:      "local",
		Version:   "test",
		BackupDir: filepath.Join(tmp, "bk"),
	})
	svc := timesheet.NewService(timesheet.Config{
		DB:     bundle,
		Events: bus,
		Audit:  gov.Audit,
	})

	f := &fixture{
		db:      bundle,
		bus:     bus,
		gov:     gov,
		svc:     svc,
		tntA:    id.MustNew(id.PrefixTenant),
		tntB:    id.MustNew(id.PrefixTenant),
		wsA:     id.MustNew(id.PrefixWorkspace),
		wsB:     id.MustNew(id.PrefixWorkspace),
		ownerA:  id.MustNew(id.PrefixUser),
		memberA: id.MustNew(id.PrefixUser),
		prjOwnA: id.MustNew(id.PrefixUser),
		viewerA: id.MustNew(id.PrefixUser),
		userB:   id.MustNew(id.PrefixUser),
		prjA1:   id.MustNew(id.PrefixProject),
		prjA2:   id.MustNew(id.PrefixProject),
		taskA1:  id.MustNew(id.PrefixTask),
		taskA2:  id.MustNew(id.PrefixTask),
		taskA3:  id.MustNew(id.PrefixTask),
		prjB:    id.MustNew(id.PrefixProject),
		taskB:   id.MustNew(id.PrefixTask),
	}

	now := time.Now().UTC().UnixMilli()
	calA := id.MustNew(id.PrefixCalendar)
	calB := id.MustNew(id.PrefixCalendar)

	err = bundle.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		exec := func(q string, args ...any) error {
			_, e := tx.ExecContext(txCtx, q, args...)
			return e
		}
		// Tenants
		if err := exec(`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'Tenant A', 'team', 'active', ?, ?)`, f.tntA, f.tntA, "tnt-a"+suffix, now, now); err != nil {
			return err
		}
		if err := exec(`INSERT INTO phg_tenants (id, tenant_id, slug, name, plan_tier, status, created_at_ms, updated_at_ms) VALUES (?, ?, ?, 'Tenant B', 'team', 'active', ?, ?)`, f.tntB, f.tntB, "tnt-b"+suffix, now, now); err != nil {
			return err
		}
		// Users
		for _, u := range []struct {
			id, tnt, email, name string
		}{
			{f.ownerA, f.tntA, "owner@a.test", "张主管"},
			{f.memberA, f.tntA, "dev@a.test", "李开发"},
			{f.prjOwnA, f.tntA, "pm@a.test", "王项目经理"},
			{f.viewerA, f.tntA, "view@a.test", "赵观察者"},
			{f.userB, f.tntB, "boss@b.test", "B租户用户"},
		} {
			if err := exec(`INSERT INTO phg_users (id, tenant_id, email, display_name, status, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'active', ?, ?)`, u.id, u.tnt, strings.Replace(u.email, "@", suffix+"@", 1), u.name, now, now); err != nil {
				return err
			}
		}
		// Workspaces
		if err := exec(`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, status, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'ws-a', '研发中心', 1, 'active', ?, ?, ?)`, f.wsA, f.tntA, f.ownerA, now, now); err != nil {
			return err
		}
		if err := exec(`INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, status, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'ws-b', 'B空间', 1, 'active', ?, ?, ?)`, f.wsB, f.tntB, f.userB, now, now); err != nil {
			return err
		}
		// Workspace members
		for _, m := range []struct {
			ws, usr, tnt, role string
		}{
			{f.wsA, f.ownerA, f.tntA, "owner"},
			{f.wsA, f.memberA, f.tntA, "member"},
			{f.wsA, f.prjOwnA, f.tntA, "member"},
			{f.wsA, f.viewerA, f.tntA, "viewer"},
			{f.wsB, f.userB, f.tntB, "owner"},
		} {
			if err := exec(`INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, ?, ?)`, m.ws, m.usr, m.tnt, m.role, now, now); err != nil {
				return err
			}
		}
		// Calendars
		if err := exec(`INSERT INTO phg_calendars (id, tenant_id, code, name, workweek_mask, created_at_ms, updated_at_ms) VALUES (?, ?, 'std', 'Standard', 62, ?, ?)`, calA, f.tntA, now, now); err != nil {
			return err
		}
		if err := exec(`INSERT INTO phg_calendars (id, tenant_id, code, name, workweek_mask, created_at_ms, updated_at_ms) VALUES (?, ?, 'std', 'Standard', 62, ?, ?)`, calB, f.tntB, now, now); err != nil {
			return err
		}
		// Projects
		if err := exec(`INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'ALPHA', '核心平台改造', 'active', 100, 100, 120, ?, ?, ?)`, f.prjA1, f.tntA, f.wsA, calA, f.ownerA, now, now); err != nil {
			return err
		}
		if err := exec(`INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'BETA', '客户交付项目', 'active', 100, 100, 120, ?, ?, ?)`, f.prjA2, f.tntA, f.wsA, calA, f.prjOwnA, now, now); err != nil {
			return err
		}
		if err := exec(`INSERT INTO phg_projects (id, tenant_id, workspace_id, calendar_id, code, name, status, anchor_start_slot, calc_start_slot, calc_end_slot, owner_id, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 'BPRJ', 'B租户项目', 'active', 100, 100, 120, ?, ?, ?)`, f.prjB, f.tntB, f.wsB, calB, f.userB, now, now); err != nil {
			return err
		}
		// Tasks
		if err := exec(`
			INSERT INTO phg_tasks (id, tenant_id, project_id, wbs_depth, sort_key, kanban_sort_key, is_summary, title, status, priority, assignee_id, allocation_pct, duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot, created_by, created_at_ms, updated_at_ms, planned_hours_override_tenths)
			VALUES (?, ?, ?, 1, 'a', 'a', 0, '后端接口研发', 'in_progress', 'high', ?, 100, 4, -1, 100, 104, 100, 104, ?, ?, ?, NULL)`,
			f.taskA1, f.tntA, f.prjA1, f.memberA, f.ownerA, now, now); err != nil {
			return err
		}
		if err := exec(`
			INSERT INTO phg_tasks (id, tenant_id, project_id, wbs_depth, sort_key, kanban_sort_key, is_summary, title, status, priority, assignee_id, allocation_pct, duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot, created_by, created_at_ms, updated_at_ms, planned_hours_override_tenths)
			VALUES (?, ?, ?, 1, 'b', 'b', 0, '性能调优覆盖工时', 'in_progress', 'medium', ?, 100, 10, -1, 100, 110, 100, 110, ?, ?, ?, 25)`,
			f.taskA2, f.tntA, f.prjA1, f.memberA, f.ownerA, now, now); err != nil {
			return err
		}
		if err := exec(`
			INSERT INTO phg_tasks (id, tenant_id, project_id, wbs_depth, sort_key, kanban_sort_key, is_summary, title, status, priority, assignee_id, allocation_pct, duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot, created_by, created_at_ms, updated_at_ms, planned_hours_override_tenths)
			VALUES (?, ?, ?, 1, 'a', 'a', 0, '客户联调', 'in_progress', 'high', ?, 50, 2, -1, 100, 102, 100, 102, ?, ?, ?, NULL)`,
			f.taskA3, f.tntA, f.prjA2, f.memberA, f.prjOwnA, now, now); err != nil {
			return err
		}
		if err := exec(`
			INSERT INTO phg_tasks (id, tenant_id, project_id, wbs_depth, sort_key, kanban_sort_key, is_summary, title, status, priority, assignee_id, allocation_pct, duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot, created_by, created_at_ms, updated_at_ms, planned_hours_override_tenths)
			VALUES (?, ?, ?, 1, 'a', 'a', 0, 'B任务', 'todo', 'medium', ?, 100, 2, -1, 100, 102, 100, 102, ?, ?, ?, NULL)`,
			f.taskB, f.tntB, f.prjB, f.userB, f.userB, now, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	return f
}

func rcFor(tenantID, userID string) reqctx.RequestContext {
	return reqctx.RequestContext{
		RequestID:     "req_test",
		TenantID:      tenantID,
		ActorID:       userID,
		PrincipalType: reqctx.PrincipalUserJWT,
	}
}

func TestPlannedHoursFormula(t *testing.T) {
	// Default: durationHalfDays * 4.0 * allocationPct / 100.0 (1 day = 2 half-days = 8h)
	if got := timesheet.ComputePlannedHours(2, 100, nil); got != 8.0 {
		t.Fatalf("expected 8.0h for 2 half-days @ 100%%, got %v", got)
	}
	if got := timesheet.ComputePlannedHours(5, 50, nil); got != 10.0 {
		t.Fatalf("expected 10.0h for 5 half-days @ 50%%, got %v", got)
	}
	if got := timesheet.ComputePlannedHours(1, 25, nil); got != 1.0 {
		t.Fatalf("expected 1.0h for 1 half-day @ 25%%, got %v", got)
	}
	// Override takes precedence (tenths of an hour)
	ov := 125 // 12.5h
	if got := timesheet.ComputePlannedHours(10, 100, &ov); got != 12.5 {
		t.Fatalf("expected override 12.5h, got %v", got)
	}
	zero := 0
	if got := timesheet.ComputePlannedHours(10, 100, &zero); got != 0 {
		t.Fatalf("expected override 0h, got %v", got)
	}
}

func TestDailyValidationAndUpsert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	memberRC := rcFor(f.tntA, f.memberA)
	viewerRC := rcFor(f.tntA, f.viewerA)

	// Viewer cannot log time
	_, err := f.svc.CreateOrUpsertEntry(ctx, viewerRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		ProjectID:   f.prjA1,
		TaskID:      f.taskA1,
		Category:    timesheet.CategoryProject,
		WorkDate:    "2026-04-06",
		Minutes:     60,
	})
	if err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer logging time, got %v", err)
	}

	// Minutes out of 1..1440 rejected
	for _, bad := range []int{0, -10, 1441} {
		_, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
			WorkspaceID: f.wsA,
			Category:    timesheet.CategoryMeeting,
			WorkDate:    "2026-04-06",
			Minutes:     bad,
		})
		if err == nil {
			t.Fatalf("expected error for minutes=%d", bad)
		}
	}

	// Log 1000 minutes on taskA1 + 440 minutes meeting = 1440 (exact limit allowed)
	r1, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		TaskID:      f.taskA1,
		Category:    timesheet.CategoryProject,
		WorkDate:    "2026-04-06",
		Minutes:     1000,
		Note:        "开发主流程",
	})
	if err != nil || r1.Entry == nil || r1.Entry.ProjectID != f.prjA1 {
		t.Fatalf("expected task project auto-resolved, got %+v err=%v", r1, err)
	}

	r2, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		Category:    timesheet.CategoryMeeting,
		WorkDate:    "2026-04-06",
		Minutes:     440,
		Note:        "架构评审",
	})
	if err != nil || r2.Entry == nil {
		t.Fatalf("expected exact 1440m day total to succeed, got %v", err)
	}

	// Adding 1 more minute on the same day must fail with 422 PHG_TS_DAILY_LIMIT_EXCEEDED
	_, err = f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		Category:    timesheet.CategoryOther,
		WorkDate:    "2026-04-06",
		Minutes:     1,
	})
	if !errs.IsCode(err, timesheet.CodeDailyLimitExceeded) {
		t.Fatalf("expected PHG_TS_DAILY_LIMIT_EXCEEDED, got %v", err)
	}

	// Upsert updates existing meeting cell cleanly to 120m
	up, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		Category:    timesheet.CategoryMeeting,
		WorkDate:    "2026-04-06",
		Minutes:     120,
		Upsert:      true,
	})
	if err != nil || up.Created || up.Entry == nil || up.Entry.Minutes != 120 {
		t.Fatalf("expected upsert update to 120m, got %+v err=%v", up, err)
	}

	// Upsert with 0 deletes the cell entry
	delRes, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		Category:    timesheet.CategoryMeeting,
		WorkDate:    "2026-04-06",
		Minutes:     0,
		Upsert:      true,
	})
	if err != nil || !delRes.Deleted {
		t.Fatalf("expected upsert-to-zero deletion, got %+v err=%v", delRes, err)
	}
}

func TestSubmitReviewLockingEventsAndAudit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	memberRC := rcFor(f.tntA, f.memberA)
	ownerRC := rcFor(f.tntA, f.ownerA)
	prjOwnRC := rcFor(f.tntA, f.prjOwnA)

	var mu sync.Mutex
	var gotEvents []events.Event
	unsub := f.bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		gotEvents = append(gotEvents, ev)
		mu.Unlock()
	})
	defer unsub()

	// Empty week cannot be submitted
	if _, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, "2026-04-06"); !errs.IsCode(err, timesheet.CodeEmptyWeek) {
		t.Fatalf("expected PHG_TS_EMPTY_WEEK, got %v", err)
	}

	// Create entry on taskA3 (owned by prjOwnA)
	created, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		TaskID:      f.taskA3,
		Category:    timesheet.CategoryProject,
		WorkDate:    "2026-04-07", // Tuesday of 2026-04-06 week
		Minutes:     240,
		Note:        "联调接口",
	})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}

	// Submit week
	period, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, "2026-04-06")
	if err != nil || period.Status != timesheet.StatusSubmitted || period.TotalMinutes != 240 {
		t.Fatalf("submit period failed: period=%+v err=%v", period, err)
	}

	// While submitted, member cannot add, update, or delete entries in that week
	if _, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		Category:    timesheet.CategoryOther,
		WorkDate:    "2026-04-08",
		Minutes:     60,
	}); !errs.IsCode(err, timesheet.CodePeriodLocked) {
		t.Fatalf("expected PHG_TS_PERIOD_LOCKED on create during submitted week, got %v", err)
	}
	newMin := 180
	if _, err := f.svc.UpdateEntry(ctx, memberRC, timesheet.UpdateEntryCmd{
		WorkspaceID: f.wsA,
		EntryID:     created.Entry.ID,
		Minutes:     &newMin,
	}); !errs.IsCode(err, timesheet.CodePeriodLocked) {
		t.Fatalf("expected PHG_TS_PERIOD_LOCKED on update, got %v", err)
	}
	if err := f.svc.DeleteEntry(ctx, memberRC, f.wsA, created.Entry.ID); !errs.IsCode(err, timesheet.CodePeriodLocked) {
		t.Fatalf("expected PHG_TS_PERIOD_LOCKED on delete, got %v", err)
	}

	// Member cannot approve their own period (not admin and not owner of prjA2)
	if _, err := f.svc.ReviewPeriod(ctx, memberRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA,
		PeriodID:    period.ID,
		Decision:    timesheet.StatusApproved,
	}); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 when non-owner member reviews, got %v", err)
	}

	// Rejecting without reason must fail
	if _, err := f.svc.ReviewPeriod(ctx, prjOwnRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA,
		PeriodID:    period.ID,
		Decision:    timesheet.StatusRejected,
		Reason:      "   ",
	}); !errs.IsCode(err, timesheet.CodeInvalidInput) {
		t.Fatalf("expected validation error when rejecting without reason, got %v", err)
	}

	// Project owner of prjA2 CAN reject with reason!
	rejected, err := f.svc.ReviewPeriod(ctx, prjOwnRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA,
		PeriodID:    period.ID,
		Decision:    timesheet.StatusRejected,
		Reason:      "请细化客户联调子模块说明",
	})
	if err != nil || rejected.Status != timesheet.StatusRejected || rejected.ReviewComment != "请细化客户联调子模块说明" {
		t.Fatalf("project owner reject failed: %+v err=%v", rejected, err)
	}

	// After rejection, member CAN edit and re-submit
	updatedNote := "联调订单与回调模块"
	upd, err := f.svc.UpdateEntry(ctx, memberRC, timesheet.UpdateEntryCmd{
		WorkspaceID: f.wsA,
		EntryID:     created.Entry.ID,
		Minutes:     &newMin,
		Note:        &updatedNote,
	})
	if err != nil || upd.Minutes != 180 || upd.Status != timesheet.StatusDraft {
		t.Fatalf("expected edit after rejection to succeed, got %+v err=%v", upd, err)
	}

	// Also add an entry on prjA1 (owned by ownerA, NOT prjOwnA) and re-submit
	if _, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		TaskID:      f.taskA1,
		Category:    timesheet.CategoryProject,
		WorkDate:    "2026-04-09",
		Minutes:     120,
	}); err != nil {
		t.Fatalf("create second entry: %v", err)
	}
	resubmitted, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, "2026-04-06")
	if err != nil || resubmitted.Status != timesheet.StatusSubmitted || resubmitted.TotalMinutes != 300 {
		t.Fatalf("resubmit failed: %+v err=%v", resubmitted, err)
	}

	// Now prjOwnA does NOT own prjA1, so prjOwnA must get 403!
	if _, err := f.svc.ReviewPeriod(ctx, prjOwnRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA,
		PeriodID:    resubmitted.ID,
		Decision:    timesheet.StatusApproved,
	}); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 when project owner does not own all involved projects, got %v", err)
	}

	// Workspace owner CAN approve!
	approved, err := f.svc.ReviewPeriod(ctx, ownerRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA,
		PeriodID:    resubmitted.ID,
		Decision:    timesheet.StatusApproved,
		Reason:      "确认无误",
	})
	if err != nil || approved.Status != timesheet.StatusApproved {
		t.Fatalf("workspace owner approve failed: %+v err=%v", approved, err)
	}

	// Approved week is locked against edits
	if err := f.svc.DeleteEntry(ctx, memberRC, f.wsA, created.Entry.ID); !errs.IsCode(err, timesheet.CodePeriodLocked) {
		t.Fatalf("expected PHG_TS_PERIOD_LOCKED on approved week delete, got %v", err)
	}

	// Verify domain events delivered in order
	if err := f.bus.Drain(ctx); err != nil {
		t.Fatalf("drain bus: %v", err)
	}
	mu.Lock()
	evCopy := append([]events.Event(nil), gotEvents...)
	mu.Unlock()
	if len(evCopy) != 4 {
		t.Fatalf("expected 4 events (submit, reject, submit, approve), got %d: %+v", len(evCopy), evCopy)
	}
	if evCopy[0].Type != events.TimesheetSubmitted ||
		evCopy[1].Type != events.TimesheetRejected ||
		evCopy[2].Type != events.TimesheetSubmitted ||
		evCopy[3].Type != events.TimesheetApproved {
		t.Fatalf("unexpected event sequence: %v, %v, %v, %v", evCopy[0].Type, evCopy[1].Type, evCopy[2].Type, evCopy[3].Type)
	}
	rejPayload, ok := evCopy[1].Payload.(events.TimesheetPeriodPayload)
	if !ok || rejPayload.Reason != "请细化客户联调子模块说明" || rejPayload.Reviewer != f.prjOwnA {
		t.Fatalf("unexpected reject payload: %+v", evCopy[1].Payload)
	}

	// Verify audit chain integrity contains timesheet review logs
	verifyRep, err := f.gov.Audit.VerifyTenantChain(ctx, f.tntA)
	if err != nil || !verifyRep.Verified || verifyRep.CheckedCount < 4 {
		t.Fatalf("audit chain verification failed: %+v err=%v", verifyRep, err)
	}
}

func TestSummaryTaskTimesheetTenantIsolationAndExport(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	memberRC := rcFor(f.tntA, f.memberA)
	userBRC := rcFor(f.tntB, f.userB)

	// Log 3.5h (210m) on taskA2 whose override planned hours is 2.5h => overrun!
	// Also include a formula-injection note to verify CSV/XLSX sanitization.
	_, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		TaskID:      f.taskA2,
		Category:    timesheet.CategoryProject,
		WorkDate:    "2026-04-10",
		Minutes:     210,
		Note:        "=CMD|' /C calc'!A0",
	})
	if err != nil {
		t.Fatalf("create overrun entry: %v", err)
	}
	_, err = f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		Category:    timesheet.CategorySupport,
		WorkDate:    "2026-04-10",
		Minutes:     60,
		Note:        "+SUM(1,2) 支持排障",
	})
	if err != nil {
		t.Fatalf("create support entry: %v", err)
	}

	// Task timesheet check
	tt, err := f.svc.GetTaskTimesheet(ctx, memberRC, f.prjA1, f.taskA2)
	if err != nil {
		t.Fatalf("GetTaskTimesheet: %v", err)
	}
	if tt.PlannedHours != 2.5 || tt.LoggedMinutes != 210 || tt.LoggedHours != 3.5 || !tt.Overrun || tt.VarianceHours != 1.0 {
		t.Fatalf("unexpected task timesheet: %+v", tt)
	}

	// Summary grouped by task
	sumTask, err := f.svc.GetSummary(ctx, memberRC, timesheet.SummaryQuery{
		WorkspaceID: f.wsA,
		From:        "2026-04-01",
		To:          "2026-04-30",
		ProjectID:   f.prjA1,
		GroupBy:     "task",
	})
	if err != nil {
		t.Fatalf("GetSummary task: %v", err)
	}
	// prjA1 planned = 16h (taskA1) + 2.5h (taskA2) = 18.5h, logged = 3.5h, overrunCount = 1 (taskA2)
	if sumTask.PlannedHours != 18.5 || sumTask.LoggedHours != 3.5 || sumTask.OverrunCount != 1 {
		t.Fatalf("unexpected task summary: %+v", sumTask)
	}

	// Summary grouped by project (workspace-wide)
	sumPrj, err := f.svc.GetSummary(ctx, memberRC, timesheet.SummaryQuery{
		WorkspaceID: f.wsA,
		From:        "2026-04-01",
		To:          "2026-04-30",
		GroupBy:     "project",
	})
	if err != nil {
		t.Fatalf("GetSummary project: %v", err)
	}
	if sumPrj.ProjectMinutes != 210 || sumPrj.NonProjectMinutes != 60 || sumPrj.LoggedMinutes != 270 {
		t.Fatalf("unexpected project summary minutes: %+v", sumPrj)
	}

	// Tenant isolation: tenant B user must not read tenant A workspace, task, or summary
	if _, err := f.svc.GetWeek(ctx, userBRC, f.wsA, "2026-04-06", ""); err == nil {
		t.Fatal("cross-tenant GetWeek must fail")
	}
	if _, err := f.svc.GetTaskTimesheet(ctx, userBRC, f.prjA1, f.taskA2); err == nil {
		t.Fatal("cross-tenant GetTaskTimesheet must fail")
	}
	if _, err := f.svc.GetSummary(ctx, userBRC, timesheet.SummaryQuery{WorkspaceID: f.wsA, From: "2026-04-01", To: "2026-04-30"}); err == nil {
		t.Fatal("cross-tenant GetSummary must fail")
	}

	// CSV export: UTF-8 BOM + formula injection sanitized
	csvExp, err := f.svc.Export(ctx, memberRC, timesheet.SummaryQuery{
		WorkspaceID: f.wsA,
		From:        "2026-04-01",
		To:          "2026-04-30",
	}, "csv")
	if err != nil {
		t.Fatalf("export csv: %v", err)
	}
	if !bytes.HasPrefix(csvExp.Data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM at start of CSV")
	}
	csvText := string(csvExp.Data[3:])
	if !strings.Contains(csvText, "'=CMD|") || !strings.Contains(csvText, "'+SUM(1,2)") {
		t.Fatalf("expected formula-injection cells to be single-quote escaped, got:\n%s", csvText)
	}

	// XLSX export: valid zip with well-formed XML sheets and formula sanitization
	xlsxExp, err := f.svc.Export(ctx, memberRC, timesheet.SummaryQuery{
		WorkspaceID: f.wsA,
		From:        "2026-04-01",
		To:          "2026-04-30",
	}, "xlsx")
	if err != nil {
		t.Fatalf("export xlsx: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(xlsxExp.Data), int64(len(xlsxExp.Data)))
	if err != nil {
		t.Fatalf("xlsx is not valid zip: %v", err)
	}
	seenFiles := make(map[string]string)
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", zf.Name, err)
		}
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		// Every entry in our xlsx is XML; verify well-formed XML decoding.
		dec := xml.NewDecoder(bytes.NewReader(raw))
		for {
			_, tokErr := dec.Token()
			if tokErr == io.EOF {
				break
			}
			if tokErr != nil {
				t.Fatalf("invalid XML in %s: %v", zf.Name, tokErr)
			}
		}
		seenFiles[zf.Name] = string(raw)
	}
	if !strings.Contains(seenFiles["xl/worksheets/sheet1.xml"], "&#39;=CMD|") {
		t.Fatalf("expected sanitized formula in sheet1.xml, got: %s", seenFiles["xl/worksheets/sheet1.xml"])
	}
	if !strings.Contains(seenFiles["xl/worksheets/sheet2.xml"], "合计") {
		t.Fatalf("expected summary total row in sheet2.xml, got: %s", seenFiles["xl/worksheets/sheet2.xml"])
	}
}

func TestTimesheetSecurityHardeningP0P1(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ownerRC := rcFor(f.tntA, f.ownerA)
	memberRC := rcFor(f.tntA, f.memberA)
	prjOwnRC := rcFor(f.tntA, f.prjOwnA)
	viewerRC := rcFor(f.tntA, f.viewerA)

	// Mark prjA1 as private (only ownerA and memberA can see it; prjOwnA cannot).
	now := time.Now().UTC().UnixMilli()
	if _, err := f.db.ExecContext(ctx, `UPDATE phg_projects SET visibility = 'private' WHERE tenant_id = ? AND id = ?`, f.tntA, f.prjA1); err != nil {
		t.Fatalf("set prjA1 private: %v", err)
	}
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'editor', ?, ?)`, f.tntA, f.prjA1, f.memberA, now, now); err != nil {
		t.Fatalf("add memberA to private prjA1: %v", err)
	}

	// memberA logs time on private prjA1 and workspace-visible prjA2
	privEntry, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		TaskID:      f.taskA1,
		Category:    timesheet.CategoryProject,
		WorkDate:    "2026-04-13",
		Minutes:     120,
		Note:        "SECRET_PRIVATE_PROJECT_NOTE",
	})
	if err != nil {
		t.Fatalf("log private entry: %v", err)
	}
	if _, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, timesheet.CreateEntryCmd{
		WorkspaceID: f.wsA,
		TaskID:      f.taskA3,
		Category:    timesheet.CategoryProject,
		WorkDate:    "2026-04-14",
		Minutes:     90,
		Note:        "PUBLIC_BETA_NOTE",
	}); err != nil {
		t.Fatalf("log public entry: %v", err)
	}

	// 1. P0-3: Export with inaccessible private project filter returns 404; workspace-wide export strips private entries!
	if _, err := f.svc.Export(ctx, prjOwnRC, timesheet.SummaryQuery{
		WorkspaceID: f.wsA,
		From:        "2026-04-01",
		To:          "2026-04-30",
		ProjectID:   f.prjA1,
	}, "csv"); err == nil || errs.FromError(err).HTTPStatus != http.StatusNotFound {
		t.Fatalf("expected 404 exporting inaccessible private project, got %v", err)
	}
	csvExp, err := f.svc.Export(ctx, prjOwnRC, timesheet.SummaryQuery{
		WorkspaceID: f.wsA,
		From:        "2026-04-01",
		To:          "2026-04-30",
	}, "csv")
	if err != nil {
		t.Fatalf("workspace csv export for prjOwnA: %v", err)
	}
	if strings.Contains(string(csvExp.Data), "SECRET_PRIVATE_PROJECT_NOTE") || strings.Contains(string(csvExp.Data), "ALPHA") {
		t.Fatalf("private project entry leaked in CSV export:\n%s", string(csvExp.Data))
	}
	// prjOwnA manages BETA, so the BETA hours show; the note stays hidden because memberA's week also has ALPHA,
	// which prjOwnA cannot review.
	if !strings.Contains(string(csvExp.Data), "BETA") || strings.Contains(string(csvExp.Data), "PUBLIC_BETA_NOTE") {
		t.Fatalf("expected managed BETA entry without its note in CSV export:\n%s", string(csvExp.Data))
	}

	// 2. P1-4: GetWeek(?userId=memberA) by prjOwnA is refused: the week includes private prjA1 they don't manage.
	if _, err := f.svc.GetWeek(ctx, prjOwnRC, f.wsA, "2026-04-13", f.memberA); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 GetWeek(?userId=memberA) for prjOwnA, got %v", err)
	}

	// 3. P1-4: Project-scoped API key cannot UpdateEntry/DeleteEntry on disallowed project, nor SubmitPeriod/ReviewPeriod!
	scopedKeyRC := reqctx.RequestContext{
		RequestID:       "req_ts_key",
		TenantID:        f.tntA,
		ActorID:         f.memberA,
		PrincipalType:   reqctx.PrincipalAPIKey,
		BoundWorkspace:  f.wsA,
		AllowedScopes:   []string{"project:read", "task:write", "timesheet:write"},
		AllowedProjects: []string{f.prjA2}, // Only prjA2 allowed, NOT prjA1!
	}
	emptyStr := ""
	catOther := timesheet.CategoryOther
	if _, err := f.svc.UpdateEntry(ctx, scopedKeyRC, timesheet.UpdateEntryCmd{
		WorkspaceID: f.wsA,
		EntryID:     privEntry.Entry.ID,
		Category:    &catOther,
		ProjectID:   &emptyStr,
		TaskID:      &emptyStr,
	}); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 updating disallowed project entry via scoped key, got %v", err)
	}
	if err := f.svc.DeleteEntry(ctx, scopedKeyRC, f.wsA, privEntry.Entry.ID); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 deleting disallowed project entry via scoped key, got %v", err)
	}
	if _, err := f.svc.SubmitPeriod(ctx, scopedKeyRC, f.wsA, "2026-04-13"); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 SubmitPeriod with project-scoped API key, got %v", err)
	}

	// 4. P1-4 & SQL #4: Effective project manager (phg_project_members.role='manager') can list & review team periods,
	// while a demoted project owner cannot!
	// Delete prjA1 entry so memberA's week only has prjA2, then submit.
	if err := f.svc.DeleteEntry(ctx, memberRC, f.wsA, privEntry.Entry.ID); err != nil {
		t.Fatalf("delete priv entry: %v", err)
	}
	period, err := f.svc.SubmitPeriod(ctx, memberRC, f.wsA, "2026-04-13")
	if err != nil {
		t.Fatalf("submit period: %v", err)
	}

	// Demote prjOwnA to 'viewer' on prjA2 -> can no longer review!
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'viewer', ?, ?)`, f.tntA, f.prjA2, f.prjOwnA, now, now); err != nil {
		t.Fatalf("demote prjOwnA: %v", err)
	}
	if _, err := f.svc.ReviewPeriod(ctx, prjOwnRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA,
		PeriodID:    period.ID,
		Decision:    timesheet.StatusApproved,
	}); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for demoted project owner reviewing period, got %v", err)
	}

	// Elevate viewerA to project 'manager' on prjA2 -> CAN list team periods & approve!
	if _, err := f.db.ExecContext(ctx, `
		INSERT INTO phg_project_members (tenant_id, project_id, user_id, role, created_at_ms, updated_at_ms)
		VALUES (?, ?, ?, 'manager', ?, ?)`, f.tntA, f.prjA2, f.viewerA, now, now); err != nil {
		t.Fatalf("promote viewerA to project manager: %v", err)
	}
	teamPeriods, err := f.svc.ListPeriods(ctx, viewerRC, f.wsA, timesheet.StatusSubmitted, "team")
	if err != nil || len(teamPeriods) != 1 || teamPeriods[0].ID != period.ID {
		t.Fatalf("expected project manager to list 1 team period, got len=%d err=%v", len(teamPeriods), err)
	}
	// Scoped API key on ownerA still rejected on ReviewPeriod
	ownerScopedKey := reqctx.RequestContext{
		RequestID:       "req_rev_key",
		TenantID:        f.tntA,
		ActorID:         f.ownerA,
		PrincipalType:   reqctx.PrincipalAPIKey,
		BoundWorkspace:  f.wsA,
		AllowedScopes:   []string{"project:read", "task:write"},
		AllowedProjects: []string{f.prjA2},
	}
	if _, err := f.svc.ReviewPeriod(ctx, ownerScopedKey, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA,
		PeriodID:    period.ID,
		Decision:    timesheet.StatusApproved,
	}); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 ReviewPeriod with project-scoped API key, got %v", err)
	}
	// Elevated project manager approves cleanly!
	approved, err := f.svc.ReviewPeriod(ctx, viewerRC, timesheet.ReviewPeriodCmd{
		WorkspaceID: f.wsA,
		PeriodID:    period.ID,
		Decision:    timesheet.StatusApproved,
	})
	if err != nil || approved.Status != timesheet.StatusApproved {
		t.Fatalf("expected project manager to approve period, got %+v err=%v", approved, err)
	}
	_ = ownerRC
}

// Reports and colleague weeks only expose what the caller may review: own entries, colleagues' hours on
// managed projects (notes only for weeks the caller can review), and colleagues' no-project time to admins only.
func TestTimesheetReportsAndWeekHideColleaguesTime(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ownerRC := rcFor(f.tntA, f.ownerA)
	memberRC := rcFor(f.tntA, f.memberA)
	prjOwnRC := rcFor(f.tntA, f.prjOwnA) // manages BETA (prjA2) as its owner
	viewerRC := rcFor(f.tntA, f.viewerA)

	for _, cmd := range []timesheet.CreateEntryCmd{
		{TaskID: f.taskA1, Category: timesheet.CategoryProject, WorkDate: "2026-04-13", Minutes: 120, Note: "ALPHA_NOTE"},
		{TaskID: f.taskA3, Category: timesheet.CategoryProject, WorkDate: "2026-04-14", Minutes: 90, Note: "BETA_NOTE_MIXED_WEEK"},
		{Category: timesheet.CategorySupport, WorkDate: "2026-04-15", Minutes: 60, Note: "SECRET-medical-leave"},
		{TaskID: f.taskA3, Category: timesheet.CategoryProject, WorkDate: "2026-04-21", Minutes: 30, Note: "BETA_NOTE_OWN_WEEK"},
	} {
		cmd.WorkspaceID = f.wsA
		if _, err := f.svc.CreateOrUpsertEntry(ctx, memberRC, cmd); err != nil {
			t.Fatalf("log %s: %v", cmd.Note, err)
		}
	}
	april := timesheet.SummaryQuery{WorkspaceID: f.wsA, From: "2026-04-01", To: "2026-04-30"}
	exportCSV := func(rc reqctx.RequestContext) string {
		t.Helper()
		exp, err := f.svc.Export(ctx, rc, april, "csv")
		if err != nil {
			t.Fatalf("export: %v", err)
		}
		return string(exp.Data)
	}
	summary := func(rc reqctx.RequestContext) *timesheet.SummaryReportDTO {
		t.Helper()
		sum, err := f.svc.GetSummary(ctx, rc, april)
		if err != nil {
			t.Fatalf("summary: %v", err)
		}
		return sum
	}

	// A plain viewer sees none of a colleague's time.
	if csv := exportCSV(viewerRC); strings.Contains(csv, "SECRET-medical-leave") || strings.Contains(csv, "李开发") {
		t.Fatalf("viewer export leaked a colleague's entries:\n%s", csv)
	}
	if sum := summary(viewerRC); sum.LoggedMinutes != 0 {
		t.Fatalf("viewer summary counted colleague minutes: %+v", sum)
	}

	// The BETA manager sees BETA hours only; the note only for the week made up entirely of BETA.
	csv := exportCSV(prjOwnRC)
	for _, leaked := range []string{"SECRET-medical-leave", "ALPHA", "BETA_NOTE_MIXED_WEEK"} {
		if strings.Contains(csv, leaked) {
			t.Fatalf("BETA manager export leaked %q:\n%s", leaked, csv)
		}
	}
	if !strings.Contains(csv, "BETA_NOTE_OWN_WEEK") {
		t.Fatalf("BETA manager should see the note of a week they can review:\n%s", csv)
	}
	if sum := summary(prjOwnRC); sum.LoggedMinutes != 120 || sum.NonProjectMinutes != 0 {
		t.Fatalf("BETA manager summary = %+v, want 120 project minutes only", sum)
	}

	// The workspace owner sees everything, including no-project time and notes.
	if csv := exportCSV(ownerRC); !strings.Contains(csv, "SECRET-medical-leave") || !strings.Contains(csv, "BETA_NOTE_MIXED_WEEK") {
		t.Fatalf("owner export should contain every entry:\n%s", csv)
	}

	// A project-scoped key never sees a colleague's no-project time, even for an owner.
	ownerKey := reqctx.RequestContext{
		RequestID: "req_key", TenantID: f.tntA, ActorID: f.ownerA, PrincipalType: reqctx.PrincipalAPIKey, BoundWorkspace: f.wsA,
		AllowedScopes: []string{"project:read", "export:read"}, AllowedProjects: []string{f.prjA2},
	}
	if csv := exportCSV(ownerKey); strings.Contains(csv, "SECRET-medical-leave") || strings.Contains(csv, "ALPHA") {
		t.Fatalf("project-scoped key export leaked:\n%s", csv)
	}
	if sum := summary(ownerKey); sum.NonProjectMinutes != 0 {
		t.Fatalf("project-scoped key summary counted no-project minutes: %+v", sum)
	}
	wk, err := f.svc.GetWeek(ctx, ownerKey, f.wsA, "2026-04-13", f.memberA)
	if err != nil {
		t.Fatalf("GetWeek with owner key: %v", err)
	}
	for _, e := range wk.Entries {
		if e.ProjectID != f.prjA2 {
			t.Fatalf("project-scoped key GetWeek leaked entry: %+v", e)
		}
	}

	// GetWeek of a colleague needs the right to review that week.
	if _, err := f.svc.GetWeek(ctx, prjOwnRC, f.wsA, "2026-04-13", f.memberA); err == nil || errs.FromError(err).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403 for BETA manager on a week with ALPHA, got %v", err)
	}
	wk, err = f.svc.GetWeek(ctx, prjOwnRC, f.wsA, "2026-04-20", f.memberA)
	if err != nil || len(wk.Entries) != 1 || wk.Entries[0].Note != "BETA_NOTE_OWN_WEEK" {
		t.Fatalf("BETA manager should view the BETA-only week, got %+v err=%v", wk, err)
	}
}
