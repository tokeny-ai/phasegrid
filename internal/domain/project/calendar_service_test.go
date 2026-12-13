package project

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

func requireAppErr(t *testing.T, err error, status int, reason string) *errs.AppError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %d %s, got nil error", status, reason)
	}
	ae := errs.AsAppError(err)
	if ae == nil {
		t.Fatalf("expected app error %d %s, got %v", status, reason, err)
	}
	if ae.HTTPStatus != status || ae.Reason != reason {
		t.Fatalf("expected %d %s, got %d %s (%s)", status, reason, ae.HTTPStatus, ae.Reason, ae.Message)
	}
	return ae
}

func calIDByCode(t *testing.T, env *testEnv, code string) string {
	t.Helper()
	cals, err := env.svc.ListWorkspaceCalendars(env.ctx, env.ownerRC, env.wsID)
	if err != nil {
		t.Fatalf("list calendars: %v", err)
	}
	for _, c := range cals {
		if c.Code == code {
			return c.ID
		}
	}
	t.Fatalf("calendar %s not found", code)
	return ""
}

func getCalendar(t *testing.T, env *testEnv, calID string) CalendarDTO {
	t.Helper()
	cals, err := env.svc.ListWorkspaceCalendars(env.ctx, env.ownerRC, env.wsID)
	if err != nil {
		t.Fatalf("list calendars: %v", err)
	}
	for _, c := range cals {
		if c.ID == calID {
			return c
		}
	}
	t.Fatalf("calendar %s not listed", calID)
	return CalendarDTO{}
}

// newCalendarProject creates an active project anchored on Monday 2026-06-01 (a week without CN holidays) with one
// 6-working-day task, so the task spans the weekend under a Mon–Fri calendar.
func newCalendarProject(t *testing.T, env *testEnv, rc reqctx.RequestContext, wsID, code, calID string) (ProjectDTO, string) {
	t.Helper()
	prj, err := env.svc.CreateProject(env.ctx, rc, CreateProjectCmd{
		WorkspaceID:      wsID,
		Code:             code,
		Name:             "日历项目" + code,
		CalendarID:       calID,
		AnchorStartDate:  "2026-06-01",
		StartImmediately: true,
	})
	if err != nil {
		t.Fatalf("create project %s: %v", code, err)
	}
	dur := 12
	delta, err := env.svc.CreateTask(env.ctx, rc, CreateTaskCmd{ProjectID: prj.ID, Title: "跨周末任务", DurationHalfDays: &dur})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	return *prj, delta.CreatedID
}

// taskEndDate returns the date the task finishes on.
func taskEndDate(t *testing.T, env *testEnv, projectID, taskID string) string {
	t.Helper()
	task, err := env.svc.GetTask(env.ctx, env.ownerRC, projectID, taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	// EndSlot is exclusive; report the day of the last scheduled half-day.
	d, _ := cpm.SlotToISODate(task.EndSlot - 1)
	return d
}

func projectRev(t *testing.T, env *testEnv, projectID string) int64 {
	t.Helper()
	prj, err := env.svc.GetProject(env.ctx, env.ownerRC, projectID)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	return prj.Rev
}

func captureEvents(env *testEnv) func() []events.Event {
	bus := events.NewBus()
	env.svc.events = bus
	var mu sync.Mutex
	var got []events.Event
	bus.Subscribe(func(_ context.Context, ev events.Event) {
		mu.Lock()
		got = append(got, ev)
		mu.Unlock()
	})
	return func() []events.Event {
		_ = bus.Drain(context.Background())
		mu.Lock()
		defer mu.Unlock()
		return append([]events.Event(nil), got...)
	}
}

func TestCalendarCreateValidationAndAuthz(t *testing.T) {
	env := setupProjectTestEnv(t)
	statutoryID := calIDByCode(t, env, cpm.CalendarCodeCNStatutory)

	if _, err := env.svc.CreateCalendar(env.ctx, env.memberRC, env.wsID, CreateCalendarCmd{Name: "996", WorkweekMask: 126}); err == nil {
		t.Fatal("member without project:write must not create calendars")
	}
	requireAppErr(t, func() error {
		_, err := env.svc.CreateCalendar(env.ctx, env.otherRC, env.wsID, CreateCalendarCmd{Name: "外租户", WorkweekMask: 126})
		return err
	}(), http.StatusForbidden, "ACTOR_NOT_WORKSPACE_MEMBER")

	invalid := []struct {
		name   string
		cmd    CreateCalendarCmd
		reason string
	}{
		{"no working days", CreateCalendarCmd{Name: "空", WorkweekMask: 0}, "NO_WORKING_DAYS"},
		{"mask overflow", CreateCalendarCmd{Name: "溢出", WorkweekMask: 200}, "INVALID_WORKWEEK_MASK"},
		{"impossible date", CreateCalendarCmd{Name: "错日期", WorkweekMask: 62, ExtraOverrides: []cpm.OverrideRule{{Date: "2026-02-30", Mode: "off"}}}, "INVALID_OVERRIDE_DATE"},
		{"before horizon", CreateCalendarCmd{Name: "过早", WorkweekMask: 62, ExtraOverrides: []cpm.OverrideRule{{Date: "2019-12-31", Mode: "off"}}}, "INVALID_OVERRIDE_DATE"},
		{"after horizon", CreateCalendarCmd{Name: "过晚", WorkweekMask: 62, ExtraOverrides: []cpm.OverrideRule{{Date: "2050-01-01", Mode: "off"}}}, "INVALID_OVERRIDE_DATE"},
		{"bad mode", CreateCalendarCmd{Name: "模式", WorkweekMask: 62, ExtraOverrides: []cpm.OverrideRule{{Date: "2026-06-06", Mode: "holiday"}}}, "INVALID_OVERRIDE_MODE"},
		{"long label", CreateCalendarCmd{Name: "说明", WorkweekMask: 62, ExtraOverrides: []cpm.OverrideRule{{Date: "2026-06-06", Mode: "work", Label: strings.Repeat("加", 33)}}}, "OVERRIDE_LABEL_TOO_LONG"},
		{"bad code", CreateCalendarCmd{Code: "坏 代号", Name: "代号", WorkweekMask: 62}, "INVALID_CALENDAR_CODE"},
		{"empty name", CreateCalendarCmd{Name: "  ", WorkweekMask: 62}, "INVALID_CALENDAR_NAME"},
	}
	for _, tc := range invalid {
		_, err := env.svc.CreateCalendar(env.ctx, env.ownerRC, env.wsID, tc.cmd)
		requireAppErr(t, err, http.StatusUnprocessableEntity, tc.reason)
	}

	// Duplicate dates collapse to the last rule and come back sorted; a 32-rune label is accepted.
	label32 := strings.Repeat("班", 32)
	cal, err := env.svc.CreateCalendar(env.ctx, env.ownerRC, env.wsID, CreateCalendarCmd{
		Code:         "team-996",
		Name:         " 996 冲刺 ",
		WorkweekMask: 126,
		ExtraOverrides: []cpm.OverrideRule{
			{Date: "2026-06-07", Mode: "work", Label: "初版"},
			{Date: "2026-06-01", Mode: "off", Label: "团建"},
			{Date: "2026-06-07", Mode: "am_work_pm_off", Label: label32},
		},
	})
	if err != nil {
		t.Fatalf("create calendar: %v", err)
	}
	if cal.Name != "996 冲刺" || cal.WorkweekMask != 126 || cal.IsBuiltin || cal.ProjectCount != 0 {
		t.Fatalf("unexpected created calendar: %+v", cal)
	}
	if len(cal.Overrides) != 2 || cal.Overrides[0].Date != "2026-06-01" || cal.Overrides[1].Mode != "am_work_pm_off" || cal.Overrides[1].Label != label32 {
		t.Fatalf("overrides not deduped/sorted: %+v", cal.Overrides)
	}
	_, err = env.svc.CreateCalendar(env.ctx, env.ownerRC, env.wsID, CreateCalendarCmd{Code: "team-996", Name: "重复", WorkweekMask: 62})
	requireAppErr(t, err, http.StatusConflict, "CALENDAR_CODE_EXISTS")

	// Copying a base calendar inherits its mask (when omitted) and overrides; extra overrides win per date.
	copied, err := env.svc.CreateCalendar(env.ctx, env.ownerRC, env.wsID, CreateCalendarCmd{
		Name:           "法定节假日 + 国庆加班",
		BaseCalendarID: statutoryID,
		ExtraOverrides: []cpm.OverrideRule{{Date: "2026-10-03", Mode: "work", Label: "国庆加班"}},
	})
	if err != nil {
		t.Fatalf("create from base: %v", err)
	}
	base := getCalendar(t, env, statutoryID)
	if copied.WorkweekMask != 62 || copied.OverrideCount != base.OverrideCount || copied.Code == "" {
		t.Fatalf("copy did not inherit base: mask=%d overrides=%d/%d code=%q", copied.WorkweekMask, copied.OverrideCount, base.OverrideCount, copied.Code)
	}
	for _, ov := range copied.Overrides {
		if ov.Date == "2026-10-03" && ov.Mode != "work" {
			t.Fatalf("extra override must replace the base rule for the same date: %+v", ov)
		}
	}
}

func TestCalendarUpdateDeleteBuiltinProtectionAndDefault(t *testing.T) {
	env := setupProjectTestEnv(t)
	stdID := calIDByCode(t, env, cpm.CalendarCodeStandard5Day)
	statutoryID := calIDByCode(t, env, cpm.CalendarCodeCNStatutory)

	name := "改名"
	mask := uint8(126)
	_, err := env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: stdID, Name: &name})
	ae := requireAppErr(t, err, http.StatusForbidden, "CANNOT_MUTATE_BUILTIN_CALENDAR")
	if ae.Details["reason"] != "builtin" {
		t.Fatalf("builtin refusal must carry details.reason=builtin: %+v", ae.Details)
	}
	_, err = env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: stdID, WorkweekMask: &mask})
	requireAppErr(t, err, http.StatusForbidden, "CANNOT_MUTATE_BUILTIN_CALENDAR")
	err = env.svc.DeleteCalendar(env.ctx, env.ownerRC, env.wsID, stdID)
	requireAppErr(t, err, http.StatusForbidden, "CANNOT_MUTATE_BUILTIN_CALENDAR")

	// A builtin calendar may still become the tenant default; exactly one default remains.
	yes := true
	res, err := env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: stdID, SetAsDefault: &yes})
	if err != nil || !res.Calendar.IsDefault {
		t.Fatalf("make builtin default: %v %+v", err, res)
	}
	if getCalendar(t, env, statutoryID).IsDefault {
		t.Fatal("previous default must be cleared")
	}
	no := false
	_, err = env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: stdID, SetAsDefault: &no})
	requireAppErr(t, err, http.StatusUnprocessableEntity, "DEFAULT_CALENDAR_REQUIRED")

	custom, err := env.svc.CreateCalendar(env.ctx, env.ownerRC, env.wsID, CreateCalendarCmd{Name: "自定义", WorkweekMask: 62})
	if err != nil {
		t.Fatalf("create custom: %v", err)
	}
	zero := uint8(0)
	_, err = env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: custom.ID, WorkweekMask: &zero})
	requireAppErr(t, err, http.StatusUnprocessableEntity, "NO_WORKING_DAYS")
	badOv := []cpm.OverrideRule{{Date: "2026-13-01", Mode: "off"}}
	_, err = env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: custom.ID, Overrides: &badOv})
	requireAppErr(t, err, http.StatusUnprocessableEntity, "INVALID_OVERRIDE_DATE")
	if _, err := env.svc.UpdateCalendar(env.ctx, env.memberRC, env.wsID, UpdateCalendarCmd{CalendarID: custom.ID, Name: &name}); err == nil {
		t.Fatal("member without project:write must not edit calendars")
	}

	// Default and in-use calendars cannot be deleted; the in-use refusal lists the projects.
	if _, err := env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: custom.ID, SetAsDefault: &yes}); err != nil {
		t.Fatalf("make custom default: %v", err)
	}
	ae = requireAppErr(t, env.svc.DeleteCalendar(env.ctx, env.ownerRC, env.wsID, custom.ID), http.StatusConflict, "CANNOT_DELETE_DEFAULT_CALENDAR")
	if ae.Details["reason"] != "default" {
		t.Fatalf("expected details.reason=default: %+v", ae.Details)
	}
	if _, err := env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: stdID, SetAsDefault: &yes}); err != nil {
		t.Fatalf("restore default: %v", err)
	}
	prj, _ := newCalendarProject(t, env, env.ownerRC, env.wsID, "CALDEL", custom.ID)
	ae = requireAppErr(t, env.svc.DeleteCalendar(env.ctx, env.ownerRC, env.wsID, custom.ID), http.StatusConflict, "CALENDAR_BOUND_TO_PROJECTS")
	refs, ok := ae.Details["projects"].([]CalendarProjectRef)
	if ae.Details["reason"] != "in_use" || !ok || len(refs) != 1 || refs[0].ID != prj.ID || refs[0].Name != prj.Name {
		t.Fatalf("in-use refusal must list the project: %+v", ae.Details)
	}
	if c := getCalendar(t, env, custom.ID); c.ProjectCount != 1 {
		t.Fatalf("projectCount = %d, want 1", c.ProjectCount)
	}
	if _, err := env.svc.SetProjectCalendar(env.ctx, env.ownerRC, prj.ID, stdID); err != nil {
		t.Fatalf("switch away: %v", err)
	}
	if err := env.svc.DeleteCalendar(env.ctx, env.ownerRC, env.wsID, custom.ID); err != nil {
		t.Fatalf("delete unused calendar: %v", err)
	}
	requireAppErr(t, env.svc.DeleteCalendar(env.ctx, env.ownerRC, env.wsID, custom.ID), http.StatusNotFound, "CALENDAR_NOT_FOUND")
}

func TestProjectCalendarSwitchRecomputesSchedule(t *testing.T) {
	env := setupProjectTestEnv(t)
	got := captureEvents(env)
	stdID := calIDByCode(t, env, cpm.CalendarCodeStandard5Day)
	sprintID := calIDByCode(t, env, cpm.CalendarCodeSprint6DayCN)

	prj, taskID := newCalendarProject(t, env, env.ownerRC, env.wsID, "CALSW", stdID)
	if end := taskEndDate(t, env, prj.ID, taskID); end != "2026-06-08" {
		t.Fatalf("Mon–Fri: 6 working days from Mon 06-01 must end Mon 06-08, got %s", end)
	}
	revBefore := projectRev(t, env, prj.ID)

	if _, err := env.svc.SetProjectCalendar(env.ctx, env.memberRC, prj.ID, sprintID); err == nil {
		t.Fatal("member without project:write must not switch calendars")
	}
	res, err := env.svc.SetProjectCalendar(env.ctx, env.ownerRC, prj.ID, sprintID)
	if err != nil {
		t.Fatalf("switch calendar: %v", err)
	}
	if !res.Changed || res.Cloned || res.Project.CalendarID != sprintID || res.Calendar.ID != sprintID || res.Project.Rev <= revBefore {
		t.Fatalf("unexpected switch result: changed=%v cloned=%v cal=%s rev=%d->%d", res.Changed, res.Cloned, res.Project.CalendarID, revBefore, res.Project.Rev)
	}
	if end := taskEndDate(t, env, prj.ID, taskID); end != "2026-06-06" {
		t.Fatalf("Mon–Sat: the task must finish on Saturday 06-06, got %s", end)
	}
	var calEv *events.Event
	for _, ev := range got() {
		if ev.Type == events.CalendarChanged {
			ev := ev
			calEv = &ev
		}
	}
	if calEv == nil || calEv.ProjectID != prj.ID || calEv.TargetID != sprintID {
		t.Fatalf("expected calendar.changed for the project, got %+v", calEv)
	}
	payload := calEv.Payload.(events.CalendarChangedPayload)
	if payload.PreviousCalendarID != stdID || payload.Cause != events.CalendarCauseProjectSwitch || payload.NewRev != res.Project.Rev || len(payload.ScheduleShifts) == 0 {
		t.Fatalf("unexpected payload: %+v", payload)
	}

	again, err := env.svc.SetProjectCalendar(env.ctx, env.ownerRC, prj.ID, sprintID)
	if err != nil || again.Changed || again.Project.Rev != res.Project.Rev {
		t.Fatalf("switching to the current calendar must be a no-op: %v %+v", err, again)
	}
	_, err = env.svc.SetProjectCalendar(env.ctx, env.ownerRC, prj.ID, "cal_does_not_exist")
	requireAppErr(t, err, http.StatusNotFound, "CALENDAR_NOT_FOUND")
}

func TestProjectCalendarOverrideClonesSharedCalendarAndIsIdempotent(t *testing.T) {
	env := setupProjectTestEnv(t)
	shared, err := env.svc.CreateCalendar(env.ctx, env.ownerRC, env.wsID, CreateCalendarCmd{Name: "团队五天制", WorkweekMask: 62})
	if err != nil {
		t.Fatalf("create calendar: %v", err)
	}
	prjA, taskA := newCalendarProject(t, env, env.ownerRC, env.wsID, "CALA", shared.ID)
	prjB, taskB := newCalendarProject(t, env, env.ownerRC, env.wsID, "CALB", shared.ID)

	_, err = env.svc.UpsertProjectCalendarOverride(env.ctx, env.ownerRC, prjA.ID, cpm.OverrideRule{Date: "2026-06-06", Mode: "overtime"})
	requireAppErr(t, err, http.StatusUnprocessableEntity, "INVALID_OVERRIDE_MODE")
	if _, err := env.svc.UpsertProjectCalendarOverride(env.ctx, env.memberRC, prjA.ID, cpm.OverrideRule{Date: "2026-06-06", Mode: "work"}); err == nil {
		t.Fatal("member without project:write must not edit project calendars")
	}

	// Saturday overtime on project A: the shared calendar is cloned for A; B keeps its schedule.
	overtime := cpm.OverrideRule{Date: "2026-06-06", Mode: "work", Label: "周六加班"}
	res, err := env.svc.UpsertProjectCalendarOverride(env.ctx, env.ownerRC, prjA.ID, overtime)
	if err != nil {
		t.Fatalf("upsert override: %v", err)
	}
	if !res.Cloned || !res.Changed || res.Calendar.ID == shared.ID || res.Project.CalendarID != res.Calendar.ID {
		t.Fatalf("shared calendar must be cloned for project A: %+v", res)
	}
	if res.Calendar.Name != "团队五天制（"+prjA.Name+"）" || res.Calendar.ProjectCount != 1 || res.Calendar.IsBuiltin || res.Calendar.IsDefault {
		t.Fatalf("unexpected clone: %+v", res.Calendar)
	}
	if len(res.Calendar.Overrides) != 1 || res.Calendar.Overrides[0] != overtime {
		t.Fatalf("clone must carry the new override: %+v", res.Calendar.Overrides)
	}
	if end := taskEndDate(t, env, prjA.ID, taskA); end != "2026-06-06" {
		t.Fatalf("overtime Saturday must pull A's task to 06-06, got %s", end)
	}
	if end := taskEndDate(t, env, prjB.ID, taskB); end != "2026-06-08" {
		t.Fatalf("project B must be untouched, got %s", end)
	}
	if c := getCalendar(t, env, shared.ID); c.OverrideCount != 0 || c.ProjectCount != 1 {
		t.Fatalf("shared calendar must be unchanged and now used by B only: %+v", c)
	}
	cloneID := res.Calendar.ID
	rev := res.Project.Rev

	// Repeating the identical upsert writes nothing.
	again, err := env.svc.UpsertProjectCalendarOverride(env.ctx, env.ownerRC, prjA.ID, overtime)
	if err != nil || again.Changed || again.Cloned || again.Calendar.ID != cloneID || again.Project.Rev != rev {
		t.Fatalf("identical upsert must be a no-op: %v %+v", err, again)
	}

	// A's calendar is now exclusive: further edits happen in place.
	holiday, err := env.svc.UpsertProjectCalendarOverride(env.ctx, env.ownerRC, prjA.ID, cpm.OverrideRule{Date: "2026-06-02", Mode: "off", Label: "临时停工"})
	if err != nil || holiday.Cloned || holiday.Calendar.ID != cloneID || holiday.Calendar.OverrideCount != 2 || holiday.Project.Rev <= rev {
		t.Fatalf("exclusive calendar must be edited in place: %v %+v", err, holiday)
	}
	if end := taskEndDate(t, env, prjA.ID, taskA); end != "2026-06-08" {
		t.Fatalf("day off on Tuesday must push the task back to 06-08, got %s", end)
	}

	removed, err := env.svc.RemoveProjectCalendarOverride(env.ctx, env.ownerRC, prjA.ID, "2026-06-02")
	if err != nil || !removed.Changed || removed.Cloned || removed.Calendar.OverrideCount != 1 {
		t.Fatalf("remove override: %v %+v", err, removed)
	}
	if end := taskEndDate(t, env, prjA.ID, taskA); end != "2026-06-06" {
		t.Fatalf("removing the day off must restore 06-06, got %s", end)
	}
	noop, err := env.svc.RemoveProjectCalendarOverride(env.ctx, env.ownerRC, prjA.ID, "2026-06-02")
	if err != nil || noop.Changed || noop.Project.Rev != removed.Project.Rev {
		t.Fatalf("removing a missing override must be a no-op: %v %+v", err, noop)
	}
	_, err = env.svc.RemoveProjectCalendarOverride(env.ctx, env.ownerRC, prjA.ID, "06/02/2026")
	requireAppErr(t, err, http.StatusUnprocessableEntity, "INVALID_OVERRIDE_DATE")
}

func TestProjectCalendarOverrideClonesBuiltinAndExplicitClone(t *testing.T) {
	env := setupProjectTestEnv(t)
	stdID := calIDByCode(t, env, cpm.CalendarCodeStandard5Day)
	prj, taskID := newCalendarProject(t, env, env.ownerRC, env.wsID, "CALBI", stdID)

	// Even as the only user, a builtin calendar is never edited in place.
	res, err := env.svc.UpsertProjectCalendarOverride(env.ctx, env.ownerRC, prj.ID, cpm.OverrideRule{Date: "2026-06-06", Mode: "work"})
	if err != nil || !res.Cloned || res.Calendar.ID == stdID {
		t.Fatalf("builtin calendar must be cloned: %v %+v", err, res)
	}
	if std := getCalendar(t, env, stdID); std.OverrideCount != 0 {
		t.Fatalf("builtin calendar must stay unchanged: %+v", std)
	}
	if end := taskEndDate(t, env, prj.ID, taskID); end != "2026-06-06" {
		t.Fatalf("overtime must shorten the task, got %s", end)
	}

	clone, err := env.svc.CloneProjectCalendar(env.ctx, env.ownerRC, prj.ID)
	if err != nil || !clone.Cloned || clone.Calendar.ID == res.Calendar.ID || clone.Project.CalendarID != clone.Calendar.ID {
		t.Fatalf("explicit clone: %v %+v", err, clone)
	}
	// Cloning a clone keeps a single project suffix and the same working time.
	if strings.Count(clone.Calendar.Name, "（"+prj.Name+"）") != 1 || clone.Calendar.OverrideCount != 1 || clone.Project.Rev <= res.Project.Rev {
		t.Fatalf("unexpected clone of clone: %+v", clone.Calendar)
	}
	if end := taskEndDate(t, env, prj.ID, taskID); end != "2026-06-06" {
		t.Fatalf("clone must keep the schedule, got %s", end)
	}
}

func TestUpdateSharedCalendarRecomputesAllProjectsAndScopeGuard(t *testing.T) {
	env := setupProjectTestEnv(t)
	shared, err := env.svc.CreateCalendar(env.ctx, env.ownerRC, env.wsID, CreateCalendarCmd{Name: "共享日历", WorkweekMask: 62})
	if err != nil {
		t.Fatalf("create calendar: %v", err)
	}
	prjA, taskA := newCalendarProject(t, env, env.ownerRC, env.wsID, "SHA", shared.ID)
	prjB, taskB := newCalendarProject(t, env, env.ownerRC, env.wsID, "SHB", shared.ID)

	sixDay := uint8(126)
	res, err := env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: shared.ID, WorkweekMask: &sixDay})
	if err != nil {
		t.Fatalf("update shared calendar: %v", err)
	}
	if len(res.AffectedProjects) != 2 || res.Calendar.ProjectCount != 2 || res.Calendar.Version != shared.Version+1 {
		t.Fatalf("unexpected update result: %+v", res)
	}
	for _, pt := range [][2]string{{prjA.ID, taskA}, {prjB.ID, taskB}} {
		if end := taskEndDate(t, env, pt[0], pt[1]); end != "2026-06-06" {
			t.Fatalf("project %s must be recomputed under Mon–Sat, got %s", pt[0], end)
		}
	}
	// Renaming does not change working time, so nothing is recomputed.
	nm := "共享六天制"
	res, err = env.svc.UpdateCalendar(env.ctx, env.ownerRC, env.wsID, UpdateCalendarCmd{CalendarID: shared.ID, Name: &nm})
	if err != nil || len(res.AffectedProjects) != 0 || res.Calendar.Name != nm {
		t.Fatalf("rename: %v %+v", err, res)
	}

	// An admin of this workspace cannot edit a calendar also used by another workspace they are not a member of.
	mgrID := id.MustNew(id.PrefixUser)
	ws2 := id.MustNew(id.PrefixWorkspace)
	err = env.bundle.WithTx(env.ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := tx.ExecContext(txCtx, `INSERT INTO phg_users (id, tenant_id, email, display_name, created_at_ms, updated_at_ms) VALUES (?, ?, 'mgr@acme.cn', '经理', 1, 1)`, mgrID, env.tenantID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `INSERT INTO phg_workspaces (id, tenant_id, slug, name, is_default, created_by, created_at_ms, updated_at_ms) VALUES (?, ?, 'ops', '运营空间', 0, ?, 1, 1)`, ws2, env.tenantID, env.user1ID); err != nil {
			return err
		}
		for _, m := range [][3]string{{env.wsID, mgrID, "admin"}, {ws2, env.user1ID, "owner"}} {
			if _, err := tx.ExecContext(txCtx, `INSERT INTO phg_workspace_members (workspace_id, user_id, tenant_id, role, created_at_ms, updated_at_ms) VALUES (?, ?, ?, ?, 1, 1)`, m[0], m[1], env.tenantID, m[2]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("seed second workspace: %v", err)
	}
	newCalendarProject(t, env, env.ownerRC, ws2, "SHOPS", shared.ID)
	mgrRC := reqctx.RequestContext{RequestID: "req_mgr", TenantID: env.tenantID, ActorID: mgrID, PrincipalType: reqctx.PrincipalUserJWT}
	five := uint8(62)
	_, err = env.svc.UpdateCalendar(env.ctx, mgrRC, env.wsID, UpdateCalendarCmd{CalendarID: shared.ID, WorkweekMask: &five})
	ae := requireAppErr(t, err, http.StatusForbidden, "CALENDAR_SHARED_OUTSIDE_SCOPE")
	if ae.Details["reason"] != "shared_outside_scope" {
		t.Fatalf("expected details.reason=shared_outside_scope: %+v", ae.Details)
	}
	// The in-use refusal hides projects in workspaces the actor cannot see.
	ae = requireAppErr(t, env.svc.DeleteCalendar(env.ctx, mgrRC, env.wsID, shared.ID), http.StatusConflict, "CALENDAR_BOUND_TO_PROJECTS")
	if refs := ae.Details["projects"].([]CalendarProjectRef); len(refs) != 2 || ae.Details["hiddenProjectCount"] != 1 {
		t.Fatalf("expected 2 visible + 1 hidden project: %+v", ae.Details)
	}
}

func TestCalendarTenantIsolation(t *testing.T) {
	env := setupProjectTestEnv(t)
	custom, err := env.svc.CreateCalendar(env.ctx, env.ownerRC, env.wsID, CreateCalendarCmd{Name: "租户A专用", WorkweekMask: 126})
	if err != nil {
		t.Fatalf("create calendar: %v", err)
	}
	var wsB string
	if err := env.bundle.QueryRowContext(env.ctx, `SELECT workspace_id FROM phg_workspace_members WHERE user_id = ?`, env.otherRC.ActorID).Scan(&wsB); err != nil {
		t.Fatalf("lookup tenant B workspace: %v", err)
	}

	if _, err := env.svc.ListWorkspaceCalendars(env.ctx, env.otherRC, env.wsID); err == nil {
		t.Fatal("tenant B must not list tenant A's workspace calendars")
	}
	cals, err := env.svc.ListWorkspaceCalendars(env.ctx, env.otherRC, wsB)
	if err != nil {
		t.Fatalf("tenant B list: %v", err)
	}
	for _, c := range cals {
		if c.ID == custom.ID {
			t.Fatal("tenant A calendar leaked into tenant B's list")
		}
	}
	nm := "篡改"
	_, err = env.svc.UpdateCalendar(env.ctx, env.otherRC, wsB, UpdateCalendarCmd{CalendarID: custom.ID, Name: &nm})
	requireAppErr(t, err, http.StatusNotFound, "CALENDAR_NOT_FOUND")
	requireAppErr(t, env.svc.DeleteCalendar(env.ctx, env.otherRC, wsB, custom.ID), http.StatusNotFound, "CALENDAR_NOT_FOUND")
	_, err = env.svc.CreateCalendar(env.ctx, env.otherRC, wsB, CreateCalendarCmd{Name: "复制A", BaseCalendarID: custom.ID})
	requireAppErr(t, err, http.StatusNotFound, "CALENDAR_NOT_FOUND")

	prjB, _ := newCalendarProject(t, env, env.otherRC, wsB, "TNTB", "")
	_, err = env.svc.SetProjectCalendar(env.ctx, env.otherRC, prjB.ID, custom.ID)
	requireAppErr(t, err, http.StatusNotFound, "CALENDAR_NOT_FOUND")
	prjA, _ := newCalendarProject(t, env, env.ownerRC, env.wsID, "TNTA", custom.ID)
	_, err = env.svc.UpsertProjectCalendarOverride(env.ctx, env.otherRC, prjA.ID, cpm.OverrideRule{Date: "2026-06-06", Mode: "off"})
	requireAppErr(t, err, http.StatusNotFound, "PROJECT_NOT_FOUND")
	if c := getCalendar(t, env, custom.ID); c.Name != "租户A专用" || c.OverrideCount != 0 {
		t.Fatalf("tenant A calendar was modified: %+v", c)
	}
}
