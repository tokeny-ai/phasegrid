package taskextras

import (
	"crypto/rand"
	"encoding/binary"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
)

// Domain error codes for the taskextras module.
const (
	CodeNotFound     = "PHG_TASKEXTRAS_NOT_FOUND"
	CodeInvalidInput = "PHG_TASKEXTRAS_INVALID_INPUT"
	CodeConflict     = "PHG_TASKEXTRAS_CONFLICT"
)

// Recurrence rule types and trigger modes (D09 §4.11).
const (
	RuleDaily      = "daily"
	RuleWorkdays   = "workdays"
	RuleWeekly     = "weekly"
	RuleMonthly    = "monthly"
	RuleEveryNDays = "every_n_days"

	TriggerOnComplete    = "on_complete"
	TriggerCalendarAhead = "calendar_ahead"
)

// Bounds guarding storage & payload sizes.
const (
	MaxChecklistItemsPerTask  = 100
	MaxTemplateTasks          = 100
	MaxTemplateChecklistItems = 50
	MaxTemplatesPerWorkspace  = 200
)

// ChecklistItem represents one persisted row in phg_task_checklist_items.
type ChecklistItem struct {
	ID          string  `json:"id"`
	ProjectID   string  `json:"projectId"`
	TaskID      string  `json:"taskId"`
	Title       string  `json:"title"`
	Done        bool    `json:"done"`
	AssigneeID  *string `json:"assigneeId,omitempty"`
	DueSlot     *int    `json:"dueSlot,omitempty"`
	Position    int     `json:"position"`
	CreatedAtMs int64   `json:"createdAtMs"`
	UpdatedAtMs int64   `json:"updatedAtMs"`
}

// ChecklistView is the full task checklist response including task-level progress sync metadata.
type ChecklistView struct {
	TaskID          string          `json:"taskId"`
	DriveProgress   bool            `json:"driveProgress"`
	TotalCount      int             `json:"totalCount"`
	DoneCount       int             `json:"doneCount"`
	ProgressPct     int             `json:"progressPct"`
	TaskStatus      string          `json:"taskStatus,omitempty"`
	TaskProgressPct *int            `json:"taskProgressPct,omitempty"`
	Items           []ChecklistItem `json:"items"`
	NewRev          int64           `json:"newRev,omitempty"`
}

// ChecklistMutationResult returns the mutated item (when applicable) alongside refreshed checklist stats.
type ChecklistMutationResult struct {
	Item            *ChecklistItem  `json:"item,omitempty"`
	Items           []ChecklistItem `json:"items,omitempty"`
	DriveProgress   bool            `json:"driveProgress"`
	TotalCount      int             `json:"totalCount"`
	DoneCount       int             `json:"doneCount"`
	ProgressPct     int             `json:"progressPct"`
	TaskStatus      string          `json:"taskStatus,omitempty"`
	TaskProgressPct *int            `json:"taskProgressPct,omitempty"`
	NewRev          int64           `json:"newRev,omitempty"`
}

// CreateChecklistItemCmd creates a new checklist item on a task.
type CreateChecklistItemCmd struct {
	ProjectID  string
	TaskID     string
	Title      string
	AssigneeID *string
	DueSlot    *int
}

// UpdateChecklistItemCmd patches a checklist item; outer nil leaves a field untouched, inner nil clears nullable fields.
type UpdateChecklistItemCmd struct {
	ProjectID  string
	TaskID     string
	ItemID     string
	Title      *string
	Done       *bool
	AssigneeID **string
	DueSlot    **int
	Position   *int
}

// RecurrenceSpec holds the pure calendar rule parameters for ComputeNextRecurrenceSlot.
type RecurrenceSpec struct {
	RuleType     string `json:"ruleType"`
	IntervalVal  int    `json:"intervalVal"`
	WeekdaysMask int    `json:"weekdaysMask"` // bit 0=Sun .. 6=Sat
	MonthDay     int    `json:"monthDay"`     // 1..31 (clamped to month length)
}

// TaskRecurrence represents one persisted row in phg_task_recurrences.
type TaskRecurrence struct {
	ID                  string `json:"id"`
	WorkspaceID         string `json:"workspaceId"`
	ProjectID           string `json:"projectId"`
	SourceTaskID        string `json:"sourceTaskId"`
	RuleType            string `json:"ruleType"`
	IntervalVal         int    `json:"intervalVal"`
	WeekdaysMask        int    `json:"weekdaysMask"`
	MonthDay            int    `json:"monthDay"`
	TriggerMode         string `json:"triggerMode"`
	LeadWorkdays        int    `json:"leadWorkdays"`
	NextRunSlot         int    `json:"nextRunSlot"`
	LastGeneratedTaskID string `json:"lastGeneratedTaskId,omitempty"`
	Enabled             bool   `json:"enabled"`
	CreatedBy           string `json:"createdBy"`
	CreatedAtMs         int64  `json:"createdAtMs"`
	UpdatedAtMs         int64  `json:"updatedAtMs"`
}

// UpsertRecurrenceCmd creates or replaces the recurrence rule bound to a task.
type UpsertRecurrenceCmd struct {
	ProjectID    string
	TaskID       string
	RuleType     string
	IntervalVal  int
	WeekdaysMask int
	MonthDay     int
	TriggerMode  string
	LeadWorkdays int
	NextRunSlot  *int
	Enabled      *bool
}

// TaskTemplateChecklistItem defines one checklist item stored inside a task template.
type TaskTemplateChecklistItem struct {
	Title      string `json:"title"`
	RoleHint   string `json:"roleHint,omitempty"`
	DueOffDays *int   `json:"dueOffDays,omitempty"`
}

// TaskTemplateTaskSpec defines a root task or subtask node inside a task template.
type TaskTemplateTaskSpec struct {
	Key              string                      `json:"key"`
	ParentKey        string                      `json:"parentKey,omitempty"`
	Title            string                      `json:"title"`
	Description      string                      `json:"description,omitempty"`
	Priority         string                      `json:"priority,omitempty"`
	ItemType         string                      `json:"itemType,omitempty"`
	DurationHalfDays int                         `json:"durationHalfDays"`
	AllocationPct    int                         `json:"allocationPct,omitempty"`
	RoleHint         string                      `json:"roleHint,omitempty"`
	DriveProgress    bool                        `json:"driveProgress,omitempty"`
	Checklist        []TaskTemplateChecklistItem `json:"checklist,omitempty"`
}

// TaskTemplateDepSpec defines an internal dependency between two task nodes in a template.
type TaskTemplateDepSpec struct {
	PredKey     string `json:"predKey"`
	SuccKey     string `json:"succKey"`
	DepType     string `json:"depType"`
	LagHalfDays int    `json:"lagHalfDays"`
}

// TaskTemplatePayload is the structured JSON stored in phg_task_templates.payload_json.
type TaskTemplatePayload struct {
	RootTask     TaskTemplateTaskSpec   `json:"rootTask"`
	Subtasks     []TaskTemplateTaskSpec `json:"subtasks,omitempty"`
	Dependencies []TaskTemplateDepSpec  `json:"dependencies,omitempty"`
}

// TaskTemplate represents a persisted workspace-level reusable task template.
type TaskTemplate struct {
	ID             string              `json:"id"`
	WorkspaceID    string              `json:"workspaceId"`
	Name           string              `json:"name"`
	Category       string              `json:"category,omitempty"`
	Description    string              `json:"description,omitempty"`
	Payload        TaskTemplatePayload `json:"payload"`
	TaskCount      int                 `json:"taskCount"`
	ChecklistCount int                 `json:"checklistCount"`
	CreatedBy      string              `json:"createdBy"`
	CreatedAtMs    int64               `json:"createdAtMs"`
	UpdatedAtMs    int64               `json:"updatedAtMs"`
}

// CreateTaskTemplateCmd creates a workspace task template directly from a specification.
type CreateTaskTemplateCmd struct {
	WorkspaceID string
	Name        string
	Category    string
	Description string
	Payload     TaskTemplatePayload
}

// UpdateTaskTemplateCmd patches an existing workspace task template.
type UpdateTaskTemplateCmd struct {
	WorkspaceID string
	TemplateID  string
	Name        *string
	Category    *string
	Description *string
	Payload     *TaskTemplatePayload
}

// SaveTaskAsTemplateCmd snapshots an existing task subtree (with checklists & internal deps) into a workspace template.
type SaveTaskAsTemplateCmd struct {
	ProjectID   string
	TaskID      string
	Name        string
	Category    string
	Description string
}

// ApplyTaskTemplateCmd instantiates a workspace task template into a target project.
type ApplyTaskTemplateCmd struct {
	ProjectID    string
	TemplateID   string
	ParentTaskID *string
	MilestoneID  *string
	AssigneeID   *string
	StartSlot    *int
	TitlePrefix  string
}

// ApplyTaskTemplateResult summarizes the tasks, checklists and dependencies created from a template.
type ApplyTaskTemplateResult struct {
	TemplateID            string   `json:"templateId"`
	RootTaskID            string   `json:"rootTaskId"`
	CreatedTaskIDs        []string `json:"createdTaskIds"`
	CreatedDepCount       int      `json:"createdDepCount"`
	CreatedChecklistCount int      `json:"createdChecklistCount"`
	NewRev                int64    `json:"newRev"`
}

// ============================================================================
// Validation & Monotonic Prefixed ID Helpers
// ============================================================================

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

func containsUnsafeMultiline(s string) bool {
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

func validateShortTitle(raw string, maxRunes int, fieldLabel string) (string, error) {
	clean := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(clean)
	if n < 1 || n > maxRunes || containsControlOrBidi(clean) {
		return "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEXT_FIELD", fieldLabel+"长度须在 1.."+itoa(maxRunes)+" 字符之间且不含非法控制字符")
	}
	return clean, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

const crockfordLower = "0123456789abcdefghjkmnpqrstvwxyz"

var (
	localIDMu     sync.Mutex
	localIDLastMs uint64
	localIDRand52 uint64
)

// newPrefixedID produces a 24-character time-ordered Crockford-Base32 ID matching PhaseGrid's ID format
// for module-owned tables whose prefix is not among the 14 frozen core prefixes.
func newPrefixedID(prefix string) string {
	nowMs := uint64(time.Now().UTC().UnixMilli())
	localIDMu.Lock()
	if nowMs > localIDLastMs || localIDLastMs-nowMs > 2000 {
		var buf [8]byte
		_, _ = rand.Read(buf[:])
		localIDRand52 = binary.BigEndian.Uint64(buf[:]) & ((1 << 51) - 1)
		localIDLastMs = nowMs
	} else {
		localIDRand52++
		nowMs = localIDLastMs
	}
	ts48 := nowMs & ((1 << 48) - 1)
	r52 := localIDRand52
	localIDMu.Unlock()

	var out [24]byte
	copy(out[0:3], prefix)
	out[3] = '_'
	for i := 0; i < 9; i++ {
		shift := uint(43 - i*5)
		out[4+i] = crockfordLower[(ts48>>shift)&0x1F]
	}
	cross := ((ts48 & 0x07) << 2) | ((r52 >> 50) & 0x03)
	out[13] = crockfordLower[cross&0x1F]
	for i := 0; i < 10; i++ {
		shift := uint(45 - i*5)
		out[14+i] = crockfordLower[(r52>>shift)&0x1F]
	}
	return string(out[:])
}
