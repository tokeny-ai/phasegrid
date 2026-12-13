package interop_test

import (
	"strings"
	"testing"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/service/interop"
)

func mustSlot(t *testing.T, date, half string) int {
	t.Helper()
	s, err := cpm.ISODateToSlot(date, half)
	if err != nil {
		t.Fatalf("slot %s %s: %v", date, half, err)
	}
	return s
}

func newEmptyProject(t *testing.T, env *interopTestEnv, code string) *project.ProjectDTO {
	t.Helper()
	prj, err := env.prjSvc.CreateProject(env.ctx, env.rc, project.CreateProjectCmd{
		WorkspaceID:     env.wsID,
		Code:            code,
		Name:            "MS Project 导入 " + code,
		AnchorStartDate: "2026-03-02",
	})
	if err != nil {
		t.Fatalf("create project %s: %v", code, err)
	}
	return prj
}

func tasksByTitle(t *testing.T, env *interopTestEnv, projectID string) map[string]project.Task {
	t.Helper()
	agg, err := env.prjSvc.LoadRoomAggregate(env.ctx, env.rc.TenantID, projectID)
	if err != nil {
		t.Fatalf("load aggregate: %v", err)
	}
	out := make(map[string]project.Task, len(agg.Tasks))
	for _, tk := range agg.Tasks {
		out[tk.Title] = tk
	}
	return out
}

// activeBaselineByTitle returns the active baseline windows keyed by task title.
func activeBaselineByTitle(t *testing.T, env *interopTestEnv, projectID string) map[string][2]int {
	t.Helper()
	prj, err := env.prjSvc.GetProject(env.ctx, env.rc, projectID)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	if prj.ActiveBaselineID == nil || *prj.ActiveBaselineID == "" {
		return nil
	}
	var snap string
	if err := env.dbBundle.QueryRowContext(env.ctx, `SELECT snapshot_json FROM phg_baselines WHERE id = ?`, *prj.ActiveBaselineID).Scan(&snap); err != nil {
		t.Fatalf("load baseline snapshot: %v", err)
	}
	titles := make(map[string]string)
	for title, tk := range tasksByTitle(t, env, projectID) {
		titles[tk.ID] = title
	}
	out := make(map[string][2]int)
	for id, r := range project.ParseBaselineTaskRanges(snap) {
		out[titles[id]] = r
	}
	return out
}

// An actual finish in the morning is exported as T12:00:00; the import must read it back as the same
// half-day instead of the afternoon.
func TestMSPDIRoundTripKeepsActualFinish(t *testing.T) {
	env := newInteropTestEnv(t)
	src := newEmptyProject(t, env, "ACT-SRC")
	dur := 2
	pct := 100
	start := mustSlot(t, "2026-03-02", "AM")
	ends := map[string]int{
		"上午完工任务": mustSlot(t, "2026-03-03", "AM"),
		"下午完工任务": mustSlot(t, "2026-03-04", "PM"),
	}
	for title, end := range ends {
		end := end
		if _, err := env.prjSvc.CreateTask(env.ctx, env.rc, project.CreateTaskCmd{
			ProjectID:        src.ID,
			Title:            title,
			Status:           project.StatusDone,
			DurationHalfDays: &dur,
			ProgressPct:      &pct,
			ActualStartSlot:  &start,
			ActualEndSlot:    &end,
		}); err != nil {
			t.Fatalf("create %s: %v", title, err)
		}
	}
	xmlBytes, _, err := env.interopSvc.ExportMSPDI(env.ctx, env.rc, src.ID, "owner")
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := newEmptyProject(t, env, "ACT-DST")
	commitMSPDI(t, env, dst.ID, xmlBytes)
	got := tasksByTitle(t, env, dst.ID)
	for title, want := range ends {
		tk, ok := got[title]
		if !ok || tk.ActualEndSlot == nil {
			t.Fatalf("task %s missing or without actual finish: %+v", title, tk)
		}
		if *tk.ActualEndSlot != want {
			t.Fatalf("%s: actual finish slot = %d, want %d", title, *tk.ActualEndSlot, want)
		}
	}
}

// Only Must Start On (2) and Start No Earlier Than (4) pin a start; finish and "no later than" constraints are
// scheduled as soon as possible from the task's Start and reported as warnings.
func TestMSPDIConstraintTypeMapping(t *testing.T) {
	env := newInteropTestEnv(t)
	prj := newEmptyProject(t, env, "CONS-PRJ")
	xmlBytes := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Project xmlns="http://schemas.microsoft.com/project">
  <MinutesPerDay>480</MinutesPerDay>
  <Tasks>
    <Task><UID>0</UID><ID>0</ID><Name>Root</Name><OutlineLevel>0</OutlineLevel><Summary>1</Summary></Task>
    <Task><UID>1</UID><ID>1</ID><Name>必须开始</Name><OutlineLevel>1</OutlineLevel><Duration>PT8H0M0S</Duration><Start>2026-03-10T08:00:00</Start><ConstraintType>2</ConstraintType><ConstraintDate>2026-03-10T08:00:00</ConstraintDate></Task>
    <Task><UID>2</UID><ID>2</ID><Name>不早于开始</Name><OutlineLevel>1</OutlineLevel><Duration>PT8H0M0S</Duration><Start>2026-03-11T13:00:00</Start><ConstraintType>4</ConstraintType><ConstraintDate>2026-03-11T13:00:00</ConstraintDate></Task>
    <Task><UID>3</UID><ID>3</ID><Name>不晚于完成</Name><OutlineLevel>1</OutlineLevel><Duration>PT8H0M0S</Duration><Start>2026-03-05T08:00:00</Start><ConstraintType>7</ConstraintType><ConstraintDate>2026-03-20T17:00:00</ConstraintDate></Task>
    <Task><UID>4</UID><ID>4</ID><Name>必须完成</Name><OutlineLevel>1</OutlineLevel><Duration>PT8H0M0S</Duration><Start>2026-03-06T08:00:00</Start><ConstraintType>3</ConstraintType><ConstraintDate>2026-03-25T17:00:00</ConstraintDate></Task>
    <Task><UID>5</UID><ID>5</ID><Name>不晚于开始</Name><OutlineLevel>1</OutlineLevel><Duration>PT8H0M0S</Duration><Start>2026-03-09T08:00:00</Start><ConstraintType>5</ConstraintType><ConstraintDate>2026-03-27T08:00:00</ConstraintDate></Task>
  </Tasks>
</Project>`)

	dry, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, prj.ID, xmlBytes, true, "", interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	joined := strings.Join(dry.Warnings, "\n")
	for _, name := range []string{"必须完成于", "不得晚于…完成", "不得晚于…开始"} {
		if !strings.Contains(joined, name) {
			t.Fatalf("expected a warning for constraint %q, got %q", name, joined)
		}
	}

	commitMSPDI(t, env, prj.ID, xmlBytes)
	got := tasksByTitle(t, env, prj.ID)
	want := map[string]int{
		"必须开始":  mustSlot(t, "2026-03-10", "AM"),
		"不早于开始": mustSlot(t, "2026-03-11", "PM"),
		"不晚于完成": mustSlot(t, "2026-03-05", "AM"),
		"必须完成":  mustSlot(t, "2026-03-06", "AM"),
		"不晚于开始": mustSlot(t, "2026-03-09", "AM"),
	}
	for title, slot := range want {
		if got[title].ConstraintStartSlot != slot {
			t.Fatalf("%s: constraint start = %d, want %d", title, got[title].ConstraintStartSlot, slot)
		}
	}
}

const calendarMSPDI = `<?xml version="1.0" encoding="UTF-8"?>
<Project xmlns="http://schemas.microsoft.com/project">
  <MinutesPerDay>480</MinutesPerDay>
  <CalendarUID>1</CalendarUID>
  <Calendars>
    <Calendar>
      <UID>1</UID><Name>六天工作制</Name><IsBaseCalendar>1</IsBaseCalendar>
      <WeekDays>
        <WeekDay><DayType>1</DayType><DayWorking>0</DayWorking></WeekDay>
        <WeekDay><DayType>2</DayType><DayWorking>1</DayWorking></WeekDay>
        <WeekDay><DayType>3</DayType><DayWorking>1</DayWorking></WeekDay>
        <WeekDay><DayType>4</DayType><DayWorking>1</DayWorking></WeekDay>
        <WeekDay><DayType>5</DayType><DayWorking>1</DayWorking></WeekDay>
        <WeekDay><DayType>6</DayType><DayWorking>1</DayWorking></WeekDay>
        <WeekDay><DayType>7</DayType><DayWorking>1</DayWorking></WeekDay>
      </WeekDays>
      <Exceptions>
        <Exception><EnteredByOccurrences>0</EnteredByOccurrences><TimePeriod><FromDate>2026-03-04T00:00:00</FromDate><ToDate>2026-03-04T23:59:00</ToDate></TimePeriod><Type>1</Type><Name>设备检修</Name><DayWorking>0</DayWorking></Exception>
        <Exception><EnteredByOccurrences>0</EnteredByOccurrences><TimePeriod><FromDate>2026-03-05T00:00:00</FromDate><ToDate>2026-03-05T23:59:00</ToDate></TimePeriod><Type>1</Type><Name>半天</Name><DayWorking>1</DayWorking><WorkingTimes><WorkingTime><FromTime>08:00:00</FromTime><ToTime>12:00:00</ToTime></WorkingTime></WorkingTimes></Exception>
        <Exception><EnteredByOccurrences>1</EnteredByOccurrences><TimePeriod><FromDate>2026-06-01T00:00:00</FromDate><ToDate>2030-06-01T23:59:00</ToDate></TimePeriod><Type>2</Type><Name>年度庆典</Name><DayWorking>0</DayWorking></Exception>
      </Exceptions>
    </Calendar>
  </Calendars>
  <Tasks>
    <Task><UID>0</UID><ID>0</ID><Name>Root</Name><OutlineLevel>0</OutlineLevel><Summary>1</Summary></Task>
    <Task><UID>1</UID><ID>1</ID><Name>排期任务</Name><OutlineLevel>1</OutlineLevel><Duration>PT32H0M0S</Duration><Start>2026-03-02T08:00:00</Start></Task>
  </Tasks>
</Project>`

// The MS Project working week and daily exceptions become the project's calendar (shown in the preview and
// switchable off); recurring exceptions are reported instead of being expanded into whole years off.
func TestMSPDIImportsCalendarExceptions(t *testing.T) {
	env := newInteropTestEnv(t)
	prj := newEmptyProject(t, env, "CAL-PRJ")
	xmlBytes := []byte(calendarMSPDI)

	dry, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, prj.ID, xmlBytes, true, "", interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if dry.Calendar == nil || !dry.Calendar.Apply || dry.Calendar.WorkweekMask != 126 || dry.Calendar.ExceptionDayCount != 2 {
		t.Fatalf("unexpected calendar preview: %+v", dry.Calendar)
	}
	if !strings.Contains(strings.Join(dry.Warnings, "\n"), "重复的例外") {
		t.Fatalf("expected a warning for the recurring exception, got %v", dry.Warnings)
	}
	drySkip, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, prj.ID, xmlBytes, true, "", interop.MSPDIImportOptions{SkipCalendar: true})
	if err != nil {
		t.Fatalf("dry run without calendar: %v", err)
	}
	if drySkip.Calendar == nil || drySkip.Calendar.Apply || drySkip.ParamsHash == dry.ParamsHash {
		t.Fatalf("skipping the calendar must keep the preview, not apply it, and change the params hash: %+v", drySkip.Calendar)
	}

	commitMSPDI(t, env, prj.ID, xmlBytes)
	got, err := env.prjSvc.GetProject(env.ctx, env.rc, prj.ID)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	if got.CalendarID == prj.CalendarID {
		t.Fatalf("project calendar was not switched")
	}
	cals, err := env.prjSvc.ListCalendars(env.ctx, env.rc)
	if err != nil {
		t.Fatalf("list calendars: %v", err)
	}
	var bound *project.CalendarDTO
	for i := range cals {
		if cals[i].ID == got.CalendarID {
			bound = &cals[i]
		}
	}
	if bound == nil || bound.WorkweekMask != 126 {
		t.Fatalf("bound calendar missing or wrong working week: %+v", bound)
	}
	modes := make(map[string]string)
	for _, ov := range bound.Overrides {
		modes[ov.Date] = ov.Mode
	}
	if modes["2026-03-04"] != cpm.OverrideOff || modes["2026-03-05"] != cpm.OverrideAMWorkPMOff {
		t.Fatalf("imported exceptions missing: 03-04=%q 03-05=%q", modes["2026-03-04"], modes["2026-03-05"])
	}
	if modes["2026-06-01"] != "" {
		t.Fatalf("recurring exception must not be expanded, got %q", modes["2026-06-01"])
	}
	// 8 half-days from Mon 03-02: Mon, Tue, (Wed off), Thu AM, Fri, Sat AM -> ends before Sat PM.
	if end := tasksByTitle(t, env, prj.ID)["排期任务"].EndSlot; end != mustSlot(t, "2026-03-07", "PM") {
		t.Fatalf("task end slot = %d, want %d (scheduled on the imported calendar)", end, mustSlot(t, "2026-03-07", "PM"))
	}

	again, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, prj.ID, xmlBytes, true, "", interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("re-import dry run: %v", err)
	}
	if again.Calendar != nil {
		t.Fatalf("re-importing the same calendar must report no calendar change, got %+v", again.Calendar)
	}

	// One task stays under the confirm threshold, so no token is needed.
	other := newEmptyProject(t, env, "CAL-SKIP")
	if _, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, other.ID, xmlBytes, false, "", interop.MSPDIImportOptions{SkipCalendar: true}); err != nil {
		t.Fatalf("import without calendar: %v", err)
	}
	otherNow, err := env.prjSvc.GetProject(env.ctx, env.rc, other.ID)
	if err != nil {
		t.Fatalf("get other: %v", err)
	}
	if otherNow.CalendarID != other.CalendarID {
		t.Fatalf("calendar switched although the import left it out")
	}
}

// The MS Project baseline is stored as a new project baseline with the file's windows, not the freshly
// computed schedule; re-importing the same file does not pile up duplicates.
func TestMSPDIImportsBaseline(t *testing.T) {
	env := newInteropTestEnv(t)
	src := seedRichProject(t, env, "BSL-SRC")
	// Move the schedule after the baseline was taken so baseline and plan differ.
	srcTasks := tasksByTitle(t, env, src.ID)
	shifted := mustSlot(t, "2026-03-09", "AM")
	if _, err := env.prjSvc.UpdateTask(env.ctx, env.rc, project.UpdateTaskCmd{
		ProjectID:           src.ID,
		TaskID:              srcTasks["=CMD|' /C calc'!A0"].ID,
		ConstraintStartSlot: &shifted,
	}); err != nil {
		t.Fatalf("shift task: %v", err)
	}
	want := activeBaselineByTitle(t, env, src.ID)
	xmlBytes, _, err := env.interopSvc.ExportMSPDI(env.ctx, env.rc, src.ID, "owner")
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := newEmptyProject(t, env, "BSL-DST")
	dry, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, dst.ID, xmlBytes, true, "", interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if dry.Baseline == nil || !dry.Baseline.Apply || !dry.Baseline.SetAsActive || dry.Baseline.TaskCount != len(want) {
		t.Fatalf("unexpected baseline preview: %+v (want %d tasks)", dry.Baseline, len(want))
	}
	commitMSPDI(t, env, dst.ID, xmlBytes)

	bsls, err := env.prjSvc.ListBaselines(env.ctx, env.rc, dst.ID)
	if err != nil {
		t.Fatalf("list baselines: %v", err)
	}
	if len(bsls) != 1 || bsls[0].Name != "MS Project 基线" {
		t.Fatalf("expected one imported baseline, got %+v", bsls)
	}
	got := activeBaselineByTitle(t, env, dst.ID)
	if len(got) != len(want) {
		t.Fatalf("baseline task count = %d, want %d", len(got), len(want))
	}
	for title, r := range want {
		if got[title] != r {
			t.Fatalf("baseline window of %s = %v, want %v", title, got[title], r)
		}
	}
	if dstTasks := tasksByTitle(t, env, dst.ID); dstTasks["=CMD|' /C calc'!A0"].StartSlot == want["=CMD|' /C calc'!A0"][0] {
		t.Fatalf("test setup: imported schedule should differ from the baseline")
	}

	again, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, dst.ID, xmlBytes, true, "", interop.MSPDIImportOptions{})
	if err != nil {
		t.Fatalf("re-import dry run: %v", err)
	}
	if again.Baseline != nil {
		t.Fatalf("re-importing the same baseline must not plan another one, got %+v", again.Baseline)
	}

	skip := newEmptyProject(t, env, "BSL-SKIP")
	drySkip, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, skip.ID, xmlBytes, true, "", interop.MSPDIImportOptions{SkipBaseline: true})
	if err != nil {
		t.Fatalf("dry run without baseline: %v", err)
	}
	tok, _, err := env.authSvc.MintConfirmToken(env.ctx, env.rc, "project.import_mspdi", skip.ID, drySkip.ParamsHash)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if _, err := env.interopSvc.ImportMSPDI(env.ctx, env.rc, skip.ID, xmlBytes, false, tok, interop.MSPDIImportOptions{SkipBaseline: true}); err != nil {
		t.Fatalf("import without baseline: %v", err)
	}
	if bsls, err := env.prjSvc.ListBaselines(env.ctx, env.rc, skip.ID); err != nil || len(bsls) != 0 {
		t.Fatalf("baseline imported although left out: %+v err=%v", bsls, err)
	}
}
