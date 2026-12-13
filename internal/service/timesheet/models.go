// Package timesheet implements daily/weekly time tracking, weekly approval,
// planned-vs-actual variance analytics, and CSV/XLSX export (D09 §4.6).
package timesheet

import (
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
)

// Entry categories allowed in phg_timesheet_entries.
const (
	CategoryProject = "project"
	CategoryMeeting = "meeting"
	CategorySupport = "support"
	CategoryOther   = "other"
)

// Entry and period lifecycle statuses.
const (
	StatusDraft     = "draft"
	StatusSubmitted = "submitted"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
)

// Domain error codes for the timesheet module.
const (
	CodeInvalidInput       = "PHG_TS_INVALID_INPUT"
	CodeDailyLimitExceeded = "PHG_TS_DAILY_LIMIT_EXCEEDED"
	CodePeriodLocked       = "PHG_TS_PERIOD_LOCKED"
	CodeNotFound           = "PHG_TS_NOT_FOUND"
	CodeEmptyWeek          = "PHG_TS_EMPTY_WEEK"
	CodeInvalidState       = "PHG_TS_INVALID_STATE"
)

// MaxDailyMinutes is the hard 24-hour cap per user per calendar day.
const MaxDailyMinutes = 1440

// MaxNoteRunes limits entry notes and review comments.
const MaxNoteRunes = 1000

// MaxTaskSearchRunes limits the week-grid task search keyword.
const MaxTaskSearchRunes = 100

// MaxTaskSearchLimit caps (and defaults) the number of tasks one search returns.
const MaxTaskSearchLimit = 50

// IsValidCategory checks whether c is one of the 4 supported categories.
func IsValidCategory(c string) bool {
	switch c {
	case CategoryProject, CategoryMeeting, CategorySupport, CategoryOther:
		return true
	default:
		return false
	}
}

// CategoryLabelZH returns the Chinese label for a category (used in exports and summaries).
func CategoryLabelZH(c string) string {
	switch c {
	case CategoryProject:
		return "项目任务"
	case CategoryMeeting:
		return "会议"
	case CategorySupport:
		return "技术支持"
	case CategoryOther:
		return "其他"
	default:
		return c
	}
}

// StatusLabelZH returns the Chinese label for a timesheet status.
func StatusLabelZH(st string) string {
	switch st {
	case StatusDraft:
		return "草稿"
	case StatusSubmitted:
		return "待审核"
	case StatusApproved:
		return "已通过"
	case StatusRejected:
		return "已驳回"
	default:
		return st
	}
}

// ComputePlannedHours calculates planned hours per D09 §2.1 & §7:
// if planned_hours_override_tenths != nil, uses float64(overrideTenths) / 10.0;
// else float64(durationHalfDays) * 4.0 * float64(allocationPct) / 100.0 (1 work day = 2 half-days = 8 hours).
func ComputePlannedHours(durationHalfDays, allocationPct int, overrideTenths *int) float64 {
	if overrideTenths != nil {
		if *overrideTenths <= 0 {
			return 0
		}
		return math.Round(float64(*overrideTenths)) / 10.0
	}
	if durationHalfDays <= 0 || allocationPct <= 0 {
		return 0
	}
	return round2(float64(durationHalfDays) * 4.0 * float64(allocationPct) / 100.0)
}

func minutesToHours(minutes int) float64 {
	return round2(float64(minutes) / 60.0)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// ParseWorkDate validates a strict YYYY-MM-DD calendar date.
func ParseWorkDate(raw string) (time.Time, string, error) {
	s := strings.TrimSpace(raw)
	if len(s) != 10 {
		return time.Time{}, "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DATE", "日期格式须为 YYYY-MM-DD")
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DATE", "日期格式不合法，须为 YYYY-MM-DD")
	}
	return t, s, nil
}

// WeekRangeForDate normalizes any YYYY-MM-DD date to its ISO Monday..Sunday bounds.
func WeekRangeForDate(raw string) (weekStart, weekEnd string, days []string, err error) {
	t, _, err := ParseWorkDate(raw)
	if err != nil {
		return "", "", nil, err
	}
	wd := int(t.Weekday()) // Sunday=0, Monday=1, ..., Saturday=6
	offset := (wd + 6) % 7
	mon := t.AddDate(0, 0, -offset)
	days = make([]string, 7)
	for i := 0; i < 7; i++ {
		days[i] = mon.AddDate(0, 0, i).Format("2006-01-02")
	}
	return days[0], days[6], days, nil
}

// CurrentDateCST returns YYYY-MM-DD in Asia/Shanghai (UTC+8), matching project service conventions.
func CurrentDateCST(nowMs int64) string {
	cst := time.UnixMilli(nowMs).UTC().Add(8 * time.Hour)
	return cst.Format("2006-01-02")
}

// DefaultMonthRangeCST returns the first and last calendar date of the current month in UTC+8.
func DefaultMonthRangeCST(nowMs int64) (string, string) {
	cst := time.UnixMilli(nowMs).UTC().Add(8 * time.Hour)
	first := time.Date(cst.Year(), cst.Month(), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1)
	return first.Format("2006-01-02"), last.Format("2006-01-02")
}

// EntryDTO is one logged time entry returned by API endpoints.
type EntryDTO struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspaceId"`
	ProjectID   string  `json:"projectId,omitempty"`
	ProjectCode string  `json:"projectCode,omitempty"`
	ProjectName string  `json:"projectName,omitempty"`
	TaskID      string  `json:"taskId,omitempty"`
	TaskTitle   string  `json:"taskTitle,omitempty"`
	UserID      string  `json:"userId"`
	UserName    string  `json:"userName,omitempty"`
	UserAvatar  string  `json:"userAvatarColor,omitempty"`
	Category    string  `json:"category"`
	WorkDate    string  `json:"workDate"`
	Minutes     int     `json:"minutes"`
	Hours       float64 `json:"hours"`
	Note        string  `json:"note"`
	Status      string  `json:"status"`
	CreatedAtMs int64   `json:"createdAtMs"`
	UpdatedAtMs int64   `json:"updatedAtMs"`
}

// PeriodDTO describes a weekly approval period.
type PeriodDTO struct {
	ID              string     `json:"id"`
	WorkspaceID     string     `json:"workspaceId"`
	UserID          string     `json:"userId"`
	UserName        string     `json:"userName,omitempty"`
	UserAvatarColor string     `json:"userAvatarColor,omitempty"`
	WeekStart       string     `json:"weekStart"`
	WeekEnd         string     `json:"weekEnd"`
	TotalMinutes    int        `json:"totalMinutes"`
	TotalHours      float64    `json:"totalHours"`
	Status          string     `json:"status"`
	ReviewerID      string     `json:"reviewerId,omitempty"`
	ReviewerName    string     `json:"reviewerName,omitempty"`
	ReviewComment   string     `json:"reviewComment,omitempty"`
	SubmittedAtMs   int64      `json:"submittedAtMs"`
	ReviewedAtMs    int64      `json:"reviewedAtMs"`
	CreatedAtMs     int64      `json:"createdAtMs"`
	UpdatedAtMs     int64      `json:"updatedAtMs"`
	Entries         []EntryDTO `json:"entries,omitempty"`
}

// AssignableTaskDTO describes an active workspace leaf task available to populate the weekly grid.
type AssignableTaskDTO struct {
	TaskID             string  `json:"taskId"`
	ProjectID          string  `json:"projectId"`
	ProjectCode        string  `json:"projectCode"`
	ProjectName        string  `json:"projectName"`
	Title              string  `json:"title"`
	Status             string  `json:"status"`
	Priority           string  `json:"priority"`
	AssignedToMe       bool    `json:"assignedToMe"`
	PlannedHours       float64 `json:"plannedHours"`
	LoggedMinutesTotal int     `json:"loggedMinutesTotal"`
}

// WeekTimesheetDTO is the response for GET /workspaces/{workspaceId}/timesheets/week.
type WeekTimesheetDTO struct {
	WorkspaceID   string              `json:"workspaceId"`
	UserID        string              `json:"userId"`
	UserName      string              `json:"userName"`
	WeekStart     string              `json:"weekStart"`
	WeekEnd       string              `json:"weekEnd"`
	Days          []string            `json:"days"`
	Period        *PeriodDTO          `json:"period"`
	Status        string              `json:"status"`
	ReviewComment string              `json:"reviewComment,omitempty"`
	ReviewerName  string              `json:"reviewerName,omitempty"`
	TotalMinutes  int                 `json:"totalMinutes"`
	TotalHours    float64             `json:"totalHours"`
	DailyTotals   map[string]int      `json:"dailyTotals"`
	Editable      bool                `json:"editable"`
	CanReview     bool                `json:"canReview"`
	Entries       []EntryDTO          `json:"entries"`
	Tasks         []AssignableTaskDTO `json:"tasks"`
}

// CreateEntryCmd creates or upserts a daily timesheet entry.
type CreateEntryCmd struct {
	WorkspaceID string
	ProjectID   string
	TaskID      string
	Category    string
	WorkDate    string
	Minutes     int
	Note        string
	// Upsert consolidates matching cell entries (same user/date/category/project/task).
	// When Upsert is true and Minutes == 0, matching entries for that cell are deleted.
	Upsert bool
}

// CreateEntryResult returns the created/updated entry or deletion notice for an upsert-to-zero.
type CreateEntryResult struct {
	Entry   *EntryDTO `json:"entry,omitempty"`
	Created bool      `json:"created"`
	Deleted bool      `json:"deleted,omitempty"`
}

// UpdateEntryCmd updates an existing entry.
type UpdateEntryCmd struct {
	WorkspaceID string
	EntryID     string
	ProjectID   *string
	TaskID      *string
	Category    *string
	WorkDate    *string
	Minutes     *int
	Note        *string
}

// ReviewPeriodCmd approves or rejects a submitted weekly period.
type ReviewPeriodCmd struct {
	WorkspaceID string
	PeriodID    string
	Decision    string // "approved" | "rejected"
	Reason      string
}

// ReopenPeriodCmd reopens an approved weekly period back to draft or rejected.
type ReopenPeriodCmd struct {
	WorkspaceID  string
	PeriodID     string
	Reason       string
	TargetStatus string // "draft" (default) | "rejected"
}

// SummaryQuery configures GET /timesheets/summary and /timesheets/export.
type SummaryQuery struct {
	WorkspaceID string
	From        string
	To          string
	ProjectID   string
	GroupBy     string // "project" | "user" | "task"
}

// SummaryRowDTO is one grouped row in Planned vs Actual statistics.
type SummaryRowDTO struct {
	Key           string  `json:"key"`
	Label         string  `json:"label"`
	SubLabel      string  `json:"subLabel,omitempty"`
	UserID        string  `json:"userId,omitempty"`
	ProjectID     string  `json:"projectId,omitempty"`
	ProjectCode   string  `json:"projectCode,omitempty"`
	TaskID        string  `json:"taskId,omitempty"`
	Category      string  `json:"category,omitempty"`
	PlannedHours  float64 `json:"plannedHours"`
	LoggedMinutes int     `json:"loggedMinutes"`
	LoggedHours   float64 `json:"loggedHours"`
	VarianceHours float64 `json:"varianceHours"`
	Overrun       bool    `json:"overrun"`
	EntryCount    int     `json:"entryCount"`
}

// SummaryReportDTO is the response for GET /workspaces/{workspaceId}/timesheets/summary.
type SummaryReportDTO struct {
	WorkspaceID       string          `json:"workspaceId"`
	From              string          `json:"from"`
	To                string          `json:"to"`
	ProjectID         string          `json:"projectId,omitempty"`
	GroupBy           string          `json:"groupBy"`
	PlannedHours      float64         `json:"plannedHours"`
	LoggedMinutes     int             `json:"loggedMinutes"`
	LoggedHours       float64         `json:"loggedHours"`
	VarianceHours     float64         `json:"varianceHours"`
	Overrun           bool            `json:"overrun"`
	OverrunCount      int             `json:"overrunCount"`
	ProjectMinutes    int             `json:"projectMinutes"`
	NonProjectMinutes int             `json:"nonProjectMinutes"`
	Rows              []SummaryRowDTO `json:"rows"`
}

// TaskTimesheetDTO is the response for GET /projects/{projectId}/tasks/{taskId}/timesheet.
type TaskTimesheetDTO struct {
	ProjectID     string     `json:"projectId"`
	WorkspaceID   string     `json:"workspaceId"`
	TaskID        string     `json:"taskId"`
	TaskTitle     string     `json:"taskTitle"`
	LoggedMinutes int        `json:"loggedMinutes"`
	LoggedHours   float64    `json:"loggedHours"`
	PlannedHours  float64    `json:"plannedHours"`
	VarianceHours float64    `json:"varianceHours"`
	Overrun       bool       `json:"overrun"`
	Entries       []EntryDTO `json:"entries"`
}
