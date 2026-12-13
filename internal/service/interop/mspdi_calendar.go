package interop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// MSPDIImportOptions lets the caller leave the MS Project calendar or baseline out of an import.
// The zero value imports both.
type MSPDIImportOptions struct {
	SkipCalendar bool
	SkipBaseline bool
}

func (o MSPDIImportOptions) hashBytes() []byte {
	return []byte(fmt.Sprintf("calendar=%t;baseline=%t", !o.SkipCalendar, !o.SkipBaseline))
}

// ImportCalendarPreview describes how the MS Project calendar differs from the project's current calendar.
// It is only reported when applying it would change at least one working half-day.
type ImportCalendarPreview struct {
	Name                string `json:"name"`
	WorkweekMask        uint8  `json:"workweekMask"`
	CurrentWorkweekMask uint8  `json:"currentWorkweekMask"`
	ExceptionDayCount   int    `json:"exceptionDayCount"`
	ChangedDayCount     int    `json:"changedDayCount"`
	// Apply reports whether the commit switches the project to the imported calendar.
	Apply bool `json:"apply"`
}

// ImportBaselinePreview describes the MS Project baseline that the commit stores as a new project baseline.
type ImportBaselinePreview struct {
	Name        string `json:"name"`
	TaskCount   int    `json:"taskCount"`
	SetAsActive bool   `json:"setAsActive"`
	Apply       bool   `json:"apply"`
}

type importCalendarPlan struct {
	preview   ImportCalendarPreview
	code      string
	name      string
	mask      uint8
	overrides []cpm.OverrideRule
	compiled  *cpm.BitsetCalendar
}

type importBaselineWindow struct {
	start, end, dur int
	ok              bool
}

type importBaselinePlan struct {
	preview ImportBaselinePreview
	// windows is parallel to importPlan.tasks.
	windows []importBaselineWindow
}

// importedBaselineCapturer is implemented by project.DomainService; it stays outside project.Service so the
// import path does not widen the shared service contract.
type importedBaselineCapturer interface {
	CaptureImportedBaseline(ctx context.Context, rc reqctx.RequestContext, cmd project.CaptureImportedBaselineCmd) (*project.BaselineDTO, error)
}

const (
	mspdiExceptionDaily  = 1
	maxExpandedExceptDay = 4 * cpm.MaxDays
)

var cpmDayZero = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// pickMSPDICalendar returns the project calendar (by CalendarUID), falling back to the first base calendar,
// plus its base calendar when it is a derived one.
func pickMSPDICalendar(doc *mspdiProject) (chosen, base *mspdiCalendar) {
	for i := range doc.Calendars {
		if doc.CalendarUID != 0 && doc.Calendars[i].UID == doc.CalendarUID {
			chosen = &doc.Calendars[i]
			break
		}
	}
	if chosen == nil {
		for i := range doc.Calendars {
			if doc.Calendars[i].IsBaseCalendar == 1 {
				chosen = &doc.Calendars[i]
				break
			}
		}
	}
	if chosen == nil && len(doc.Calendars) > 0 {
		chosen = &doc.Calendars[0]
	}
	if chosen != nil && chosen.IsBaseCalendar == 0 && chosen.BaseCalUID > 0 {
		for i := range doc.Calendars {
			if doc.Calendars[i].UID == chosen.BaseCalUID && &doc.Calendars[i] != chosen {
				base = &doc.Calendars[i]
				break
			}
		}
	}
	return chosen, base
}

// applyMSPDIWeekDays overlays the weekday definitions (DayType 1=Sun..7=Sat) of one calendar onto mask.
func applyMSPDIWeekDays(mask uint8, days []mspdiWeekDay) uint8 {
	for _, wd := range days {
		if wd.DayType < 1 || wd.DayType > 7 {
			continue
		}
		bit := uint8(1) << uint(wd.DayType-1)
		if wd.DayWorking == 1 {
			mask |= bit
		} else {
			mask &^= bit
		}
	}
	return mask
}

// parseClockMinutes parses "HH:MM[:SS]" into minutes after midnight; "24:00" and a "00:00" end mean midnight.
func parseClockMinutes(raw string, isEnd bool) (int, bool) {
	s := strings.TrimSpace(raw)
	if i := strings.IndexByte(s, 'T'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) < 5 || s[2] != ':' {
		return 0, false
	}
	h, errH := strconv.Atoi(s[0:2])
	m, errM := strconv.Atoi(s[3:5])
	if errH != nil || errM != nil || h < 0 || h > 24 || m < 0 || m > 59 {
		return 0, false
	}
	v := h*60 + m
	if isEnd && v == 0 {
		v = 24 * 60
	}
	return v, true
}

// mspdiExceptionMode maps an exception's working times onto PhaseGrid's half-day override modes.
func mspdiExceptionMode(dayWorking int, times []mspdiWorkingTime) string {
	if dayWorking != 1 {
		return cpm.OverrideOff
	}
	if len(times) == 0 {
		return cpm.OverrideWork
	}
	am, pm := false, false
	for _, wt := range times {
		from, okF := parseClockMinutes(wt.FromTime, false)
		to, okT := parseClockMinutes(wt.ToTime, true)
		if !okF || !okT || to <= from {
			continue
		}
		if from < 12*60 {
			am = true
		}
		if to > 12*60 {
			pm = true
		}
	}
	switch {
	case am && pm:
		return cpm.OverrideWork
	case am:
		return cpm.OverrideAMWorkPMOff
	case pm:
		return cpm.OverrideAMOffPMWork
	default:
		return cpm.OverrideOff
	}
}

func parseMSPDIDayIdx(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 10 {
		return 0, false
	}
	t, err := time.Parse("2006-01-02", s[:10])
	if err != nil {
		return 0, false
	}
	return int(t.Sub(cpmDayZero).Hours() / 24), true
}

// maxOverrideLabelRunes mirrors the project calendar service limit on override labels.
const maxOverrideLabelRunes = 32

// cleanOverrideLabel drops control and bidi-override characters (rejected by the calendar service) and truncates
// to the override label limit.
func cleanOverrideLabel(raw string) string {
	s := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == 0x200E || r == 0x200F || r == 0x061C || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, StripInvalidXMLChars(raw))
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxOverrideLabelRunes {
		s = strings.TrimSpace(string([]rune(s)[:maxOverrideLabelRunes]))
	}
	return s
}

type mspdiDayRule struct {
	mode, label string
}

// expandMSPDIExceptions turns daily exceptions into per-day rules. Recurring (weekly/monthly/yearly)
// exceptions and days outside the 2020–2049 scheduling horizon are counted and skipped.
func expandMSPDIExceptions(cals []*mspdiCalendar) (rules map[int]mspdiDayRule, recurring, outOfRange int) {
	rules = make(map[int]mspdiDayRule)
	budget := maxExpandedExceptDay
	add := func(fromRaw, toRaw string, rule mspdiDayRule) {
		from, okF := parseMSPDIDayIdx(fromRaw)
		to, okT := parseMSPDIDayIdx(toRaw)
		if !okF {
			outOfRange++
			return
		}
		if !okT || to < from {
			to = from
		}
		if to < 0 || from >= cpm.MaxDays {
			outOfRange++
			return
		}
		if from < 0 || to >= cpm.MaxDays {
			outOfRange++
		}
		for d := max(from, 0); d <= min(to, cpm.MaxDays-1) && budget > 0; d++ {
			rules[d] = rule
			budget--
		}
	}
	for _, c := range cals {
		if c == nil {
			continue
		}
		// MSPDI 2003 stores exceptions as WeekDay entries with DayType 0 and a TimePeriod.
		for _, wd := range c.WeekDays {
			if wd.DayType == 0 && wd.TimePeriod != nil {
				add(wd.TimePeriod.FromDate, wd.TimePeriod.ToDate, mspdiDayRule{mode: mspdiExceptionMode(wd.DayWorking, wd.WorkingTimes)})
			}
		}
		for _, ex := range c.Exceptions {
			if ex.Type != 0 && ex.Type != mspdiExceptionDaily {
				recurring++
				continue
			}
			add(ex.TimePeriod.FromDate, ex.TimePeriod.ToDate, mspdiDayRule{
				mode:  mspdiExceptionMode(ex.DayWorking, ex.WorkingTimes),
				label: cleanOverrideLabel(ex.Name),
			})
		}
	}
	return rules, recurring, outOfRange
}

// planMSPDICalendar merges the MS Project working week and exceptions over the project's current calendar.
// It returns nil when the result would not change any working half-day.
func planMSPDICalendar(doc *mspdiProject, current *cpm.BitsetCalendar, apply bool) (*importCalendarPlan, []string) {
	if current == nil || len(doc.Calendars) == 0 {
		return nil, nil
	}
	chosen, base := pickMSPDICalendar(doc)
	if chosen == nil {
		return nil, nil
	}
	var warnings []string

	mask := current.WorkweekMask
	if base != nil {
		mask = applyMSPDIWeekDays(mask, base.WeekDays)
	}
	mask = applyMSPDIWeekDays(mask, chosen.WeekDays)

	imported, recurring, outOfRange := expandMSPDIExceptions([]*mspdiCalendar{base, chosen})
	if recurring > 0 {
		warnings = append(warnings, fmt.Sprintf("MS Project 日历中有 %d 条按周/月/年重复的例外未导入，请在工作日历中手动补充", recurring))
	}
	if outOfRange > 0 {
		warnings = append(warnings, fmt.Sprintf("MS Project 日历中有 %d 条例外超出 2020–2049 年排期范围或日期无效，超出部分已忽略", outOfRange))
	}

	byDay := make(map[int]cpm.OverrideRule, len(current.Overrides)+len(imported))
	for _, ov := range current.Overrides {
		if d, err := cpm.ParseISODateToDayIdx(ov.Date); err == nil {
			byDay[d] = ov
		}
	}
	for d, r := range imported {
		byDay[d] = cpm.OverrideRule{Date: cpm.FormatDayIdxISODate(d), Mode: r.mode, Label: r.label}
	}
	days := make([]int, 0, len(byDay))
	for d := range byDay {
		days = append(days, d)
	}
	slices.Sort(days)
	overrides := make([]cpm.OverrideRule, len(days))
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "mask=%d\n", mask)
	for i, d := range days {
		overrides[i] = byDay[d]
		_, _ = fmt.Fprintf(h, "%s=%s\n", overrides[i].Date, overrides[i].Mode)
	}
	code := "MSP-" + hex.EncodeToString(h.Sum(nil))[:16]

	calName := cleanOverrideLabel(chosen.Name)
	name := "MS Project 日历"
	if calName != "" {
		name += "（" + calName + "）"
	}
	compiled, err := cpm.CompileCalendar(cpm.CalendarConfig{
		Code:         code,
		Name:         name,
		WorkweekMask: mask,
		Overrides:    overrides,
	})
	if err != nil {
		msg := err.Error()
		if se, ok := err.(*cpm.SolverError); ok {
			msg = se.Message
		}
		return nil, append(warnings, "MS Project 日历无法使用（"+msg+"），已保留当前项目工作日历")
	}

	changed := 0
	for d := range cpm.MaxDays {
		if compiled.IsWorkingSlot(2*d) != current.IsWorkingSlot(2*d) || compiled.IsWorkingSlot(2*d+1) != current.IsWorkingSlot(2*d+1) {
			changed++
		}
	}
	if changed == 0 {
		return nil, warnings
	}
	return &importCalendarPlan{
		preview: ImportCalendarPreview{
			Name:                name,
			WorkweekMask:        mask,
			CurrentWorkweekMask: current.WorkweekMask,
			ExceptionDayCount:   len(imported),
			ChangedDayCount:     changed,
			Apply:               apply,
		},
		code:      code,
		name:      name,
		mask:      mask,
		overrides: overrides,
		compiled:  compiled,
	}, warnings
}

// pickMSPDIBaselineNumber returns the lowest baseline number present on any task (0 = "Baseline"), or -1.
func pickMSPDIBaselineNumber(tasks []mspdiTask) int {
	num := -1
	for _, t := range tasks {
		for _, b := range t.Baselines {
			if b.Start == "" || b.Number < 0 || b.Number > 10 {
				continue
			}
			if num < 0 || b.Number < num {
				num = b.Number
			}
		}
	}
	return num
}

// mspdiBaselineWindow converts one task's baseline entry into a half-day window (end exclusive).
func mspdiBaselineWindow(b mspdiBaseline, minutesPerDay int, cal *cpm.BitsetCalendar) importBaselineWindow {
	start, err := parseFlexibleDateToSlot(b.Start, false)
	if err != nil || start < 0 {
		return importBaselineWindow{}
	}
	dur, durOK := parseISO8601DurationToHalfDays(b.Duration, minutesPerDay)
	end := start
	if !durOK || dur > 0 {
		finish, fErr := parseMSPDIFinishToSlot(b.Finish)
		if fErr != nil || finish < 0 {
			return importBaselineWindow{}
		}
		end = max(finish+1, start)
	}
	if end > cpm.MaxSlots {
		return importBaselineWindow{}
	}
	if !durOK {
		dur = end - start
		if cal != nil {
			dur = cal.WorkingSlotsBetween(start, end)
		}
	}
	return importBaselineWindow{start: start, end: end, dur: dur, ok: true}
}

func mspdiBaselineName(num int) string {
	if num == 0 {
		return "MS Project 基线"
	}
	return fmt.Sprintf("MS Project 基线 %d", num)
}

// planMSPDIBaseline prepares the imported baseline. It returns nil when the project service cannot store
// imported baselines or when the file's baseline already equals the project's active baseline (re-import).
func (s *Service) planMSPDIBaseline(
	ctx context.Context,
	tenantID, projectID string,
	agg *project.RoomAggregateState,
	windows []importBaselineWindow,
	staged []*stagedImportTask,
	num int,
	apply bool,
) *importBaselinePlan {
	if _, ok := s.projectSvc.(importedBaselineCapturer); !ok {
		return nil
	}
	count := 0
	for _, w := range windows {
		if w.ok {
			count++
		}
	}
	if count == 0 {
		return nil
	}
	if active := s.loadActiveBaselineRanges(ctx, tenantID, projectID, agg.Project.ActiveBaselineID); len(active) == count {
		same := true
		for i, w := range windows {
			if !w.ok {
				continue
			}
			ex := staged[i].matchedTask
			if ex == nil || active[ex.ID] != [2]int{w.start, w.end} {
				same = false
				break
			}
		}
		if same {
			return nil
		}
	}
	return &importBaselinePlan{
		preview: ImportBaselinePreview{
			Name:        mspdiBaselineName(num),
			TaskCount:   count,
			SetAsActive: agg.Project.ActiveBaselineID == nil || *agg.Project.ActiveBaselineID == "",
			Apply:       apply,
		},
		windows: windows,
	}
}

// applyImportedCalendar binds the project to a tenant calendar holding the imported working week and
// exceptions. Calendars are shared by projects, so the project's current calendar is never edited in place:
// an identical calendar from an earlier import is reused, otherwise a new one is created.
func (s *Service) applyImportedCalendar(ctx context.Context, rc reqctx.RequestContext, tx db.Tx, workspaceID, projectID string, cp *importCalendarPlan) (*project.ProjectDTO, error) {
	calID := ""
	taken := 0
	if tx != nil {
		rows, err := tx.QueryContext(ctx, `SELECT id, workweek_mask, overrides_json FROM phg_calendars WHERE tenant_id = ? AND code LIKE ?`,
			rc.TenantID, cp.code+"%")
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, ovJSON string
			var mask int
			if err := rows.Scan(&id, &mask, &ovJSON); err != nil {
				_ = rows.Close()
				return nil, err
			}
			taken++
			var ovs []cpm.OverrideRule
			if calID == "" && uint8(mask) == cp.mask && json.Unmarshal([]byte(ovJSON), &ovs) == nil && sameOverrideDays(ovs, cp.overrides) {
				calID = id
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if calID == "" {
		code := cp.code
		if taken > 0 {
			code = fmt.Sprintf("%s-%d", cp.code, taken+1)
		}
		created, err := s.projectSvc.CreateCalendar(ctx, rc, workspaceID, project.CreateCalendarCmd{
			Code:           code,
			Name:           cp.name,
			WorkweekMask:   cp.mask,
			ExtraOverrides: cp.overrides,
		})
		if err != nil {
			return nil, calendarImportErr(err)
		}
		calID = created.ID
	}
	prj, err := s.projectSvc.UpdateProject(ctx, rc, project.UpdateProjectCmd{ProjectID: projectID, CalendarID: &calID})
	if err != nil {
		return nil, calendarImportErr(err)
	}
	return prj, nil
}

func sameOverrideDays(a, b []cpm.OverrideRule) bool {
	if len(a) != len(b) {
		return false
	}
	modes := make(map[string]string, len(a))
	for _, ov := range a {
		modes[ov.Date] = ov.Mode
	}
	for _, ov := range b {
		if m, ok := modes[ov.Date]; !ok || m != ov.Mode {
			return false
		}
	}
	return true
}

// calendarImportErr tells a caller without project management rights how to import the tasks anyway.
func calendarImportErr(err error) error {
	if appErr := errs.AsAppError(err); appErr != nil && appErr.HTTPStatus == http.StatusForbidden {
		return errs.New(appErr.Code, http.StatusForbidden, "CALENDAR_IMPORT_FORBIDDEN",
			"导入工作日历需要项目管理权限，请取消勾选「导入工作日历」后重试").WithCause(err)
	}
	return err
}

// parseMSPDIFinishToSlot maps an MSPDI finish timestamp to the half-day slot it closes: a finish at or before
// 12:00 ends the morning, a later one ends the afternoon. Start parsing (hour >= 12 is afternoon) would move a
// morning finish written as T12:00:00 into the afternoon.
func parseMSPDIFinishToSlot(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if len(s) >= 16 && (s[10] == 'T' || s[10] == ' ') {
		if mins, ok := parseClockMinutes(s[11:], false); ok {
			half := "PM"
			if mins <= 12*60 {
				half = "AM"
			}
			return cpm.ISODateToSlot(strings.ReplaceAll(s[:10], "/", "-"), half)
		}
	}
	return parseFlexibleDateToSlot(s, false)
}

func mspdiConstraintName(ct int) string {
	switch ct {
	case 1:
		return "越晚越好"
	case 3:
		return "必须完成于"
	case 5:
		return "不得晚于…开始"
	case 6:
		return "不得早于…完成"
	case 7:
		return "不得晚于…完成"
	default:
		return fmt.Sprintf("类型 %d", ct)
	}
}
