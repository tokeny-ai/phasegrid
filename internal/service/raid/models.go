package raid

import (
	"regexp"
	"strings"
)

// RAID item type enums (D09 §4.8).
const (
	TypeRisk       = "risk"
	TypeIssue      = "issue"
	TypeAssumption = "assumption"
	TypeDecision   = "decision"
)

// RAID level enums auto-computed from score = probability * impact.
const (
	LevelLow      = "low"
	LevelMedium   = "medium"
	LevelHigh     = "high"
	LevelCritical = "critical"
)

// RAID lifecycle status enums.
const (
	StatusIdentified       = "identified"
	StatusMitigating       = "mitigating"
	StatusClosed           = "closed"
	StatusEscalatedToIssue = "escalated_to_issue"
)

// Error codes for RAID operations.
const (
	CodeInvalidInput   = "PHG_RAID_INVALID_INPUT"
	CodeNotFound       = "PHG_RAID_NOT_FOUND"
	CodeConflict       = "PHG_RAID_CONFLICT"
	CodeServiceUnavail = "PHG_RAID_SERVICE_UNAVAILABLE"
)

// Input bounds.
const (
	MaxTitleRunes       = 200
	MaxDescriptionRunes = 4000
	MaxMitigationRunes  = 4000
	MaxTriggerRunes     = 1000
)

var isoDateRegex = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// IsValidType reports whether t is a supported RAID item_type.
func IsValidType(t string) bool {
	switch t {
	case TypeRisk, TypeIssue, TypeAssumption, TypeDecision:
		return true
	default:
		return false
	}
}

// IsValidStatus reports whether st is a supported RAID status.
func IsValidStatus(st string) bool {
	switch st {
	case StatusIdentified, StatusMitigating, StatusClosed, StatusEscalatedToIssue:
		return true
	default:
		return false
	}
}

// IsValidLevel reports whether lv is a supported RAID level.
func IsValidLevel(lv string) bool {
	switch lv {
	case LevelLow, LevelMedium, LevelHigh, LevelCritical:
		return true
	default:
		return false
	}
}

// ComputeLevel maps score = probability * impact (1..25) to low/medium/high/critical:
//   - 1..4   -> low
//   - 5..9   -> medium
//   - 10..15 -> high
//   - 16..25 -> critical
func ComputeLevel(probability, impact int) (int, string) {
	score := probability * impact
	switch {
	case score >= 16:
		return score, LevelCritical
	case score >= 10:
		return score, LevelHigh
	case score >= 5:
		return score, LevelMedium
	default:
		return score, LevelLow
	}
}

// SeverityToProbImpact maps CPM RiskRadar finding severity to canonical 5x5 matrix coordinates
// whose computed level matches the severity 1:1.
func SeverityToProbImpact(severity string) (prob int, impact int) {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return 4, 5 // score 20 -> critical
	case "high":
		return 3, 4 // score 12 -> high
	case "medium":
		return 3, 3 // score 9 -> medium
	default:
		return 2, 2 // score 4 -> low
	}
}

// ItemDTO represents a hydrated RAID register record returned by API and service calls.
type ItemDTO struct {
	ID                  string `json:"id"`
	TenantID            string `json:"tenantId"`
	WorkspaceID         string `json:"workspaceId"`
	ProjectID           string `json:"projectId"`
	ItemType            string `json:"itemType"`
	Title               string `json:"title"`
	Description         string `json:"description"`
	Probability         int    `json:"probability"`
	Impact              int    `json:"impact"`
	Score               int    `json:"score"`
	Level               string `json:"level"`
	OwnerID             string `json:"ownerId"`
	OwnerName           string `json:"ownerName,omitempty"`
	OwnerAvatarColor    string `json:"ownerAvatarColor,omitempty"`
	Mitigation          string `json:"mitigation"`
	TriggerCondition    string `json:"triggerCondition"`
	Status              string `json:"status"`
	DueDate             string `json:"dueDate"`
	LinkedTaskID        string `json:"linkedTaskId"`
	LinkedTaskTitle     string `json:"linkedTaskTitle,omitempty"`
	LinkedMilestoneID   string `json:"linkedMilestoneId"`
	LinkedMilestoneName string `json:"linkedMilestoneName,omitempty"`
	SourceRuleCode      string `json:"sourceRuleCode"`
	EscalatedIssueID    string `json:"escalatedIssueId,omitempty"`
	EscalatedFromRiskID string `json:"escalatedFromRiskId,omitempty"`
	CreatedBy           string `json:"createdBy"`
	CreatedByName       string `json:"createdByName,omitempty"`
	CreatedAtMs         int64  `json:"createdAtMs"`
	UpdatedAtMs         int64  `json:"updatedAtMs"`
}

// ListFilter filters RAID items within a project.
type ListFilter struct {
	ItemType string
	Status   string
	Level    string
	OwnerID  string
	Query    string
}

// CreateCmd creates a new RAID register item.
type CreateCmd struct {
	ProjectID         string
	ItemType          string
	Title             string
	Description       string
	Probability       int
	Impact            int
	OwnerID           string
	Mitigation        string
	TriggerCondition  string
	Status            string
	DueDate           string
	LinkedTaskID      string
	LinkedMilestoneID string
	SourceRuleCode    string
}

// UpdateCmd patches an existing RAID register item.
type UpdateCmd struct {
	ProjectID         string
	RAIDID            string
	ItemType          *string
	Title             *string
	Description       *string
	Probability       *int
	Impact            *int
	OwnerID           *string
	Mitigation        *string
	TriggerCondition  *string
	Status            *string
	DueDate           *string
	LinkedTaskID      *string
	LinkedMilestoneID *string
}

// MatrixOpts controls 5x5 probability x impact aggregation.
type MatrixOpts struct {
	ItemType      string
	IncludeClosed bool
	TopRiskLimit  int
}

// MatrixCell is one coordinate (probability 1..5, impact 1..5) in the 5x5 matrix.
type MatrixCell struct {
	Probability int      `json:"probability"`
	Impact      int      `json:"impact"`
	Score       int      `json:"score"`
	Level       string   `json:"level"`
	Count       int      `json:"count"`
	ItemIDs     []string `json:"itemIds"`
}

// MatrixSummaryDTO is the 5x5 matrix plus project RAID summary counts and Top Risks.
type MatrixSummaryDTO struct {
	ProjectID  string         `json:"projectId"`
	TotalCount int            `json:"totalCount"`
	OpenCount  int            `json:"openCount"`
	ByType     map[string]int `json:"byType"`
	ByLevel    map[string]int `json:"byLevel"`
	ByStatus   map[string]int `json:"byStatus"`
	Cells      []MatrixCell   `json:"cells"`
	TopRisks   []ItemDTO      `json:"topRisks"`
}

// EscalateResult contains both the updated risk and the newly created issue.
type EscalateResult struct {
	Risk  ItemDTO `json:"risk"`
	Issue ItemDTO `json:"issue"`
}

// RevertEscalateCmd reverts an escalated risk back to mitigating and deletes or closes its linked issue.
type RevertEscalateCmd struct {
	ProjectID   string
	RAIDID      string
	DeleteIssue bool
}

// RevertEscalateResult returns the reverted risk and affected linked issue (if any).
type RevertEscalateResult struct {
	Risk        ItemDTO  `json:"risk"`
	LinkedIssue *ItemDTO `json:"linkedIssue,omitempty"`
}

// CreateMitigationTaskCmd optionally customizes the generated mitigation task.
type CreateMitigationTaskCmd struct {
	ProjectID        string
	RAIDID           string
	Title            string
	DurationHalfDays int
	Priority         string
	AssigneeID       string
	MilestoneID      string
	Replace          bool
}

// CreateMitigationTaskResult returns the updated RAID item and the created project task delta.
type CreateMitigationTaskResult struct {
	Item   ItemDTO `json:"item"`
	TaskID string  `json:"taskId"`
	NewRev int64   `json:"newRev"`
}

// FromAuditCmd imports one or more live CPM RiskRadar audit findings into the RAID register.
type FromAuditCmd struct {
	ProjectID string
	RuleCode  string
	TargetID  string
	OwnerID   string
	ImportAll bool
}

// FromAuditResult returns the imported RAID risk item(s).
type FromAuditResult struct {
	Item         *ItemDTO  `json:"item,omitempty"`
	Items        []ItemDTO `json:"items"`
	SkippedCount int       `json:"skippedCount"`
}
