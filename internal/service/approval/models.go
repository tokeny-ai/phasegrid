package approval

import (
	"encoding/json"

	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
)

// Configurable approval action enums (D09 §4.10), shared with gated services through ext.
const (
	ActionProjectComplete  = ext.ApprovalActionProjectComplete
	ActionProjectDelete    = ext.ApprovalActionProjectDelete
	ActionMilestoneSignoff = ext.ApprovalActionMilestoneSignoff
	ActionBaselineReset    = ext.ApprovalActionBaselineReset
	ActionPlanChange       = ext.ApprovalActionPlanChange
	ActionTimesheetSubmit  = ext.ApprovalActionTimesheetSubmit
)

// AllActions defines the canonical display order for workspace policy configuration.
var AllActions = []string{
	ActionProjectComplete,
	ActionProjectDelete,
	ActionMilestoneSignoff,
	ActionBaselineReset,
	ActionPlanChange,
	ActionTimesheetSubmit,
}

// Approver rule enums.
const (
	RuleSpecificUsers   = "specific_users"
	RuleWorkspaceAdmins = "workspace_admins"
	RuleProjectOwner    = "project_owner"
)

// Request status enums.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"
)

// Step status enums.
const (
	StepWaiting   = "waiting"
	StepPending   = "pending"
	StepApproved  = "approved"
	StepRejected  = "rejected"
	StepCancelled = "cancelled"
)

// Decision enums.
const (
	DecisionApproved = "approved"
	DecisionRejected = "rejected"
)

// List scope enums.
const (
	ScopePendingMe = "pending_me"
	ScopeMine      = "mine"
	ScopeAll       = "all"
)

// Error codes for Approval operations.
const (
	CodeInvalidInput = "PHG_APPROVAL_INVALID_INPUT"
	CodeNotFound     = "PHG_APPROVAL_NOT_FOUND"
	CodeConflict     = "PHG_APPROVAL_CONFLICT"
	CodeForbidden    = "PHG_APPROVAL_FORBIDDEN"
)

// Bounds.
const (
	MaxPolicySteps  = 5
	MaxTitleRunes   = 200
	MaxSummaryRunes = 2000
	MaxCommentRunes = 1000
)

// IsValidAction reports whether a is one of the 6 supported approval actions.
func IsValidAction(a string) bool {
	switch a {
	case ActionProjectComplete, ActionProjectDelete, ActionMilestoneSignoff,
		ActionBaselineReset, ActionPlanChange, ActionTimesheetSubmit:
		return true
	default:
		return false
	}
}

// IsValidApproverRule reports whether r is a supported approver resolution rule.
func IsValidApproverRule(r string) bool {
	switch r {
	case RuleSpecificUsers, RuleWorkspaceAdmins, RuleProjectOwner:
		return true
	default:
		return false
	}
}

// IsValidStatus reports whether st is a supported request status.
func IsValidStatus(st string) bool {
	switch st {
	case StatusPending, StatusApproved, StatusRejected, StatusCancelled:
		return true
	default:
		return false
	}
}

// PolicyStepSpec defines one sequential stage in a workspace approval policy.
type PolicyStepSpec struct {
	StepOrder       int      `json:"stepOrder"`
	Name            string   `json:"name"`
	ApproverRule    string   `json:"approverRule"`
	ApproverUserIDs []string `json:"approverUserIds"`
}

// PolicyDTO represents the persisted or default workspace approval policy for one action.
type PolicyDTO struct {
	ID             string           `json:"id"`
	TenantID       string           `json:"tenantId"`
	WorkspaceID    string           `json:"workspaceId"`
	Action         string           `json:"action"`
	Enabled        bool             `json:"enabled"`
	ApproverRule   string           `json:"approverRule"`
	Steps          []PolicyStepSpec `json:"steps"`
	UpdatedBy      string           `json:"updatedBy,omitempty"`
	CreatedAtMs    int64            `json:"createdAtMs,omitempty"`
	UpdatedAtMs    int64            `json:"updatedAtMs,omitempty"`
	PendingCount   int              `json:"pendingCount"`
	CancelledCount int              `json:"cancelledCount,omitempty"`
}

// UpsertPolicyCmd creates or updates a workspace policy for one action.
type UpsertPolicyCmd struct {
	WorkspaceID     string
	ProjectID       string
	Action          string
	Enabled         bool
	CancelPending   bool
	ApproverRule    string
	ApproverUserIDs []string
	Steps           []PolicyStepSpec
}

// ApproverUserDTO provides display metadata for a resolved approver.
type ApproverUserDTO struct {
	UserID      string `json:"userId"`
	DisplayName string `json:"displayName"`
	AvatarColor string `json:"avatarColor"`
}

// StepDTO represents one sequential stage on an approval request.
type StepDTO struct {
	ID            string            `json:"id"`
	RequestID     string            `json:"requestId"`
	StepOrder     int               `json:"stepOrder"`
	Name          string            `json:"name"`
	ApproverIDs   []string          `json:"approverIds"`
	Approvers     []ApproverUserDTO `json:"approvers"`
	Status        string            `json:"status"`
	DecidedBy     string            `json:"decidedBy,omitempty"`
	DecidedByName string            `json:"decidedByName,omitempty"`
	Comment       string            `json:"comment"`
	DecidedAtMs   int64             `json:"decidedAtMs"`
}

// RequestDTO represents a hydrated approval request with all sequential stages.
type RequestDTO struct {
	ID                   string          `json:"id"`
	TenantID             string          `json:"tenantId"`
	WorkspaceID          string          `json:"workspaceId"`
	ProjectID            string          `json:"projectId"`
	ProjectCode          string          `json:"projectCode,omitempty"`
	ProjectName          string          `json:"projectName,omitempty"`
	Action               string          `json:"action"`
	TargetType           string          `json:"targetType"`
	TargetID             string          `json:"targetId"`
	Title                string          `json:"title"`
	Summary              string          `json:"summary"`
	Payload              json.RawMessage `json:"payload"`
	RequesterID          string          `json:"requesterId"`
	RequesterName        string          `json:"requesterName,omitempty"`
	RequesterAvatarColor string          `json:"requesterAvatarColor,omitempty"`
	Status               string          `json:"status"`
	CurrentStep          int             `json:"currentStep"`
	TotalSteps           int             `json:"totalSteps"`
	Executed             bool            `json:"executed"`
	ExecutionNote        string          `json:"executionNote"`
	ExecutionError       string          `json:"executionError,omitempty"`
	CreatedAtMs          int64           `json:"createdAtMs"`
	UpdatedAtMs          int64           `json:"updatedAtMs"`
	DecidedAtMs          int64           `json:"decidedAtMs"`
	Steps                []StepDTO       `json:"steps"`
	CanDecide            bool            `json:"canDecide"`
	CanCancel            bool            `json:"canCancel"`
}

// SubmitRequestCmd initiates a new approval request.
type SubmitRequestCmd struct {
	WorkspaceID          string
	ProjectID            string
	Action               string
	TargetType           string
	TargetID             string
	Title                string
	Summary              string
	Payload              json.RawMessage
	ApproverUserIDs      []string // Optional fallback when no enabled policy exists
	RequireEnabledPolicy bool     // If true, rejects when policy is disabled
}

// DecideCmd approves or rejects the active step of an approval request.
type DecideCmd struct {
	WorkspaceID string
	RequestID   string
	Decision    string // approved | rejected
	Comment     string
}

// DelegateCmd transfers pending step approval to another active workspace member.
type DelegateCmd struct {
	WorkspaceID  string
	RequestID    string
	TargetUserID string
	Comment      string
}
