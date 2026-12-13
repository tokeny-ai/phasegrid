package agile

import (
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
)

const (
	StatusPlanning = "planning"
	StatusActive   = "active"
	StatusClosed   = "closed"

	UnfinishedActionBacklog    = "backlog"
	UnfinishedActionNextSprint = "next_sprint"

	BugSeverityNone     = ""
	BugSeverityBlocker  = "blocker"
	BugSeverityCritical = "critical"
	BugSeverityMajor    = "major"
	BugSeverityMinor    = "minor"

	MaxStoryPoints    = 200
	MaxCapacityPoints = 10000
	MaxSprintNameLen  = 120
	MaxSprintGoalLen  = 2000
	MaxSprintDays     = 180
	MaxBugReproLen    = 4000
	MaxBugVersionLen  = 64

	CodeInvalidInput = "PHG_AGILE_INVALID_INPUT"
	CodeNotFound     = "PHG_AGILE_NOT_FOUND"
	CodeConflict     = "PHG_AGILE_CONFLICT"
)

// SprintDTO represents a sprint together with its point and task completion rollups.
type SprintDTO struct {
	ID              string `json:"id"`
	WorkspaceID     string `json:"workspaceId"`
	ProjectID       string `json:"projectId"`
	Name            string `json:"name"`
	Goal            string `json:"goal"`
	StartDate       string `json:"startDate"`
	EndDate         string `json:"endDate"`
	Status          string `json:"status"`
	CapacityPoints  int    `json:"capacityPoints"`
	StartedAtMs     int64  `json:"startedAtMs"`
	ClosedAtMs      int64  `json:"closedAtMs"`
	CreatedBy       string `json:"createdBy"`
	CreatedAtMs     int64  `json:"createdAtMs"`
	UpdatedAtMs     int64  `json:"updatedAtMs"`
	TotalPoints     int    `json:"totalPoints"`
	CompletedPoints int    `json:"completedPoints"`
	RemainingPoints int    `json:"remainingPoints"`
	TotalTasks      int    `json:"totalTasks"`
	CompletedTasks  int    `json:"completedTasks"`
	RemainingTasks  int    `json:"remainingTasks"`
}

// SprintItemDTO joins phg_sprint_items with live phg_tasks and assignee display metadata.
type SprintItemDTO struct {
	SprintID        string `json:"sprintId"`
	TaskID          string `json:"taskId"`
	Title           string `json:"title"`
	Status          string `json:"status"`
	Priority        string `json:"priority"`
	ItemType        string `json:"itemType"`
	AssigneeID      string `json:"assigneeId"`
	AssigneeName    string `json:"assigneeName,omitempty"`
	AssigneeColor   string `json:"assigneeColor,omitempty"`
	ProgressPct     int    `json:"progressPct"`
	StartSlot       int    `json:"startSlot"`
	EndSlot         int    `json:"endSlot"`
	StoryPoints     int    `json:"storyPoints"`
	BugSeverity     string `json:"bugSeverity"`
	BugReproSteps   string `json:"bugReproSteps"`
	BugFoundVersion string `json:"bugFoundVersion"`
	AddedAtMs       int64  `json:"addedAtMs"`
}

// SprintBoardDTO is the unified payload for Sprint Planning and Sprint Kanban views.
type SprintBoardDTO struct {
	ProjectID        string                     `json:"projectId"`
	SelectedSprintID string                     `json:"selectedSprintId"`
	ActiveSprintID   string                     `json:"activeSprintId"`
	Sprints          []SprintDTO                `json:"sprints"`
	SprintItems      map[string][]SprintItemDTO `json:"sprintItems"`
	SelectedItems    []SprintItemDTO            `json:"selectedItems"`
	Backlog          []SprintItemDTO            `json:"backlog"`
}

// CloseSprintResult summarizes the closed sprint and any unfinished items rolled over.
type CloseSprintResult struct {
	Sprint           SprintDTO `json:"sprint"`
	UnfinishedAction string    `json:"unfinishedAction"`
	NextSprintID     string    `json:"nextSprintId,omitempty"`
	MovedTaskIDs     []string  `json:"movedTaskIds"`
	MovedCount       int       `json:"movedCount"`
}

// BurndownPointDTO is a single day on the ideal vs. actual sprint burndown chart.
type BurndownPointDTO struct {
	Date            string  `json:"date"`
	IdealPoints     float64 `json:"idealPoints"`
	IdealTasks      float64 `json:"idealTasks"`
	ActualPoints    *int    `json:"actualPoints,omitempty"`
	ActualTasks     *int    `json:"actualTasks,omitempty"`
	TotalPoints     *int    `json:"totalPoints,omitempty"`
	CompletedPoints *int    `json:"completedPoints,omitempty"`
	TotalTasks      *int    `json:"totalTasks,omitempty"`
	CompletedTasks  *int    `json:"completedTasks,omitempty"`
	IsToday         bool    `json:"isToday,omitempty"`
	IsLive          bool    `json:"isLive,omitempty"`
}

// BurndownDTO holds ideal and actual burndown curves for one sprint.
type BurndownDTO struct {
	Sprint        SprintDTO          `json:"sprint"`
	Today         string             `json:"today"`
	InitialPoints int                `json:"initialPoints"`
	InitialTasks  int                `json:"initialTasks"`
	CurrentPoints int                `json:"currentPoints"`
	CurrentTasks  int                `json:"currentTasks"`
	Series        []BurndownPointDTO `json:"series"`
}

// VelocitySprintDTO summarizes one sprint bar on the team velocity chart.
type VelocitySprintDTO struct {
	SprintID        string `json:"sprintId"`
	Name            string `json:"name"`
	Status          string `json:"status"`
	StartDate       string `json:"startDate"`
	EndDate         string `json:"endDate"`
	CapacityPoints  int    `json:"capacityPoints"`
	CommittedPoints int    `json:"committedPoints"`
	CompletedPoints int    `json:"completedPoints"`
	CommittedTasks  int    `json:"committedTasks"`
	CompletedTasks  int    `json:"completedTasks"`
}

// VelocityDTO aggregates recent closed sprints (plus active sprint if any) and average velocity.
type VelocityDTO struct {
	ProjectID         string              `json:"projectId"`
	Sprints           []VelocitySprintDTO `json:"sprints"`
	AveragePoints     float64             `json:"averagePoints"`
	AverageTasks      float64             `json:"averageTasks"`
	ClosedSprintCount int                 `json:"closedSprintCount"`
}

// TaskAgileMetaDTO is returned and updated by the Task Detail agile/bug metadata endpoint.
type TaskAgileMetaDTO struct {
	ProjectID         string      `json:"projectId"`
	TaskID            string      `json:"taskId"`
	ItemType          string      `json:"itemType"`
	IsSummary         bool        `json:"isSummary"`
	SprintID          string      `json:"sprintId"`
	SprintName        string      `json:"sprintName,omitempty"`
	SprintStatus      string      `json:"sprintStatus,omitempty"`
	CanReassignSprint bool        `json:"canReassignSprint"`
	StoryPoints       int         `json:"storyPoints"`
	BugSeverity       string      `json:"bugSeverity"`
	BugReproSteps     string      `json:"bugReproSteps"`
	BugFoundVersion   string      `json:"bugFoundVersion"`
	AvailableSprints  []SprintDTO `json:"availableSprints"`
}

// CreateSprintCmd creates a new sprint in planning status.
type CreateSprintCmd struct {
	Name           string `json:"name"`
	Goal           string `json:"goal"`
	StartDate      string `json:"startDate"`
	EndDate        string `json:"endDate"`
	CapacityPoints int    `json:"capacityPoints"`
}

// UpdateSprintCmd partially updates a planning or active sprint.
type UpdateSprintCmd struct {
	Name           *string `json:"name"`
	Goal           *string `json:"goal"`
	StartDate      *string `json:"startDate"`
	EndDate        *string `json:"endDate"`
	CapacityPoints *int    `json:"capacityPoints"`
}

// CloseSprintCmd closes an active sprint and specifies how unfinished items roll over.
type CloseSprintCmd struct {
	UnfinishedAction string `json:"unfinishedAction"` // "backlog" | "next_sprint"
	NextSprintID     string `json:"nextSprintId"`
}

// ReopenSprintCmd reopens a closed sprint back to active status.
type ReopenSprintCmd struct {
	RestoreRollover bool `json:"restoreRollover"`
}

// ReopenSprintResult returns the reopened sprint and count of rolled-over tasks restored to it.
type ReopenSprintResult struct {
	Sprint        SprintDTO `json:"sprint"`
	RestoredCount int       `json:"restoredCount"`
}

// UpsertSprintItemCmd adds a task to a sprint or updates its story points and bug metadata.
type UpsertSprintItemCmd struct {
	StoryPoints     *int    `json:"storyPoints"`
	BugSeverity     *string `json:"bugSeverity"`
	BugReproSteps   *string `json:"bugReproSteps"`
	BugFoundVersion *string `json:"bugFoundVersion"`
}

// UpdateTaskAgileMetaCmd updates a task's sprint assignment, story points, and bug metadata.
type UpdateTaskAgileMetaCmd struct {
	SprintID        *string `json:"sprintId"`
	StoryPoints     *int    `json:"storyPoints"`
	BugSeverity     *string `json:"bugSeverity"`
	BugReproSteps   *string `json:"bugReproSteps"`
	BugFoundVersion *string `json:"bugFoundVersion"`
}

type itemMeta struct {
	StoryPoints     int
	BugSeverity     string
	BugReproSteps   string
	BugFoundVersion string
}

type sprintStats struct {
	TotalPoints     int
	CompletedPoints int
	RemainingPoints int
	TotalTasks      int
	CompletedTasks  int
	RemainingTasks  int
}

// currentDateCST returns YYYY-MM-DD in Asia/Shanghai (UTC+8), matching project and timesheet conventions.
func currentDateCST(nowMs int64) string {
	return time.UnixMilli(nowMs).UTC().Add(8 * time.Hour).Format("2006-01-02")
}

func parseISODate(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_DATE", "日期格式无效，须为 YYYY-MM-DD")
	}
	return t, nil
}

func validateDateRange(startStr, endStr string) (string, string, error) {
	st, err := parseISODate(startStr)
	if err != nil {
		return "", "", errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_START_DATE", "开始日期格式无效，须为 YYYY-MM-DD")
	}
	et, err := parseISODate(endStr)
	if err != nil {
		return "", "", errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_END_DATE", "结束日期格式无效，须为 YYYY-MM-DD")
	}
	if et.Before(st) {
		return "", "", errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_DATE_RANGE", "结束日期不能早于开始日期")
	}
	days := int(et.Sub(st).Hours()/24) + 1
	if days > MaxSprintDays {
		return "", "", errs.New(CodeInvalidInput, http.StatusBadRequest, "SPRINT_DURATION_TOO_LONG", fmt.Sprintf("单个迭代跨度不能超过 %d 天", MaxSprintDays))
	}
	return st.Format("2006-01-02"), et.Format("2006-01-02"), nil
}

func validateSprintName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	if n < 1 || n > MaxSprintNameLen {
		return "", errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_SPRINT_NAME", fmt.Sprintf("迭代名称长度须在 1~%d 字之间", MaxSprintNameLen))
	}
	return name, nil
}

func validateSprintGoal(raw string) (string, error) {
	goal := strings.TrimSpace(raw)
	if utf8.RuneCountInString(goal) > MaxSprintGoalLen {
		return "", errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_SPRINT_GOAL", fmt.Sprintf("迭代目标不能超过 %d 字", MaxSprintGoalLen))
	}
	return goal, nil
}

func validateCapacity(capPts int) error {
	if capPts < 0 || capPts > MaxCapacityPoints {
		return errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_CAPACITY", fmt.Sprintf("迭代容量须在 0~%d 之间", MaxCapacityPoints))
	}
	return nil
}

func validateStoryPoints(pts int) error {
	if pts < 0 || pts > MaxStoryPoints {
		return errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_STORY_POINTS", fmt.Sprintf("故事点须在 0~%d 之间", MaxStoryPoints))
	}
	return nil
}

func validateBugSeverity(raw string) (string, error) {
	sev := strings.TrimSpace(strings.ToLower(raw))
	switch sev {
	case BugSeverityNone, BugSeverityBlocker, BugSeverityCritical, BugSeverityMajor, BugSeverityMinor:
		return sev, nil
	default:
		return "", errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_BUG_SEVERITY", "缺陷严重程度无效，可选：blocker/critical/major/minor")
	}
}

func validateBugReproSteps(raw string) (string, error) {
	steps := strings.TrimSpace(raw)
	if utf8.RuneCountInString(steps) > MaxBugReproLen {
		return "", errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_BUG_REPRO", fmt.Sprintf("复现步骤不能超过 %d 字", MaxBugReproLen))
	}
	return steps, nil
}

func validateBugFoundVersion(raw string) (string, error) {
	ver := strings.TrimSpace(raw)
	if utf8.RuneCountInString(ver) > MaxBugVersionLen {
		return "", errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_BUG_VERSION", fmt.Sprintf("发现版本不能超过 %d 字", MaxBugVersionLen))
	}
	return ver, nil
}
