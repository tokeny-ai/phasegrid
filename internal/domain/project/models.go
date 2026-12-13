package project

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
)

// Project 5-state lifecycle enums (D02 §3.3).
const (
	ProjectPlanning  = "planning"
	ProjectActive    = "active"
	ProjectOnHold    = "on_hold"
	ProjectCompleted = "completed"
	ProjectArchived  = "archived"
)

// Task 7-state agile workflow enums — strictly double-'l' "cancelled" (PHG-DOC-03 §4.2 & D02 §3.4).
const (
	StatusBacklog    = "backlog"
	StatusTodo       = "todo"
	StatusInProgress = "in_progress"
	StatusBlocked    = "blocked"
	StatusInReview   = "in_review"
	StatusDone       = "done"
	StatusCancelled  = "cancelled"
)

// Task priority enums (PHG-DOC-03 §4.2 & D02 §4.1).
const (
	PriorityLow    = "low"
	PriorityMedium = "medium"
	PriorityHigh   = "high"
	PriorityUrgent = "urgent"
)

// Task item types (D09 §2.1 shared field). "task" is the default and snapshot code 0.
const (
	ItemTypeTask        = "task"
	ItemTypeRequirement = "requirement"
	ItemTypeBug         = "bug"
	ItemTypeSubtask     = "subtask"
)

// Task member roles stored in phg_task_members.
const (
	TaskMemberCollaborator = "collaborator"
	TaskMemberWatcher      = "watcher"
)

// MaxPlannedHoursOverrideTenths bounds planned_hours_override_tenths (9,999.9 h).
const MaxPlannedHoursOverrideTenths = 99999

// Milestone status enums (D02 §3.1).
const (
	MilestoneUpcoming = "upcoming"
	MilestoneAchieved = "achieved"
	MilestoneAtRisk   = "at_risk"
	MilestoneOverdue  = "overdue"
)

// Domain error codes frozen by D02 §8.1.
const (
	CodeProjectNotFound         = "PHG_PRJ_NOT_FOUND"
	CodeDuplicateCode           = "PHG_PRJ_DUPLICATE_CODE"
	CodeRevConflict             = "PHG_PRJ_REV_CONFLICT"
	CodeIdempotencyMismatch     = "PHG_PRJ_IDEMPOTENCY_MISMATCH"
	CodeArchivedReadonly        = "PHG_PRJ_ARCHIVED_READONLY"
	CodeCompletedReadonly       = "PHG_PRJ_COMPLETED_READONLY"
	CodeInvalidStatusTransition = "PHG_PRJ_INVALID_STATUS_TRANSITION"
	CodeUnfinishedTasksRemain   = "PHG_PRJ_UNFINISHED_TASKS_REMAIN"
	CodeInvalidTaskTransition   = "PHG_PRJ_INVALID_TASK_TRANSITION"
	CodeSummaryImmutableField   = "PHG_PRJ_SUMMARY_IMMUTABLE_FIELD"
	CodeWBSDepthExceeded        = "PHG_PRJ_WBS_DEPTH_EXCEEDED"
	CodeMoveIntoDescendant      = "PHG_PRJ_MOVE_INTO_DESCENDANT"
	CodeCrossProjectReference   = "PHG_PRJ_CROSS_PROJECT_REFERENCE"
	CodeInvalidDeliverableURL   = "PHG_PRJ_INVALID_DELIVERABLE_URL"
	CodeInvalidInput            = "PHG_PRJ_INVALID_INPUT"
	CodeTemplateNotFound        = "PHG_PRJ_TEMPLATE_NOT_FOUND"
	CodeCSVTooLarge             = "PHG_PRJ_CSV_TOO_LARGE"
	CodeCSVInvalidEncoding      = "PHG_PRJ_CSV_INVALID_ENCODING"
	CodeCSVMalformed            = "PHG_PRJ_CSV_MALFORMED"
	CodeConfirmRequired         = "PHG_PRJ_CONFIRM_REQUIRED"
	CodeStorageUnavailable      = "PHG_PRJ_STORAGE_UNAVAILABLE"
)

var (
	SnapshotStatusEnum   = []string{StatusBacklog, StatusTodo, StatusInProgress, StatusBlocked, StatusInReview, StatusDone, StatusCancelled}
	SnapshotPriorityEnum = []string{PriorityLow, PriorityMedium, PriorityHigh, PriorityUrgent}
	SnapshotDepTypeEnum  = []string{string(cpm.DepFS), string(cpm.DepSS), string(cpm.DepFF), string(cpm.DepSF)}
	SnapshotItemTypeEnum = []string{ItemTypeTask, ItemTypeRequirement, ItemTypeBug, ItemTypeSubtask}
	// SnapshotTaskColumns: the first 24 columns are always present. The trailing v10 columns
	// (itemCode..collab) are omitted from a row when they — and every column after them — hold their
	// default (itemCode 0, others null), keeping the 2,000-task snapshot within the 35 KB gzip budget.
	SnapshotTaskColumns = []string{
		"id", "parentIdx", "mlsIdx", "depth", "sortKey", "kanbanKey", "isSummary",
		"title", "statusCode", "prioCode", "assigneeIdx", "allocPct", "dur",
		"cStartOff", "sOff", "eOff", "lsOff", "lfOff", "tf", "ff", "isCrit", "pct",
		"hasNote", "urls",
		"itemCode", "aStartOff", "aEndOff", "phTenths", "collab",
	}
	SnapshotDepColumns = []string{"id", "predIdx", "succIdx", "typeCode", "lag"}
)

// snapshotTaskFixedCols is the number of always-present task row columns.
const snapshotTaskFixedCols = 24

// ItemTypeToCode maps an item type to its snapshot code (-1 when invalid).
func ItemTypeToCode(t string) int {
	for i, v := range SnapshotItemTypeEnum {
		if v == t {
			return i
		}
	}
	return -1
}

// appendSnapshotV10Cols appends itemCode, aStartOff/aEndOff (anchor-relative, null = unset), phTenths
// (null = derived) and collab ([[userIdx, allocPct], ...], null = none) to a fixed 24-column row, then
// trims trailing default cells so untouched tasks cost zero extra snapshot bytes.
func appendSnapshotV10Cols(row []any, t *Task, anchor int, collabs []TaskCollaborator, userIdx map[string]int) []any {
	var aStart, aEnd, ph, collab any
	if t.ActualStartSlot != nil {
		aStart = *t.ActualStartSlot - anchor
	}
	if t.ActualEndSlot != nil {
		aEnd = *t.ActualEndSlot - anchor
	}
	if t.PlannedHoursOverrideTenths != nil {
		ph = *t.PlannedHoursOverrideTenths
	}
	if len(collabs) > 0 {
		pairs := make([][2]int, 0, len(collabs))
		for _, c := range collabs {
			if idx, ok := userIdx[c.UserID]; ok {
				pairs = append(pairs, [2]int{idx, c.AllocationPct})
			}
		}
		collab = pairs
	}
	row = append(row, max(0, ItemTypeToCode(itemTypeOrDefault(t.ItemType))), aStart, aEnd, ph, collab)
	for len(row) > snapshotTaskFixedCols {
		last := row[len(row)-1]
		isDefault := last == nil
		if len(row) == snapshotTaskFixedCols+1 {
			isDefault = last == 0
		}
		if !isDefault {
			break
		}
		row = row[:len(row)-1]
	}
	return row
}

func StatusToCode(s string) int {
	switch s {
	case StatusBacklog:
		return 0
	case StatusTodo:
		return 1
	case StatusInProgress:
		return 2
	case StatusBlocked:
		return 3
	case StatusInReview:
		return 4
	case StatusDone:
		return 5
	case StatusCancelled:
		return 6
	default:
		return -1
	}
}

func CodeToStatus(c int) string {
	if c >= 0 && c < len(SnapshotStatusEnum) {
		return SnapshotStatusEnum[c]
	}
	return StatusTodo
}

func PriorityToCode(p string) int {
	switch p {
	case PriorityLow:
		return 0
	case PriorityMedium:
		return 1
	case PriorityHigh:
		return 2
	case PriorityUrgent:
		return 3
	default:
		return -1
	}
}

func DepTypeToCode(dt cpm.DepType) int {
	switch dt {
	case cpm.DepFS:
		return 0
	case cpm.DepSS:
		return 1
	case cpm.DepFF:
		return 2
	case cpm.DepSF:
		return 3
	default:
		return 0
	}
}

// DeliverableLink represents a validated external http/https deliverable URL (zero binary hosting per R2).
type DeliverableLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// ValidateDeliverableLinks enforces R2 & SEC-05 (<= 10 links, http/https only, no control/Bidi chars, length <= 512).
func ValidateDeliverableLinks(links []DeliverableLink) error {
	if len(links) > 10 {
		return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "TOO_MANY_LINKS", "单个任务最多允许挂载 10 条外部交付物链接")
	}
	for _, lk := range links {
		labelLen := utf8.RuneCountInString(strings.TrimSpace(lk.Label))
		if labelLen < 1 || labelLen > 60 {
			return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "INVALID_LINK_LABEL", "交付物标签长度须在 1..60 字符之间")
		}
		if len(lk.URL) < 10 || len(lk.URL) > 512 {
			return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "URL_TOO_LONG", "交付物 URL 长度须在 10..512 字节之间")
		}
		if containsControlOrBidi(lk.Label) || containsControlOrBidi(lk.URL) {
			return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "UNSAFE_CONTROL_OR_BIDI_CHAR", "交付物链接包含非法控制字符或双向覆盖字符")
		}
		parsed, err := url.Parse(lk.URL)
		if err != nil || parsed.Host == "" {
			return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "MALFORMED_URL", "交付物 URL 格式不合法")
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "UNSUPPORTED_URL_SCHEME", "交付物外链仅允许 http:// 或 https:// 协议")
		}
	}
	return nil
}

func containsControlOrBidi(s string) bool {
	for _, r := range s {
		if r <= 0x1F || r == 0x7F {
			return true
		}
		if r == 0x200E || r == 0x200F || r == 0x061C || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			return true
		}
	}
	return false
}

// containsUnsafeMultilineChars rejects NUL, non-whitespace ASCII control chars, and Unicode Bidi overrides
// while allowing standard multiline text (\n, \r, \t).
func containsUnsafeMultilineChars(s string) bool {
	for _, r := range s {
		if (r <= 0x1F && r != '\n' && r != '\r' && r != '\t') || r == 0x7F {
			return true
		}
		if r == 0x200E || r == 0x200F || r == 0x061C || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			return true
		}
	}
	return false
}

// ValidateSafeHTTPURL checks that a single external URL is http:// or https:// without control/Bidi chars and <= 512 bytes.
func ValidateSafeHTTPURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 10 || len(trimmed) > 512 {
		return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "URL_TOO_LONG", "外链 URL 长度须在 10..512 字节之间")
	}
	if containsControlOrBidi(trimmed) {
		return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "UNSAFE_CONTROL_OR_BIDI_CHAR", "外链包含非法控制字符或双向覆盖字符")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "MALFORMED_URL", "外链 URL 格式不合法")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return errs.New(CodeInvalidDeliverableURL, http.StatusUnprocessableEntity, "UNSUPPORTED_URL_SCHEME", "外链仅允许 http:// 或 https:// 协议")
	}
	return nil
}

// WBSCustomColumnOption defines a single-select tag choice on a custom WBS table column.
type WBSCustomColumnOption struct {
	ID    string `json:"id,omitempty"`
	Value string `json:"value,omitempty"`
	Label string `json:"label"`
	Color string `json:"color,omitempty"`
	Bg    string `json:"bg,omitempty"`
}

// WBSCustomColumnDef defines a user-created custom column in the WBS multi-dimensional table.
type WBSCustomColumnDef struct {
	ID      string                  `json:"id"`
	Title   string                  `json:"title"`
	Type    string                  `json:"type"` // text | select | number | date | url
	Width   int                     `json:"width,omitempty"`
	Options []WBSCustomColumnOption `json:"options,omitempty"`
}

// WBSTableConfig stores column layout (widths, order, hidden columns) and custom column definitions.
type WBSTableConfig struct {
	CustomColumns []WBSCustomColumnDef `json:"customColumns,omitempty"`
	ColumnOrder   []string             `json:"columnOrder,omitempty"`
	HiddenColumns *[]string            `json:"hiddenColumns,omitempty"`
	ColumnWidths  map[string]int       `json:"columnWidths,omitempty"`
}

// SnapshotProjectSettings is the strict whitelist projection of `phg_projects.settings_json`
// that physically strips `webhooks` and `secretCipherRef` (D02 §4.2 & SEC-09).
type SnapshotProjectSettings struct {
	StatusLabels    map[string]string            `json:"statusLabels,omitempty"`
	DefaultView     string                       `json:"defaultView,omitempty"`
	WarnOverloadPct int                          `json:"warnOverloadPct,omitempty"`
	WBSTable        *WBSTableConfig              `json:"wbsTable,omitempty"`
	WBSCustomValues map[string]map[string]string `json:"wbsCustomValues,omitempty"`
}

func ProjectSettingsWhitelist(rawJSON string) SnapshotProjectSettings {
	var raw struct {
		StatusLabels    map[string]string            `json:"statusLabels"`
		DefaultView     string                       `json:"defaultView"`
		WarnOverloadPct int                          `json:"warnOverloadPct"`
		WBSTable        *WBSTableConfig              `json:"wbsTable"`
		WBSCustomValues map[string]map[string]string `json:"wbsCustomValues"`
	}
	if rawJSON != "" && rawJSON != "{}" {
		_ = json.Unmarshal([]byte(rawJSON), &raw)
	}
	if raw.DefaultView == "" {
		raw.DefaultView = "gantt"
	}
	if raw.WarnOverloadPct <= 0 {
		raw.WarnOverloadPct = 100
	}
	return SnapshotProjectSettings{
		StatusLabels:    raw.StatusLabels,
		DefaultView:     raw.DefaultView,
		WarnOverloadPct: raw.WarnOverloadPct,
		WBSTable:        raw.WBSTable,
		WBSCustomValues: raw.WBSCustomValues,
	}
}

// ProjectDTO represents the aggregate root metadata of a PhaseGrid project.
type ProjectDTO struct {
	ID                string  `json:"id"`
	TenantID          string  `json:"-"`
	WorkspaceID       string  `json:"workspaceId"`
	CalendarID        string  `json:"calendarId"`
	Code              string  `json:"code"`
	Name              string  `json:"name"`
	Description       string  `json:"description,omitempty"`
	Status            string  `json:"status"`
	HealthStatus      string  `json:"healthStatus"`
	HealthScore       int     `json:"healthScore"`
	AnchorStartSlot   int     `json:"anchorStartSlot"`
	CalcStartSlot     int     `json:"calcStartSlot"`
	CalcEndSlot       int     `json:"calcEndSlot"`
	ProgressPct       int     `json:"progressPct"`
	TaskCount         int     `json:"taskCount"`
	CriticalTaskCount int     `json:"criticalTaskCount"`
	ActiveBaselineID  *string `json:"activeBaselineId,omitempty"`
	TemplateSlug      string  `json:"templateSlug,omitempty"`
	FolderID          string  `json:"folderId,omitempty"`
	SettingsJSON      string  `json:"-"`
	OwnerID           string  `json:"ownerId"`
	Rev               int64   `json:"rev"`
	CompletedAtMs     *int64  `json:"completedAtMs,omitempty"`
	ArchivedAtMs      *int64  `json:"archivedAtMs,omitempty"`
	CreatedAtMs       int64   `json:"createdAtMs"`
	UpdatedAtMs       int64   `json:"updatedAtMs"`
}

// CalendarDTO represents a persisted `phg_calendars` entity.
type CalendarDTO struct {
	ID            string             `json:"id"`
	TenantID      string             `json:"-"`
	Code          string             `json:"code"`
	Name          string             `json:"name"`
	TimezoneIANA  string             `json:"timezone"`
	WorkweekMask  uint8              `json:"workweekMask"`
	OverrideCount int                `json:"overrideCount"`
	Overrides     []cpm.OverrideRule `json:"overrides"`
	IsBuiltin     bool               `json:"isBuiltin"`
	IsDefault     bool               `json:"isDefault"`
	Version       int64              `json:"version"`
	CreatedAtMs   int64              `json:"createdAtMs"`
	UpdatedAtMs   int64              `json:"updatedAtMs"`
	// ProjectCount is how many projects of the tenant (any status) schedule against this calendar; editing a
	// calendar with ProjectCount > 1 changes every one of them.
	ProjectCount int `json:"projectCount"`
}

// Milestone represents a stage delivery milestone (`phg_milestones`).
type Milestone struct {
	ID              string            `json:"id"`
	TenantID        string            `json:"-"`
	ProjectID       string            `json:"projectId,omitempty"`
	Name            string            `json:"name"`
	Description     string            `json:"description,omitempty"`
	TargetSlot      int               `json:"targetSlot"`
	PredictedSlot   int               `json:"predictedSlot"`
	Status          string            `json:"status"`
	OwnerID         *string           `json:"ownerId,omitempty"`
	SortKey         string            `json:"sortKey"`
	DeliverableURLs []DeliverableLink `json:"deliverableUrls,omitempty"`
	AchievedAtMs    *int64            `json:"achievedAtMs,omitempty"`
	CreatedAtMs     int64             `json:"createdAtMs,omitempty"`
	UpdatedAtMs     int64             `json:"updatedAtMs,omitempty"`
}

// TaskCollaborator is a non-owner contributor with an allocation share (phg_task_members role=collaborator).
// Watchers are only notified and are never part of Task / the snapshot.
type TaskCollaborator struct {
	UserID        string `json:"userId"`
	AllocationPct int    `json:"allocationPct"` // 1..100
}

// Task represents a 5-level WBS work package node (`phg_tasks`).
type Task struct {
	ID                  string            `json:"id"`
	TenantID            string            `json:"-"`
	ProjectID           string            `json:"projectId,omitempty"`
	ParentTaskID        *string           `json:"parentTaskId,omitempty"`
	MilestoneID         *string           `json:"milestoneId,omitempty"`
	WBSDepth            int               `json:"wbsDepth"`
	SortKey             string            `json:"sortKey"`
	KanbanSortKey       string            `json:"kanbanSortKey"`
	IsSummary           int               `json:"isSummary"` // 0 or 1
	Title               string            `json:"title"`
	Description         string            `json:"description,omitempty"`
	InternalNote        string            `json:"internalNote,omitempty"`
	Status              string            `json:"status"`
	Priority            string            `json:"priority"`
	AssigneeID          *string           `json:"assigneeId,omitempty"`
	AllocationPct       int               `json:"allocationPct"`
	DurationHalfDays    int               `json:"durationHalfDays"`
	ConstraintStartSlot int               `json:"constraintStartSlot"`
	StartSlot           int               `json:"startSlot"`
	EndSlot             int               `json:"endSlot"`
	LSSlot              int               `json:"lsSlot"`
	LFSlot              int               `json:"lfSlot"`
	TotalFloatHalfDays  int               `json:"totalFloatHalfDays"`
	FreeFloatHalfDays   int               `json:"freeFloatHalfDays"`
	IsCritical          int               `json:"isCritical"` // 0 or 1
	ProgressPct         int               `json:"progressPct"`
	BlockedReason       string            `json:"blockedReason,omitempty"`
	Tags                []string          `json:"tags,omitempty"`
	DeliverableURLs     []DeliverableLink `json:"deliverableUrls,omitempty"`
	CreatedBy           string            `json:"createdBy,omitempty"`
	CompletedAtMs       *int64            `json:"completedAtMs,omitempty"`
	CreatedAtMs         int64             `json:"createdAtMs,omitempty"`
	UpdatedAtMs         int64             `json:"updatedAtMs,omitempty"`
	// D09 v10 shared fields.
	ItemType                   string `json:"itemType"`                             // requirement|task|bug|subtask
	ActualStartSlot            *int   `json:"actualStartSlot,omitempty"`            // half-day slot, nil = not started
	ActualEndSlot              *int   `json:"actualEndSlot,omitempty"`              // half-day slot, nil = not finished
	PlannedHoursOverrideTenths *int   `json:"plannedHoursOverrideTenths,omitempty"` // tenths of an hour, nil = derived
	// Collaborators is populated by GetTask, the snapshot and LoadRoomAggregate only; bulk task loads used
	// by CPM recompute leave it nil and the write paths never touch phg_task_members through it.
	Collaborators []TaskCollaborator `json:"collaborators,omitempty"`
}

// BaselineDTO represents a frozen schedule baseline (`phg_baselines`).
type BaselineDTO struct {
	ID               string `json:"id"`
	ProjectID        string `json:"projectId"`
	Name             string `json:"name"`
	Note             string `json:"note,omitempty"`
	CapturedRev      int64  `json:"capturedRev"`
	ProjectStartSlot int    `json:"projectStartSlot"`
	ProjectEndSlot   int    `json:"projectEndSlot"`
	TaskCount        int    `json:"taskCount"`
	MilestoneCount   int    `json:"milestoneCount"`
	CapturedBy       string `json:"capturedBy"`
	CreatedAtMs      int64  `json:"createdAtMs"`
	UpdatedAtMs      int64  `json:"updatedAtMs"`
}

// CompactSnapshot implements the columnar string-interned snapshot contract (D02 §4.4 & §5.2.2; Gzip <= 35 KB for 2,000 tasks).
type CompactSnapshot struct {
	SchemaVersion  int                    `json:"schemaVersion"`
	Project        CompactProjectHeader   `json:"project"`
	Calendar       CompactCalendarHeader  `json:"calendar"`
	Dicts          CompactDicts           `json:"dicts"`
	Milestones     []CompactMilestoneItem `json:"milestones"`
	Tasks          CompactTable           `json:"tasks"`
	Deps           CompactTable           `json:"deps"`
	ActiveBaseline *CompactActiveBaseline `json:"activeBaseline,omitempty"`
	BlockedReasons map[string]string      `json:"blockedReasons,omitempty"`
}

func (s *CompactSnapshot) ETag() string {
	if s == nil {
		return ""
	}
	return `"` + s.Project.ID + `:rev:` + itoa64(s.Project.Rev) + `"`
}

func (s *CompactSnapshot) ETagForBaseline(includeBaseline string) string {
	if s == nil {
		return ""
	}
	bsl := strings.TrimSpace(includeBaseline)
	if bsl == "" {
		bsl = "none"
	}
	return `"` + s.Project.ID + `:rev:` + itoa64(s.Project.Rev) + `:bsl:` + bsl + `"`
}

type CompactProjectHeader struct {
	ID               string                  `json:"id"`
	WorkspaceID      string                  `json:"workspaceId,omitempty"`
	Code             string                  `json:"code"`
	Name             string                  `json:"name"`
	Description      string                  `json:"description,omitempty"`
	Status           string                  `json:"status"`
	HealthStatus     string                  `json:"healthStatus"`
	HealthScore      int                     `json:"healthScore"`
	AnchorStartSlot  int                     `json:"anchorStartSlot"`
	CalcStartSlot    int                     `json:"calcStartSlot"`
	CalcEndSlot      int                     `json:"calcEndSlot"`
	ProgressPct      int                     `json:"progressPct"`
	ActiveBaselineID string                  `json:"activeBaselineId,omitempty"`
	Rev              int64                   `json:"rev"`
	Settings         SnapshotProjectSettings `json:"settings"`
}

type CompactCalendarHeader struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	WorkweekMask uint8              `json:"workweekMask"`
	Timezone     string             `json:"timezone"`
	Overrides    []cpm.OverrideRule `json:"overrides,omitempty"`
}

type CompactUserDictEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	AvatarColor string `json:"avatarColor"`
}

type CompactDicts struct {
	Users        []CompactUserDictEntry `json:"users"`
	StatusEnum   []string               `json:"statusEnum"`
	PriorityEnum []string               `json:"priorityEnum"`
	DepTypeEnum  []string               `json:"depTypeEnum"`
	ItemTypeEnum []string               `json:"itemTypeEnum"`
}

type CompactMilestoneItem struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Description     string            `json:"description,omitempty"`
	TargetSlot      int               `json:"targetSlot"`
	PredictedSlot   int               `json:"predictedSlot"`
	Status          string            `json:"status"`
	SortKey         string            `json:"sortKey"`
	OwnerIdx        int               `json:"ownerIdx"`
	DeliverableURLs []DeliverableLink `json:"deliverableUrls,omitempty"`
}

// MyActionableTaskDTO represents a cross-project actionable leaf task for GET /workspaces/:wsId/my-tasks.
type MyActionableTaskDTO struct {
	ID               string `json:"id"`
	ProjectID        string `json:"projectId"`
	ProjectCode      string `json:"projectCode"`
	ProjectName      string `json:"projectName"`
	Title            string `json:"title"`
	Status           string `json:"status"`
	Priority         string `json:"priority"`
	AssigneeID       string `json:"assigneeId"`
	StartSlot        int    `json:"startSlot"`
	EndSlot          int    `json:"endSlot"`
	DurationHalfDays int    `json:"durationHalfDays"`
	ProgressPct      int    `json:"progressPct"`
	IsCritical       bool   `json:"isCritical"`
	BlockedReason    string `json:"blockedReason,omitempty"`
}

// TaskActivityDTO represents an immutable progress comment or status change entry sourced from phg_audit_logs.
type TaskActivityDTO struct {
	ID          string `json:"id"`
	SeqNo       int64  `json:"seqNo"`
	Action      string `json:"action"`
	ActorID     string `json:"actorId"`
	ActorName   string `json:"actorName"`
	ActorColor  string `json:"actorColor"`
	Text        string `json:"text"`
	CreatedAtMs int64  `json:"createdAtMs"`
}

type CompactTable struct {
	Cols []string `json:"cols"`
	Rows [][]any  `json:"rows"`
}

type CompactActiveBaseline struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	CapturedRev int64    `json:"capturedRev"`
	TaskOffsets [][3]int `json:"taskOffsets"`
}

// BaselineDiffReport represents the leaf-only Ghost-Diff schedule variance report (D02 §5.2.4 & §6.3).
type BaselineDiffReport struct {
	BaselineID         string                  `json:"baselineId"`
	BaselineName       string                  `json:"baselineName"`
	CapturedRev        int64                   `json:"capturedRev"`
	CurrentRev         int64                   `json:"currentRev"`
	Summary            BaselineDiffSummary     `json:"summary"`
	MilestoneVariances []MilestoneVarianceItem `json:"milestoneVariances"`
	TaskVariances      []TaskVarianceItem      `json:"taskVariances"`
}

type BaselineDiffSummary struct {
	ProjectEndSlipHalfDays int `json:"projectEndSlipHalfDays"`
	DelayedTaskCount       int `json:"delayedTaskCount"`
	CriticalDelayedCount   int `json:"criticalDelayedCount"`
	AheadTaskCount         int `json:"aheadTaskCount"`
	AddedTaskCount         int `json:"addedTaskCount"`
	RemovedTaskCount       int `json:"removedTaskCount"`
}

type MilestoneVarianceItem struct {
	MilestoneID         string `json:"milestoneId"`
	Name                string `json:"name"`
	BaselineSlot        int    `json:"baselineSlot"`
	CurrentPredictedSlot int   `json:"currentPredictedSlot"`
	SlipWorkingHalfDays int    `json:"slipWorkingHalfDays"`
	VarianceState       string `json:"varianceState"` // on_schedule | ahead | delayed
}

type TaskVarianceItem struct {
	TaskID                string `json:"taskId"`
	Title                 string `json:"title"`
	BaselineStartSlot     int    `json:"baselineStartSlot,omitempty"`
	BaselineEndSlot       int    `json:"baselineEndSlot,omitempty"`
	CurrentStartSlot      int    `json:"currentStartSlot,omitempty"`
	CurrentEndSlot        int    `json:"currentEndSlot,omitempty"`
	StartDeltaHalfDays    int    `json:"startDeltaHalfDays"`
	EndDeltaHalfDays      int    `json:"endDeltaHalfDays"`
	DurationDeltaHalfDays int    `json:"durationDeltaHalfDays"`
	IsCritical            bool   `json:"isCritical"`
	VarianceState         string `json:"varianceState"` // on_schedule | ahead | delayed | critical_delayed | added | removed
}

// WorkloadReport represents the member half-day workload heatmap matrix (D02 §5.2.5 & §6.4).
type WorkloadReport struct {
	FromSlot         int              `json:"fromSlot"`
	ToSlot           int              `json:"toSlot"`
	WarnThresholdPct int              `json:"warnThresholdPct"`
	Members          []MemberWorkload `json:"members"`
}

type MemberWorkload struct {
	UserID              string          `json:"userId"`
	UserName            string          `json:"userName"`
	PeakLoadPct         int             `json:"peakLoadPct"`
	OverloadedSlotCount int             `json:"overloadedSlotCount"`
	SlotLoads           []int           `json:"slotLoads"`
	Collisions          []CollisionSpan `json:"collisions,omitempty"`
}

type CollisionSpan struct {
	FromSlot int      `json:"fromSlot"`
	ToSlot   int      `json:"toSlot"`
	LoadPct  int      `json:"loadPct"`
	TaskIDs  []string `json:"taskIds"`
}

// ChangedTaskDelta is the compact incremental delta emitted on task mutations and reschedules.
type ChangedTaskDelta struct {
	ID                  string `json:"id"`
	ParentTaskID        string `json:"parentTaskId"`
	WBSDepth            int    `json:"wbsDepth,omitempty"`
	SortKey             string `json:"sortKey,omitempty"`
	KanbanSortKey       string `json:"kanbanSortKey,omitempty"`
	IsSummary           int    `json:"isSummary"`
	Status              string `json:"status"`
	ProgressPct         int    `json:"progressPct"`
	ConstraintStartSlot int    `json:"constraintStartSlot"`
	StartSlot           int    `json:"startSlot"`
	EndSlot             int    `json:"endSlot"`
	LSSlot              int    `json:"lsSlot"`
	LFSlot              int    `json:"lfSlot"`
	DurationHalfDays    int    `json:"durationHalfDays"`
	TotalFloatHalfDays  int    `json:"totalFloatHalfDays"`
	FreeFloatHalfDays   int    `json:"freeFloatHalfDays"`
	IsCritical          int    `json:"isCritical"`
}

// MutationDelta summarizes the incremental schedule changes produced by a write command.
type MutationDelta struct {
	NewRev             int64                `json:"newRev"`
	ProjectStartSlot   int                  `json:"projectStartSlot"`
	ProjectEndSlot     int                  `json:"projectEndSlot"`
	ProgressPct        int                  `json:"progressPct"`
	HealthStatus       string               `json:"healthStatus"`
	HealthScore        int                  `json:"healthScore"`
	CreatedID          string               `json:"createdId,omitempty"`
	DeletedTaskIDs     []string             `json:"deletedTaskIds,omitempty"`
	ChangedDeps        []cpm.DependencyEdge `json:"changedDeps,omitempty"`
	DeletedDepIDs      []string             `json:"deletedDepIds,omitempty"`
	RebalancedSiblings []SiblingKeyPatch    `json:"rebalancedSiblings,omitempty"`
	RebalancedKanban   []KanbanKeyPatch     `json:"rebalancedKanban,omitempty"`
	ChangedTasks       []ChangedTaskDelta   `json:"changedTasks"`
	ChangedMilestones  []Milestone          `json:"changedMilestones,omitempty"`
	CriticalTaskIDs    []string             `json:"criticalTaskIds"`
	// scheduleShifts lists tasks whose computed window moved during recompute (event payloads only).
	scheduleShifts []events.ScheduleShift
}

// Commands for Service methods.

type CreateProjectCmd struct {
	WorkspaceID            string
	Code                   string
	Name                   string
	Description            string
	CalendarID             string
	FolderID               string
	AnchorStartDate        string // "YYYY-MM-DD" (optional if AnchorStartSlot > 0)
	AnchorStartHalf        string // "AM" | "PM"
	AnchorStartSlot        int    // Explicit slot fallback when AnchorStartDate == ""
	TemplateID             string // Optional tpl_... or slug
	StartImmediately       bool
	CaptureInitialBaseline bool
	IdempotencyKey         string
}

type UpdateProjectCmd struct {
	ProjectID       string
	BaseRev         *int64
	Code            *string
	Name            *string
	Description     *string
	CalendarID      *string
	FolderID        *string
	DefaultView     *string
	WarnOverloadPct *int
}

type TransitionProjectCmd struct {
	ProjectID               string
	BaseRev                 *int64
	TargetStatus            string
	ForceCompleteUnfinished bool
}

type SnapshotOpts struct {
	IncludeBaseline string // "" | "none" | "active" | "bsl_..."
	IfNoneMatch     string
}

type CreateMilestoneCmd struct {
	ProjectID       string
	Name            string
	Description     string
	TargetSlot      int
	OwnerID         *string
	DeliverableURLs []DeliverableLink
}

type UpdateMilestoneCmd struct {
	ProjectID       string
	MilestoneID     string
	Name            *string
	Description     *string
	TargetSlot      *int
	Status          *string
	OwnerID         *string
	DeliverableURLs *[]DeliverableLink
}

type CreateTaskCmd struct {
	ProjectID           string
	BaseRev             *int64
	ParentTaskID        *string
	MilestoneID         *string
	AfterTaskID         string
	BeforeTaskID        string
	Title               string
	Description         string
	InternalNote        string
	Status              string
	Priority            string
	AssigneeID          *string
	AllocationPct       int
	DurationHalfDays    *int
	ConstraintStartSlot *int
	ProgressPct         *int
	DeliverableURLs     []DeliverableLink
	IdempotencyKey      string
	// D09 v10 shared fields (all optional).
	ItemType                   string // "" = task
	ActualStartSlot            *int
	ActualEndSlot              *int
	PlannedHoursOverrideTenths *int
}

type UpdateTaskCmd struct {
	ProjectID           string
	TaskID              string
	BaseRev             *int64
	MilestoneID         **string
	Title               *string
	Description         *string
	InternalNote        *string
	BlockedReason       *string
	Priority            *string
	AssigneeID          **string
	AllocationPct       *int
	DurationHalfDays    *int
	ConstraintStartSlot *int
	ProgressPct         *int
	DeliverableURLs     *[]DeliverableLink
	// D09 v10 shared fields with patch semantics: outer nil = untouched; for ** fields an inner nil clears.
	ItemType                   *string
	ActualStartSlot            **int
	ActualEndSlot              **int
	PlannedHoursOverrideTenths **int
	// Collaborators replaces the whole collaborator set when non-nil (an empty slice clears it).
	Collaborators *[]TaskCollaborator
}

type MoveTaskCmd struct {
	ProjectID               string
	TaskID                  string
	BaseRev                 *int64
	Mode                    string  // "wbs" (default) | "kanban"
	NewParentTaskID         *string // For mode="wbs": nil means root
	TargetStatus            string  // For mode="kanban"
	AfterTaskID             string
	BeforeTaskID            string
	ProgressPct             *int   // Optional for mode="kanban" status restore (Undo/Redo)
	BlockedReason           string // Optional for mode="kanban" status restore (Undo/Redo)
	ActualStartSlotOverride **int  // Optional tri-state actual_start_slot restore (Undo/Redo)
	ActualEndSlotOverride   **int  // Optional tri-state actual_end_slot restore (Undo/Redo)
}

type TransitionTaskCmd struct {
	ProjectID               string
	TaskID                  string
	BaseRev                 *int64
	TargetStatus            string
	ProgressPct             *int
	BlockedReason           string
	ActualStartSlotOverride **int // nil = auto rules; *p == nil clears to NULL; *p != nil sets **p
	ActualEndSlotOverride   **int // nil = auto rules; *p == nil clears to NULL; *p != nil sets **p
}

type RescheduleTaskCmd struct {
	ProjectID           string
	TaskID              string
	BaseRev             *int64
	ConstraintStartSlot int
	DurationHalfDays    *int
	DryRun              bool
}

type DeleteTasksCmd struct {
	ProjectID    string
	BaseRev      *int64
	TaskIDs      []string
	ConfirmToken string
}

type LinkDependencyCmd struct {
	ProjectID   string
	BaseRev     *int64
	PredTaskID  string
	SuccTaskID  string
	DepType     cpm.DepType
	LagHalfDays int
}

type UpdateDependencyCmd struct {
	ProjectID   string
	DepID       string
	BaseRev     *int64
	DepType     cpm.DepType
	LagHalfDays int
}

type CaptureBaselineCmd struct {
	ProjectID      string
	Name           string
	Note           string
	SetAsActive    bool
	IdempotencyKey string
}

type CreateCalendarCmd struct {
	// Code is the tenant-unique calendar code; empty generates one.
	Code string
	Name string
	// BaseCalendarID copies the base calendar's overrides (and its workweek mask when WorkweekMask is 0).
	BaseCalendarID string
	// WorkweekMask bit0=Sun..bit6=Sat; 0 inherits the base calendar's mask.
	WorkweekMask   uint8
	ExtraOverrides []cpm.OverrideRule
	SetAsDefault   bool
}

type UpdateCalendarCmd struct {
	CalendarID   string
	Name         *string
	WorkweekMask *uint8
	// Overrides replaces the full override list.
	Overrides    *[]cpm.OverrideRule
	SetAsDefault *bool
}

// CalendarProjectRev is a project whose schedule was recomputed by a calendar change.
type CalendarProjectRev struct {
	ProjectID   string `json:"projectId"`
	WorkspaceID string `json:"workspaceId"`
	Rev         int64  `json:"rev"`
}

// CalendarUpdateResult is the outcome of editing a tenant calendar from the workspace calendar editor.
type CalendarUpdateResult struct {
	Calendar CalendarDTO
	// AffectedProjects lists the projects recomputed because working days or overrides changed; the transport
	// layer notifies each project's collaboration room.
	AffectedProjects []CalendarProjectRev
}

// ProjectCalendarResult is the outcome of a project-scoped calendar operation (switch, clone, override edit).
type ProjectCalendarResult struct {
	Project  ProjectDTO
	Calendar CalendarDTO
	// Cloned reports that a project-specific copy of the calendar was created and the project switched to it.
	Cloned bool
	// Changed is false when the request was a no-op (same calendar, identical override) and nothing was written.
	Changed bool
}

// RoomAggregateState & RoomPersistenceBatch support D04 ProjectRoom in-memory actor & 6-step Write-Behind batching.
type RoomAggregateState struct {
	Project    ProjectDTO
	Calendar   *cpm.BitsetCalendar
	Milestones []Milestone
	Tasks      []Task
	Deps       []cpm.DependencyEdge
}

type DeletedTaskMeta struct {
	ID       string
	WBSDepth int
}

type RoomPersistenceBatch struct {
	TenantID         string
	ProjectID        string
	FromRev          int64
	ToRev            int64
	CalcStartSlot    int
	CalcEndSlot      int
	ProgressPct      int
	TaskCount        int
	CriticalCount    int
	HealthStatus     string
	HealthScore      int
	UpsertMilestones []Milestone
	DeleteDepIDs     []string
	UpsertTasks      []Task
	UpsertDeps       []cpm.DependencyEdge
	DeleteTasks      []DeletedTaskMeta

	// ActorID / PrincipalType attribute the batch's domain events; empty means a system flush.
	ActorID       string
	PrincipalType string
}

// PortalRawProjection is the physically sanitized read-only projection for D05 `/portal/:token` (SEC-08).
// Structurally contains ZERO `internal_note`, `blocked_reason`, `deliverable_urls_json`, `settings_json`, `email`, or `usr_...` fields.
type PortalRawProjection struct {
	ProjectName     string               `json:"projectName"`
	AnchorStartDate string               `json:"anchorStartDate"`
	HealthStatus    string               `json:"healthStatus"`
	Rev             int64                `json:"rev"`
	UpdatedAtMs     int64                `json:"updatedAtMs"`
	WorkweekMask    uint8                `json:"workweekMask"`
	Overrides       []cpm.OverrideRule   `json:"overrides,omitempty"`
	Milestones      []PortalMilestoneRow `json:"milestones"`
	Tasks           []PortalTaskRow      `json:"tasks"`
	Dependencies    []cpm.DependencyEdge `json:"dependencies"`
}

type PortalMilestoneRow struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	TargetSlot    int    `json:"targetSlot"`
	PredictedSlot int    `json:"predictedSlot"`
	CompletionPct int    `json:"completionPct"`
	Status        string `json:"status"`
}

type PortalTaskRow struct {
	ID               string `json:"id"`
	ParentTaskID     string `json:"parentTaskId"`
	MilestoneID      string `json:"milestoneId"`
	WBSCode          string `json:"wbsCode"`
	Title            string `json:"title"`
	Status           string `json:"status"`
	StartSlot        int    `json:"startSlot"`
	EndSlot          int    `json:"endSlot"`
	DurationHalfDays int    `json:"durationHalfDays"`
	ProgressPct      int    `json:"progressPct"`
	IsCritical       int    `json:"isCritical"`
	AssigneeLabel    string `json:"assigneeLabel"`
	RawAssigneeID    string `json:"-"` // Internal-only stable ID for HMAC pseudonymization (NEVER serialized)
	SortKey          string `json:"sortKey"`
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	var u uint64
	if neg {
		u = uint64(-v)
	} else {
		u = uint64(v)
	}
	var buf [20]byte
	pos := len(buf)
	for u > 0 {
		pos--
		buf[pos] = byte('0' + u%10)
		u /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}
