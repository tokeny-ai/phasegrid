package events

// Governance module domain event types (D09 §4.8 RAID register & §4.10 configurable approvals).
const (
	RAIDCreated       = "raid.created"       // Payload RAIDEventPayload
	RAIDUpdated       = "raid.updated"       // Payload RAIDEventPayload
	ApprovalRequested = "approval.requested" // Payload ApprovalEventPayload
	ApprovalDecided   = "approval.decided"   // Payload ApprovalEventPayload

	TargetRAID     = "raid"
	TargetApproval = "approval"
)

// RAIDEventPayload describes a created or updated RAID register entry.
type RAIDEventPayload struct {
	RAIDID            string `json:"raidId"`
	Kind              string `json:"kind"`     // risk | issue | assumption | decision
	ItemType          string `json:"itemType"` // mirrors Kind
	Title             string `json:"title"`
	Level             string `json:"level"`
	Probability       int    `json:"probability"`
	Impact            int    `json:"impact"`
	Status            string `json:"status"`
	OwnerID           string `json:"ownerId,omitempty"`
	LinkedTaskID      string `json:"linkedTaskId,omitempty"`
	LinkedMilestoneID string `json:"linkedMilestoneId,omitempty"`
	SourceRuleCode    string `json:"sourceRuleCode,omitempty"`
}

// ApprovalEventPayload describes a pending, escalated, delegated, or decided approval request.
type ApprovalEventPayload struct {
	RequestID   string   `json:"requestId"`
	Action      string   `json:"action"`
	ApproverIDs []string `json:"approverIds,omitempty"`
	RequesterID string   `json:"requesterId"`
	Decision    string   `json:"decision,omitempty"`
	Comment     string   `json:"comment,omitempty"`
	TargetType  string   `json:"targetType,omitempty"`
	TargetID    string   `json:"targetId,omitempty"`
}

func init() {
	AllTypes = append(AllTypes, RAIDCreated, RAIDUpdated, ApprovalRequested, ApprovalDecided)
}
