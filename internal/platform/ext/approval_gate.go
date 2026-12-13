package ext

import (
	"context"
	"errors"
	"net/http"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// ============================================================================
// 7. ApprovalGate (D09 §4.10)
// ============================================================================

// Governed actions a workspace approval policy can hold back.
const (
	ApprovalActionProjectComplete  = "project.complete"
	ApprovalActionProjectDelete    = "project.delete"
	ApprovalActionMilestoneSignoff = "milestone.signoff"
	ApprovalActionBaselineReset    = "baseline.reset"
	ApprovalActionPlanChange       = "plan.change"
	ApprovalActionTimesheetSubmit  = "timesheet.submit"
)

// ApprovalTarget describes the governed action a service is about to perform.
type ApprovalTarget struct {
	WorkspaceID string
	ProjectID   string
	Action      string
	TargetType  string
	TargetID    string
	Title       string
	Summary     string
	Payload     map[string]any
}

// ApprovalGate lets core services defer governed actions to the approval workflow without importing it.
//
// RequireApproval must run inside the caller's write transaction (carried by ctx), after the action has been
// validated and right before it mutates anything. It reports:
//   - approved=true when ctx is the execution of the finally approved request for exactly this action and target;
//     the request is claimed in the same transaction so the action runs once;
//   - approved=false, nil when no enabled policy covers the action (behaviour unchanged);
//   - an *ApprovalPendingError after creating (or reusing) the pending request. The caller must then commit
//     without mutating, so the request persists, and return that error.
type ApprovalGate interface {
	RequireApproval(ctx context.Context, rc reqctx.RequestContext, target ApprovalTarget) (approved bool, err error)
}

// ApprovalPendingError reports that a governed action was turned into a pending approval request.
type ApprovalPendingError struct {
	RequestID string
	// Request is the hydrated approval request returned to HTTP callers (202 Accepted).
	Request any
}

func (e *ApprovalPendingError) Error() string { return e.appError().Error() }

// Unwrap exposes a structured AppError so callers that only know AppError (MCP tools, generic handlers)
// still report a clear, non-500 outcome.
func (e *ApprovalPendingError) Unwrap() error { return e.appError() }

func (e *ApprovalPendingError) appError() *errs.AppError {
	return errs.New("PHG_APPROVAL_REQUIRED", http.StatusConflict, "APPROVAL_REQUIRED",
		"该操作已启用审批策略，已提交审批申请，审批通过后自动执行").WithDetail("approvalRequestId", e.RequestID)
}

// AsApprovalPending extracts the pending-approval outcome from err.
func AsApprovalPending(err error) (*ApprovalPendingError, bool) {
	var pending *ApprovalPendingError
	if errors.As(err, &pending) && pending != nil {
		return pending, true
	}
	return nil, false
}

// TimesheetApprovalTargetID is the approval target of one user's weekly timesheet submission.
func TimesheetApprovalTargetID(userID, weekStart string) string {
	return userID + "@" + weekStart
}
