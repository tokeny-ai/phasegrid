package httpserver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/approval"
	"github.com/tokeny-ai/phasegrid/internal/service/raid"
)

func init() {
	RegisterModule(func(s *Server) {
		// RAID Register routes (D09 §4.8)
		s.handle("GET /api/v1/projects/{projectId}/raid", s.requireAuth("project:read", s.handleRAIDList))
		s.handle("POST /api/v1/projects/{projectId}/raid", s.requireAuth("task:write", s.handleRAIDCreate))
		s.handle("GET /api/v1/projects/{projectId}/raid/matrix", s.requireAuth("project:read", s.handleRAIDMatrix))
		s.handle("POST /api/v1/projects/{projectId}/raid/from-audit", s.requireAuth("task:write", s.handleRAIDFromAudit))
		s.handle("PATCH /api/v1/projects/{projectId}/raid/{raidId}", s.requireAuth("task:write", s.handleRAIDUpdate))
		s.handle("DELETE /api/v1/projects/{projectId}/raid/{raidId}", s.requireAuth("task:write", s.handleRAIDDelete))
		s.handle("POST /api/v1/projects/{projectId}/raid/{raidId}/escalate", s.requireAuth("task:write", s.handleRAIDEscalate))
		s.handle("POST /api/v1/projects/{projectId}/raid/{raidId}/revert-escalate", s.requireAuth("task:write", s.handleRAIDRevertEscalate))
		s.handle("POST /api/v1/projects/{projectId}/raid/{raidId}/create-task", s.requireAuth("task:write", s.handleRAIDCreateTask))

		// Configurable Approval Workflow routes (D09 §4.10)
		s.handle("GET /api/v1/workspaces/{workspaceId}/approval-policies", s.requireAuth("project:read", s.handleApprovalListPolicies))
		s.handle("PUT /api/v1/workspaces/{workspaceId}/approval-policies", s.requireAuth("workspace:admin", s.handleApprovalUpsertPolicy))
		s.handle("GET /api/v1/workspaces/{workspaceId}/approvals", s.requireAuth("project:read", s.handleApprovalListRequests))
		s.handle("POST /api/v1/workspaces/{workspaceId}/approvals", s.requireAuth("", s.handleApprovalSubmitRequest))
		s.handle("GET /api/v1/workspaces/{workspaceId}/approvals/{requestId}", s.requireAuth("project:read", s.handleApprovalGetRequest))
		s.handle("POST /api/v1/workspaces/{workspaceId}/approvals/{requestId}/decide", s.requireAuth("task:write", s.handleApprovalDecide))
		s.handle("POST /api/v1/workspaces/{workspaceId}/approvals/{requestId}/delegate", s.requireAuth("task:write", s.handleApprovalDelegate))
		s.handle("POST /api/v1/workspaces/{workspaceId}/approvals/{requestId}/cancel", s.requireAuth("", s.handleApprovalCancel))
		s.handle("POST /api/v1/workspaces/{workspaceId}/approvals/{requestId}/retry-execute", s.requireAuth("", s.handleApprovalRetryExecute))
	})
}

func (s *Server) raidSvc() (*raid.Service, error) {
	if s.deps.DB == nil {
		return nil, errs.New(raid.CodeServiceUnavail, http.StatusServiceUnavailable, "RAID_DB_UNAVAILABLE", "风险与问题服务未初始化数据库连接")
	}
	var audit ext.AuditLogger
	if s.deps.Governance != nil && s.deps.Governance.Audit != nil {
		audit = s.deps.Governance.Audit
	}
	// Guard against Go typed-nil interfaces when tests pass partial Deps.
	var authz raid.ProjectAuthorizer
	if s.deps.Auth != nil {
		authz = s.deps.Auth
	}
	var notifier raid.RoomBroadcastNotifier
	if s.deps.Collab != nil {
		notifier = s.deps.Collab
	}
	return raid.NewService(raid.Config{
		DB:           s.deps.DB,
		ProjectSvc:   s.deps.Project,
		Auth:         authz,
		RoomNotifier: notifier,
		Events:       s.deps.Events,
		Audit:        audit,
	}), nil
}

func (s *Server) approvalSvc() (*approval.Service, error) {
	if s.deps.DB == nil {
		return nil, errs.New("PHG_APPROVAL_UNAVAILABLE", http.StatusServiceUnavailable, "APPROVAL_DB_UNAVAILABLE", "审批服务未初始化数据库连接")
	}
	return s.newApprovalSvc(), nil
}

// newApprovalSvc builds the approval workflow; the timesheet service it executes approved submissions with
// uses it back as its gate.
func (s *Server) newApprovalSvc() *approval.Service {
	var audit ext.AuditLogger
	if s.deps.Governance != nil && s.deps.Governance.Audit != nil {
		audit = s.deps.Governance.Audit
	}
	var authz approval.ProjectAuthorizer
	if s.deps.Auth != nil {
		authz = s.deps.Auth
	}
	var notifier approval.RoomBroadcastNotifier
	if s.deps.Collab != nil {
		notifier = s.deps.Collab
	}
	var aiExec approval.ProposalExecutor
	if s.deps.AI != nil {
		aiExec = s.deps.AI
	}
	svc := approval.NewService(approval.Config{
		DB:           s.deps.DB,
		ProjectSvc:   s.deps.Project,
		Auth:         authz,
		AISvc:        aiExec,
		RoomNotifier: notifier,
		Events:       s.deps.Events,
		Audit:        audit,
	})
	svc.SetTimesheetSubmitter(s.newTimesheetSvc(svc))
	return svc
}

// writeGatedError answers 202 Accepted with the approval request when a governed action was submitted for
// approval instead of being performed; any other error uses the standard error envelope.
func writeGatedError(w http.ResponseWriter, r *http.Request, err error) {
	if pending, ok := ext.AsApprovalPending(err); ok {
		errs.WriteSuccess(w, r, http.StatusAccepted, map[string]any{"approvalRequired": true, "request": pending.Request})
		return
	}
	errs.WriteError(w, r, err)
}

func decodeOptionalGovJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return errs.New("PHG_PRJ_INVALID_INPUT", http.StatusBadRequest, "INVALID_JSON_BODY", "请求 JSON 格式不合法")
	}
	return nil
}

// ============================================================================
// RAID Handlers
// ============================================================================

func (s *Server) handleRAIDList(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	items, err := svc.List(r.Context(), rc, pid, raid.ListFilter{
		ItemType: q.Get("itemType"),
		Status:   q.Get("status"),
		Level:    q.Get("level"),
		OwnerID:  q.Get("ownerId"),
		Query:    q.Get("q"),
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRAIDCreate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ItemType          string `json:"itemType"`
		Title             string `json:"title"`
		Description       string `json:"description"`
		Probability       int    `json:"probability"`
		Impact            int    `json:"impact"`
		OwnerID           string `json:"ownerId"`
		Mitigation        string `json:"mitigation"`
		TriggerCondition  string `json:"triggerCondition"`
		Status            string `json:"status"`
		DueDate           string `json:"dueDate"`
		LinkedTaskID      string `json:"linkedTaskId"`
		LinkedMilestoneID string `json:"linkedMilestoneId"`
		SourceRuleCode    string `json:"sourceRuleCode"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	item, err := svc.Create(r.Context(), rc, raid.CreateCmd{
		ProjectID:         pid,
		ItemType:          body.ItemType,
		Title:             body.Title,
		Description:       body.Description,
		Probability:       body.Probability,
		Impact:            body.Impact,
		OwnerID:           body.OwnerID,
		Mitigation:        body.Mitigation,
		TriggerCondition:  body.TriggerCondition,
		Status:            body.Status,
		DueDate:           body.DueDate,
		LinkedTaskID:      body.LinkedTaskID,
		LinkedMilestoneID: body.LinkedMilestoneID,
		SourceRuleCode:    body.SourceRuleCode,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"item": item})
}

func (s *Server) handleRAIDUpdate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ItemType          *string `json:"itemType"`
		Title             *string `json:"title"`
		Description       *string `json:"description"`
		Probability       *int    `json:"probability"`
		Impact            *int    `json:"impact"`
		OwnerID           *string `json:"ownerId"`
		Mitigation        *string `json:"mitigation"`
		TriggerCondition  *string `json:"triggerCondition"`
		Status            *string `json:"status"`
		DueDate           *string `json:"dueDate"`
		LinkedTaskID      *string `json:"linkedTaskId"`
		LinkedMilestoneID *string `json:"linkedMilestoneId"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	item, err := svc.Update(r.Context(), rc, raid.UpdateCmd{
		ProjectID:         pid,
		RAIDID:            r.PathValue("raidId"),
		ItemType:          body.ItemType,
		Title:             body.Title,
		Description:       body.Description,
		Probability:       body.Probability,
		Impact:            body.Impact,
		OwnerID:           body.OwnerID,
		Mitigation:        body.Mitigation,
		TriggerCondition:  body.TriggerCondition,
		Status:            body.Status,
		DueDate:           body.DueDate,
		LinkedTaskID:      body.LinkedTaskID,
		LinkedMilestoneID: body.LinkedMilestoneID,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"item": item})
}

func (s *Server) handleRAIDDelete(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	if err := svc.Delete(r.Context(), rc, pid, r.PathValue("raidId")); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleRAIDMatrix(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "project:read"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	topLimit, _ := strconv.Atoi(q.Get("topLimit"))
	includeClosed := q.Get("includeClosed") == "1" || strings.EqualFold(q.Get("includeClosed"), "true")
	summary, err := svc.MatrixSummary(r.Context(), rc, pid, raid.MatrixOpts{
		ItemType:      q.Get("itemType"),
		IncludeClosed: includeClosed,
		TopRiskLimit:  topLimit,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, summary)
}

func (s *Server) handleRAIDEscalate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := svc.EscalateRiskToIssue(r.Context(), rc, pid, r.PathValue("raidId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, res)
}

func (s *Server) handleRAIDRevertEscalate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		DeleteIssue bool `json:"deleteIssue"`
	}
	if err := decodeOptionalGovJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := svc.RevertEscalate(r.Context(), rc, raid.RevertEscalateCmd{
		ProjectID:   pid,
		RAIDID:      r.PathValue("raidId"),
		DeleteIssue: body.DeleteIssue,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, res)
}

func (s *Server) handleRAIDCreateTask(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Title            string `json:"title"`
		DurationHalfDays int    `json:"durationHalfDays"`
		Priority         string `json:"priority"`
		AssigneeID       string `json:"assigneeId"`
		MilestoneID      string `json:"milestoneId"`
		Replace          bool   `json:"replace"`
	}
	if err := decodeOptionalGovJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := svc.CreateMitigationTask(r.Context(), rc, raid.CreateMitigationTaskCmd{
		ProjectID:        pid,
		RAIDID:           r.PathValue("raidId"),
		Title:            body.Title,
		DurationHalfDays: body.DurationHalfDays,
		Priority:         body.Priority,
		AssigneeID:       body.AssigneeID,
		MilestoneID:      body.MilestoneID,
		Replace:          body.Replace,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, res)
}

func (s *Server) handleRAIDFromAudit(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	pid := r.PathValue("projectId")
	if s.deps.Auth != nil {
		if _, _, err := s.deps.Auth.AuthorizeProjectAccess(r.Context(), rc, pid, "task:write"); err != nil {
			errs.WriteError(w, r, err)
			return
		}
	}
	svc, err := s.raidSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		RuleCode  string `json:"ruleCode"`
		TargetID  string `json:"targetId"`
		OwnerID   string `json:"ownerId"`
		ImportAll bool   `json:"importAll"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	res, err := svc.RegisterFromAuditFinding(r.Context(), rc, raid.FromAuditCmd{
		ProjectID: pid,
		RuleCode:  body.RuleCode,
		TargetID:  body.TargetID,
		OwnerID:   body.OwnerID,
		ImportAll: body.ImportAll,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, res)
}

// ============================================================================
// Approval Handlers
// ============================================================================

func (s *Server) handleApprovalListPolicies(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	list, err := svc.ListPolicies(r.Context(), rc, r.PathValue("workspaceId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"policies": list})
}

func (s *Server) handleApprovalUpsertPolicy(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ProjectID       string                    `json:"projectId"`
		Action          string                    `json:"action"`
		Enabled         bool                      `json:"enabled"`
		CancelPending   bool                      `json:"cancelPending"`
		ApproverRule    string                    `json:"approverRule"`
		ApproverUserIDs []string                  `json:"approverUserIds"`
		Steps           []approval.PolicyStepSpec `json:"steps"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	pol, err := svc.UpsertPolicy(r.Context(), rc, approval.UpsertPolicyCmd{
		WorkspaceID:     r.PathValue("workspaceId"),
		ProjectID:       body.ProjectID,
		Action:          body.Action,
		Enabled:         body.Enabled,
		CancelPending:   body.CancelPending,
		ApproverRule:    body.ApproverRule,
		ApproverUserIDs: body.ApproverUserIDs,
		Steps:           body.Steps,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"policy":         pol,
		"pendingCount":   pol.PendingCount,
		"cancelledCount": pol.CancelledCount,
	})
}

func (s *Server) handleApprovalListRequests(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	q := r.URL.Query()
	list, err := svc.ListRequests(r.Context(), rc, r.PathValue("workspaceId"), q.Get("scope"), q.Get("status"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"requests": list})
}

func (s *Server) handleApprovalSubmitRequest(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		ProjectID            string          `json:"projectId"`
		Action               string          `json:"action"`
		TargetType           string          `json:"targetType"`
		TargetID             string          `json:"targetId"`
		Title                string          `json:"title"`
		Summary              string          `json:"summary"`
		Payload              json.RawMessage `json:"payload"`
		ApproverUserIDs      []string        `json:"approverUserIds"`
		RequireEnabledPolicy bool            `json:"requireEnabledPolicy"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	reqDTO, err := svc.SubmitRequest(r.Context(), rc, approval.SubmitRequestCmd{
		WorkspaceID:          r.PathValue("workspaceId"),
		ProjectID:            body.ProjectID,
		Action:               body.Action,
		TargetType:           body.TargetType,
		TargetID:             body.TargetID,
		Title:                body.Title,
		Summary:              body.Summary,
		Payload:              body.Payload,
		ApproverUserIDs:      body.ApproverUserIDs,
		RequireEnabledPolicy: body.RequireEnabledPolicy,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusCreated, map[string]any{"request": reqDTO})
}

func (s *Server) handleApprovalGetRequest(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	reqDTO, err := svc.GetRequest(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("requestId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"request": reqDTO})
}

func (s *Server) handleApprovalDecide(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		Decision string `json:"decision"`
		Comment  string `json:"comment"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	reqDTO, err := svc.DecideStep(r.Context(), rc, approval.DecideCmd{
		WorkspaceID: r.PathValue("workspaceId"),
		RequestID:   r.PathValue("requestId"),
		Decision:    body.Decision,
		Comment:     body.Comment,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"request": reqDTO})
}

func (s *Server) handleApprovalDelegate(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct {
		TargetUserID string `json:"targetUserId"`
		Comment      string `json:"comment"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	reqDTO, err := svc.DelegateStep(r.Context(), rc, approval.DelegateCmd{
		WorkspaceID:  r.PathValue("workspaceId"),
		RequestID:    r.PathValue("requestId"),
		TargetUserID: body.TargetUserID,
		Comment:      body.Comment,
	})
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"request": reqDTO})
}

func (s *Server) handleApprovalCancel(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	reqDTO, err := svc.CancelRequest(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("requestId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"request": reqDTO})
}

func (s *Server) handleApprovalRetryExecute(w http.ResponseWriter, r *http.Request, rc reqctx.RequestContext) {
	svc, err := s.approvalSvc()
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	var body struct{}
	if err := decodeOptionalGovJSON(w, r, &body); err != nil {
		errs.WriteError(w, r, err)
		return
	}
	reqDTO, err := svc.RetryExecute(r.Context(), rc, r.PathValue("workspaceId"), r.PathValue("requestId"))
	if err != nil {
		errs.WriteError(w, r, err)
		return
	}
	errs.WriteSuccess(w, r, http.StatusOK, map[string]any{"request": reqDTO})
}
