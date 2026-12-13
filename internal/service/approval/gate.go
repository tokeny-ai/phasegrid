package approval

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

var _ ext.ApprovalGate = (*Service)(nil)

// planChangeHoldMs keeps a proposal under review confirmable while its approval is pending: the AI confirm
// window is minutes long, far shorter than a human approval round. The base-rev check at confirm time still
// rejects a plan the project has drifted away from.
const planChangeHoldMs int64 = 7 * 24 * 60 * 60 * 1000

type approvedExecutionKey struct{}

// withApprovedExecution marks ctx as the execution of a finally approved request. The key is unexported so only
// this package's executor can mint it; RequireApproval still re-verifies and claims the request row.
func withApprovedExecution(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, approvedExecutionKey{}, requestID)
}

func approvedExecutionFrom(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(approvedExecutionKey{}).(string)
	return id, ok && id != ""
}

// RequireApproval implements ext.ApprovalGate (see its contract). It runs inside the caller's transaction, so the
// pending request is created atomically with the caller's validation and the approved claim rolls back with a
// failed action.
func (s *Service) RequireApproval(ctx context.Context, rc reqctx.RequestContext, t ext.ApprovalTarget) (bool, error) {
	if reqID, ok := approvedExecutionFrom(ctx); ok {
		if err := s.claimApprovedExecution(ctx, rc.TenantID, reqID, t); err != nil {
			return false, err
		}
		return true, nil
	}
	required, _, err := s.CheckPolicyRequired(ctx, rc, t.WorkspaceID, t.Action)
	if err != nil || !required {
		return false, err
	}
	existing, err := s.findPendingRequest(ctx, rc, t)
	if err != nil {
		return false, err
	}
	if existing != nil {
		return false, &ext.ApprovalPendingError{RequestID: existing.ID, Request: existing}
	}
	payload, err := json.Marshal(t.Payload)
	if err != nil {
		return false, err
	}
	req, err := s.SubmitRequest(ctx, rc, SubmitRequestCmd{
		WorkspaceID:          t.WorkspaceID,
		ProjectID:            t.ProjectID,
		Action:               t.Action,
		TargetType:           t.TargetType,
		TargetID:             t.TargetID,
		Title:                t.Title,
		Summary:              t.Summary,
		Payload:              payload,
		RequireEnabledPolicy: true,
	})
	if err != nil {
		return false, err
	}
	return false, &ext.ApprovalPendingError{RequestID: req.ID, Request: req}
}

// claimApprovedExecution verifies the approved request matches the action being executed and flips executed
// 0 -> 1 so a second execution (e.g. two concurrent final approvals) cannot run the action again.
func (s *Service) claimApprovedExecution(ctx context.Context, tenantID, requestID string, t ext.ApprovalTarget) error {
	var action, workspaceID, targetID string
	err := s.db.QueryRowContext(ctx, `
		SELECT action, workspace_id, target_id FROM phg_approval_requests
		WHERE tenant_id = ? AND id = ?`,
		tenantID, requestID).Scan(&action, &workspaceID, &targetID)
	if err != nil && !errors.Is(err, db.ErrNoRows) {
		return err
	}
	if err != nil || action != t.Action || workspaceID != t.WorkspaceID || targetID != t.TargetID {
		return errs.New(CodeConflict, http.StatusConflict, "APPROVAL_EXECUTION_MISMATCH", "审批单与待执行的操作不一致，已拒绝执行")
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE phg_approval_requests SET executed = 1, updated_at_ms = ?
		WHERE tenant_id = ? AND id = ? AND status = ? AND executed = 0`,
		s.nowMs(), tenantID, requestID, StatusApproved)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errs.New(CodeConflict, http.StatusConflict, "APPROVAL_ALREADY_EXECUTED", "该审批单已执行或尚未通过，不能重复执行")
	}
	return nil
}

// findPendingRequest returns the open request for the same governed target so repeated attempts do not pile up
// duplicate approvals.
func (s *Service) findPendingRequest(ctx context.Context, rc reqctx.RequestContext, t ext.ApprovalTarget) (*RequestDTO, error) {
	var reqID string
	err := s.db.QueryRowContext(ctx, `
		SELECT id FROM phg_approval_requests
		WHERE tenant_id = ? AND workspace_id = ? AND action = ? AND target_id = ? AND status = ?
		ORDER BY created_at_ms DESC, id DESC LIMIT 1`,
		rc.TenantID, t.WorkspaceID, t.Action, t.TargetID, StatusPending).Scan(&reqID)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	wsRole, err := s.authorizeWorkspace(ctx, rc, t.WorkspaceID, "")
	if err != nil {
		return nil, err
	}
	return s.loadHydratedRequest(ctx, rc, t.WorkspaceID, reqID, wsRole)
}

// planChangePayload is the server-side snapshot an approver reviews for a plan change; nothing in it comes
// from the requester.
type planChangePayload struct {
	ProposalID  string           `json:"proposalId"`
	PayloadHash string           `json:"payloadHash"`
	DryRunDiff  json.RawMessage  `json:"dryRunDiff"`
	Changes     []planChangeLine `json:"changes"`
}

type planChangeLine struct {
	Op      string `json:"op"`
	Summary string `json:"summary"`
}

// snapshotPlanChangeProposalInTx loads the referenced pending proposal of the same tenant/workspace/project and
// returns the payload stored on the approval request: its own dry-run diff, change list and payload hash.
func (s *Service) snapshotPlanChangeProposalInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, projectID, proposalID string, now int64) (string, error) {
	var wsID, status, diffJSON, payloadHash, planJSON string
	var expMs int64
	err := tx.QueryRowContext(ctx, `
		SELECT workspace_id, status, expires_at_ms, dry_run_diff_json, payload_hash, plan_payload_json
		FROM phg_ai_proposals
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, proposalID).Scan(&wsID, &status, &expMs, &diffJSON, &payloadHash, &planJSON)
	if err != nil && !errors.Is(err, db.ErrNoRows) {
		return "", err
	}
	if err != nil || wsID != workspaceID {
		return "", errs.New(CodeNotFound, http.StatusNotFound, "PROPOSAL_NOT_FOUND", "关联的排期提案不存在或不属于该项目")
	}
	if status != "pending" || now > expMs {
		return "", errs.New(CodeConflict, http.StatusConflict, "PROPOSAL_NOT_PENDING", "关联的排期提案已失效或已处理，请重新生成提案后再提交")
	}
	diff := json.RawMessage(diffJSON)
	if !json.Valid(diff) {
		diff = json.RawMessage(`{}`)
	}
	var plan struct {
		Ops []planChangeLine `json:"ops"`
	}
	_ = json.Unmarshal([]byte(planJSON), &plan)
	changes := make([]planChangeLine, 0, len(plan.Ops))
	for _, op := range plan.Ops {
		if strings.TrimSpace(op.Summary) != "" {
			changes = append(changes, op)
		}
	}
	b, err := json.Marshal(planChangePayload{
		ProposalID:  proposalID,
		PayloadHash: payloadHash,
		DryRunDiff:  diff,
		Changes:     changes,
	})
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE phg_ai_proposals SET expires_at_ms = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND project_id = ? AND id = ? AND status = 'pending' AND expires_at_ms < ?`,
		now+planChangeHoldMs, now, tenantID, projectID, proposalID, now+planChangeHoldMs); err != nil {
		return "", err
	}
	return string(b), nil
}
