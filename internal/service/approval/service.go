package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
	"github.com/tokeny-ai/phasegrid/internal/service/ai"
	"github.com/tokeny-ai/phasegrid/internal/service/timesheet"
)

// RoomBroadcastNotifier notifies active collaborative rooms when an approved action mutates a project.
type RoomBroadcastNotifier interface {
	BroadcastExternalMutation(tenantID, projectID, causeOp string, newRev int64)
}

// ProposalExecutor optionally applies an AI / sandbox plan-change proposal upon final human approval.
type ProposalExecutor interface {
	ClaimHumanToken(ctx context.Context, rc reqctx.RequestContext, projectID, proposalID string) (*ai.ProposalDTO, error)
	ConfirmProposal(ctx context.Context, rc reqctx.RequestContext, projectID, proposalID, rawConfirmToken, expectedPayloadHash string) (map[string]any, error)
}

// TimesheetSubmitter submits a member's week once a timesheet.submit approval passes.
type TimesheetSubmitter interface {
	SubmitPeriod(ctx context.Context, rc reqctx.RequestContext, workspaceID, rawWeekStart string) (*timesheet.PeriodDTO, error)
}

// ProjectAuthorizer optionally delegates project RBAC to auth.Service (respecting project-level permissions).
type ProjectAuthorizer interface {
	AuthorizeProjectAccess(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (workspaceID string, role string, err error)
}

// Config wires dependencies into the Approval workflow service.
type Config struct {
	DB           *db.DBBundle
	ProjectSvc   project.Service
	Auth         ProjectAuthorizer
	AISvc        ProposalExecutor
	RoomNotifier RoomBroadcastNotifier
	Events       *events.Bus
	Audit        ext.AuditLogger
	NowFunc      func() int64
}

// Service implements configurable workspace approval policies, multi-stage sequential requests,
// delegation, cancellation, and post-approval target execution (D09 §4.10).
type Service struct {
	db           *db.DBBundle
	prjSvc       project.Service
	authz        ProjectAuthorizer
	aiSvc        ProposalExecutor
	roomNotifier RoomBroadcastNotifier
	events       *events.Bus
	audit        ext.AuditLogger
	timesheetSvc TimesheetSubmitter
	nowFunc      func() int64
	// beforeStateWrite runs inside decide/delegate/cancel after the state checks and before the guarded
	// UPDATEs. Tests use it to emulate a concurrent decision committing in between, which SQLite's single
	// writer cannot reproduce; it is always nil in production.
	beforeStateWrite func(ctx context.Context, tx db.Tx)
}

// NewService constructs an Approval Service with safe defaults for optional seams.
func NewService(cfg Config) *Service {
	al := cfg.Audit
	if al == nil {
		al = ext.NoopAuditLogger{}
	}
	nf := cfg.NowFunc
	if nf == nil {
		nf = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Service{
		db:           cfg.DB,
		prjSvc:       cfg.ProjectSvc,
		authz:        cfg.Auth,
		aiSvc:        cfg.AISvc,
		roomNotifier: cfg.RoomNotifier,
		events:       cfg.Events,
		audit:        al,
		nowFunc:      nf,
	}
}

func (s *Service) nowMs() int64 {
	return s.nowFunc()
}

// SetTimesheetSubmitter wires the timesheet service after construction: that service in turn uses this one as
// its ApprovalGate, so neither can be built first.
func (s *Service) SetTimesheetSubmitter(ts TimesheetSubmitter) {
	s.timesheetSvc = ts
}

func roleAllowsApprovalScope(role, scope string) bool {
	switch scope {
	case "project:read", "task:read":
		return role == "viewer" || role == "commenter" || role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "task:write", "baseline:write":
		return role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "project:write":
		return role == "manager" || role == "admin" || role == "owner"
	case "workspace:admin":
		return role == "admin" || role == "owner"
	default:
		return false
	}
}

func resolveEffectiveProjectRole(wsRole, visibility, prjRole string) (string, bool) {
	if wsRole == "owner" || wsRole == "admin" {
		return wsRole, true
	}
	if prjRole != "" {
		return prjRole, true
	}
	if visibility == "private" {
		return "", false
	}
	return wsRole, true
}

func isProjectScopedAction(action string) bool {
	switch action {
	case ActionProjectComplete, ActionProjectDelete, ActionMilestoneSignoff, ActionBaselineReset, ActionPlanChange:
		return true
	default:
		return false
	}
}

func requiredProjectScopeForAction(action string) string {
	switch action {
	case ActionProjectComplete, ActionProjectDelete:
		return "project:write"
	case ActionBaselineReset:
		return "baseline:write"
	case ActionMilestoneSignoff, ActionPlanChange:
		return "task:write"
	default:
		return "project:read"
	}
}

func (s *Service) authorizeProjectAccess(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectID, requiredScope string) error {
	if rc.TenantID == "" || (rc.ActorID == "" && rc.PrincipalType != reqctx.PrincipalSystem) {
		return errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "MISSING_PROJECT_ID", "该审批动作必须指定关联项目")
	}
	if !rc.IsProjectAllowed(pid) {
		return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_OUT_OF_KEY_WHITELIST", "项目不存在或不在密钥允许范围内")
	}
	if s.authz != nil {
		prjWs, _, err := s.authz.AuthorizeProjectAccess(ctx, rc, pid, requiredScope)
		if err != nil {
			return err
		}
		if prjWs != workspaceID {
			return errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "关联项目不存在或不属于当前工作空间")
		}
		return nil
	}

	if rc.PrincipalType == reqctx.PrincipalSystem {
		var prjWs string
		if err := s.db.QueryRowContext(ctx, `
			SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, pid).Scan(&prjWs); err != nil || prjWs != workspaceID {
			return errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "关联项目不存在或不属于当前工作空间")
		}
		return nil
	}

	var prjWs, visibility, wsRole, prjRole string
	err := s.db.QueryRowContext(ctx, `
		SELECT p.workspace_id, COALESCE(p.visibility, 'workspace'), wm.role, COALESCE(pm.role, '')
		FROM phg_projects p
		JOIN phg_workspace_members wm
		  ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.id = ?`,
		rc.ActorID, rc.ActorID, rc.TenantID, pid).Scan(&prjWs, &visibility, &wsRole, &prjRole)
	if err != nil || prjWs != workspaceID {
		return errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "关联项目不存在或无访问权限")
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != prjWs {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间访问")
	}
	effectiveRole, ok := resolveEffectiveProjectRole(wsRole, visibility, prjRole)
	if !ok {
		return errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "关联项目不存在或无访问权限")
	}
	if requiredScope != "" {
		if !roleAllowsApprovalScope(effectiveRole, requiredScope) || (rc.IsKeyOrAgent() && !rc.HasScope(requiredScope)) {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "INSUFFICIENT_SCOPE", "当前角色或密钥缺少所需操作权限: "+requiredScope)
		}
	}
	return nil
}

func (s *Service) checkRequestProjectAccessInTx(ctx context.Context, tx db.Tx, rc reqctx.RequestContext, workspaceID, wsRole, projectID string) error {
	pid := strings.TrimSpace(projectID)
	if !rc.IsProjectAllowed(pid) {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "目标项目不在 API 密钥允许范围内")
	}
	if pid == "" || rc.PrincipalType == reqctx.PrincipalSystem || wsRole == "owner" || wsRole == "admin" {
		return nil
	}
	var visibility, prjRole string
	err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(p.visibility, 'workspace'), COALESCE(pm.role, '')
		FROM phg_projects p
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.workspace_id = ? AND p.id = ?`,
		rc.ActorID, rc.TenantID, workspaceID, pid).Scan(&visibility, &prjRole)
	if errors.Is(err, db.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if visibility == "private" && prjRole == "" {
		return errs.New(CodeNotFound, http.StatusNotFound, "APPROVAL_REQUEST_NOT_FOUND", "审批请求不存在")
	}
	return nil
}

// checkStepActorAccessInTx gates decide and delegate. The current step's approvers were routed the request
// explicitly, so they may act on it even when project visibility would hide it from them; otherwise the
// request would be stuck. An API key's project whitelist still applies. Anyone else follows the normal
// project visibility rule.
func (s *Service) checkStepActorAccessInTx(ctx context.Context, tx db.Tx, rc reqctx.RequestContext, workspaceID, wsRole, projectID string, isCurrentApprover bool) error {
	if !isCurrentApprover {
		return s.checkRequestProjectAccessInTx(ctx, tx, rc, workspaceID, wsRole, projectID)
	}
	if !rc.IsProjectAllowed(strings.TrimSpace(projectID)) {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "目标项目不在 API 密钥允许范围内")
	}
	return nil
}

// errStateChanged reports that a concurrent decide/delegate/cancel changed the request after it was read.
func errStateChanged() error {
	return errs.New(CodeConflict, http.StatusConflict, "APPROVAL_STATE_CHANGED", "该审批已被他人处理或已变更，请刷新后重试")
}

// execGuarded runs a state-transition UPDATE whose WHERE clause re-checks the state that was read. On MySQL
// two approvers can read the same pending step concurrently; the UPDATE takes the row lock and evaluates the
// condition against the latest committed row, so only one of them matches and the other gets a 409.
func execGuarded(ctx context.Context, tx db.Tx, query string, args ...any) error {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errStateChanged()
	}
	return nil
}

func (s *Service) canAccessRequestProject(ctx context.Context, rc reqctx.RequestContext, workspaceID, wsRole, projectID string) (bool, error) {
	pid := strings.TrimSpace(projectID)
	if !rc.IsProjectAllowed(pid) {
		return false, nil
	}
	if pid == "" || rc.PrincipalType == reqctx.PrincipalSystem || wsRole == "owner" || wsRole == "admin" {
		return true, nil
	}
	var visibility, prjRole string
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(p.visibility, 'workspace'), COALESCE(pm.role, '')
		FROM phg_projects p
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.workspace_id = ? AND p.id = ?`,
		rc.ActorID, rc.TenantID, workspaceID, pid).Scan(&visibility, &prjRole)
	if errors.Is(err, db.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if visibility == "private" && prjRole == "" {
		return false, nil
	}
	return true, nil
}

func (s *Service) projectBelongsToWorkspace(ctx context.Context, tenantID, workspaceID, projectID string) bool {
	if tenantID == "" || workspaceID == "" || strings.TrimSpace(projectID) == "" {
		return false
	}
	var cnt int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM phg_projects
		WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
		tenantID, workspaceID, strings.TrimSpace(projectID)).Scan(&cnt)
	return err == nil && cnt > 0
}

func (s *Service) authorizeWorkspace(ctx context.Context, rc reqctx.RequestContext, workspaceID, requiredScope string) (string, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		return "", errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_WORKSPACE_ID", "缺少工作空间标识")
	}
	if rc.IsKeyOrAgent() {
		if rc.BoundWorkspace != "" && rc.BoundWorkspace != wsID {
			return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间访问")
		}
		if requiredScope != "" && !rc.HasScope(requiredScope) {
			return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: "+requiredScope)
		}
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		return "owner", nil
	}
	var role string
	err := s.db.QueryRowContext(ctx, `
		SELECT wm.role
		FROM phg_workspace_members wm
		JOIN phg_workspaces w ON w.id = wm.workspace_id AND w.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND wm.user_id = ?`,
		rc.TenantID, wsID, rc.ActorID).Scan(&role)
	if errors.Is(err, db.ErrNoRows) {
		return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ACTOR_NOT_WORKSPACE_MEMBER", "无权访问该工作空间")
	}
	if err != nil {
		return "", err
	}
	if requiredScope != "" && !roleAllowsApprovalScope(role, requiredScope) {
		return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前角色权限不足")
	}
	return role, nil
}

const payloadExecutionErrorKey = "_executionError"

func extractExecutionError(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return ""
	}
	v, _ := m[payloadExecutionErrorKey].(string)
	return strings.TrimSpace(v)
}

func patchPayloadExecutionError(raw json.RawMessage, errMsg string) string {
	m := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	if m == nil {
		m = map[string]any{}
	}
	clean := strings.TrimSpace(errMsg)
	if clean == "" {
		delete(m, payloadExecutionErrorKey)
	} else {
		m[payloadExecutionErrorKey] = clean
	}
	b, err := json.Marshal(m)
	if err != nil {
		if len(raw) > 0 && json.Valid(raw) {
			return string(raw)
		}
		return "{}"
	}
	return string(b)
}

func projectCancelledSteps(reqStatus string, steps []StepDTO) {
	if reqStatus != StatusCancelled {
		return
	}
	for i := range steps {
		if steps[i].Status == StepPending || steps[i].Status == StepWaiting {
			steps[i].Status = StepCancelled
		}
	}
}

func uniqueNonEmpty(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func defaultStepName(order int) string {
	switch order {
	case 1:
		return "一级审批"
	case 2:
		return "二级审批"
	case 3:
		return "三级审批"
	default:
		return fmt.Sprintf("第 %d 级审批", order)
	}
}

func defaultPolicy(tenantID, workspaceID, action string) PolicyDTO {
	return PolicyDTO{
		TenantID:     tenantID,
		WorkspaceID:  workspaceID,
		Action:       action,
		Enabled:      false,
		ApproverRule: RuleWorkspaceAdmins,
		Steps: []PolicyStepSpec{
			{
				StepOrder:       1,
				Name:            defaultStepName(1),
				ApproverRule:    RuleWorkspaceAdmins,
				ApproverUserIDs: []string{},
			},
		},
	}
}

func (s *Service) filterActiveWorkspaceMembers(ctx context.Context, q db.Tx, tenantID, workspaceID string, userIDs []string) ([]string, error) {
	clean := uniqueNonEmpty(userIDs)
	if len(clean) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(clean))
	args := make([]any, 0, 2+len(clean))
	args = append(args, tenantID, workspaceID)
	for i, uid := range clean {
		placeholders[i] = "?"
		args = append(args, uid)
	}
	rows, err := q.QueryContext(ctx, `
		SELECT wm.user_id
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND u.status = 'active'
		  AND wm.user_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	active := make(map[string]struct{}, len(clean))
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		active[uid] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Preserve caller's order.
	out := make([]string, 0, len(active))
	for _, uid := range clean {
		if _, ok := active[uid]; ok {
			out = append(out, uid)
		}
	}
	return out, nil
}

func (s *Service) loadWorkspaceAdmins(ctx context.Context, q db.Tx, tenantID, workspaceID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT wm.user_id
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ?
		  AND wm.role IN ('owner', 'admin') AND u.status = 'active'
		ORDER BY CASE wm.role WHEN 'owner' THEN 0 ELSE 1 END, wm.created_at_ms ASC, wm.user_id ASC`,
		tenantID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

func (s *Service) loadProjectOwner(ctx context.Context, q db.Tx, tenantID, workspaceID, projectID string) ([]string, error) {
	if projectID == "" {
		return nil, nil
	}
	var ownerID string
	err := q.QueryRowContext(ctx, `
		SELECT p.owner_id
		FROM phg_projects p
		JOIN phg_workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = p.owner_id AND wm.tenant_id = p.tenant_id
		JOIN phg_users u ON u.id = p.owner_id AND u.tenant_id = p.tenant_id
		WHERE p.tenant_id = ? AND p.workspace_id = ? AND p.id = ? AND u.status = 'active'`,
		tenantID, workspaceID, projectID).Scan(&ownerID)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if ownerID == "" {
		return nil, nil
	}
	return []string{ownerID}, nil
}

// filterProjectVisibleUsers keeps the users who can open the project, preserving order: everyone for a
// workspace-visible project; for a private one only workspace owners/admins and project members (the rule of
// resolveEffectiveProjectRole). A missing project has nothing to protect, so the list is returned unchanged.
func (s *Service) filterProjectVisibleUsers(ctx context.Context, q db.Tx, tenantID, workspaceID, projectID string, userIDs []string) ([]string, error) {
	if len(userIDs) == 0 {
		return userIDs, nil
	}
	var visibility string
	err := q.QueryRowContext(ctx, `
		SELECT COALESCE(visibility, 'workspace') FROM phg_projects
		WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
		tenantID, workspaceID, projectID).Scan(&visibility)
	if errors.Is(err, db.ErrNoRows) {
		return userIDs, nil
	}
	if err != nil {
		return nil, err
	}
	if visibility != "private" {
		return userIDs, nil
	}
	placeholders := make([]string, len(userIDs))
	args := make([]any, 0, 3+len(userIDs))
	args = append(args, projectID, tenantID, workspaceID)
	for i, uid := range userIDs {
		placeholders[i] = "?"
		args = append(args, uid)
	}
	rows, err := q.QueryContext(ctx, `
		SELECT wm.user_id
		FROM phg_workspace_members wm
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = wm.tenant_id AND pm.project_id = ? AND pm.user_id = wm.user_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ?
		  AND wm.user_id IN (`+strings.Join(placeholders, ",")+`)
		  AND (wm.role IN ('owner', 'admin') OR pm.user_id IS NOT NULL)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	visible := make(map[string]struct{}, len(userIDs))
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		visible[uid] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(visible))
	for _, uid := range userIDs {
		if _, ok := visible[uid]; ok {
			out = append(out, uid)
		}
	}
	return out, nil
}

// ============================================================================
// Policies
// ============================================================================

// ListPolicies returns all 6 configurable workspace approval policies (filling defaults for unconfigured actions).
func (s *Service) ListPolicies(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]PolicyDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, tenant_id, workspace_id, action, enabled, approver_rule, steps_json,
		       updated_by, created_at_ms, updated_at_ms
		FROM phg_approval_policies
		WHERE tenant_id = ? AND workspace_id = ?`,
		rc.TenantID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	byAction := make(map[string]PolicyDTO, len(AllActions))
	for rows.Next() {
		var p PolicyDTO
		var enabledInt int
		var stepsJSON string
		if err := rows.Scan(&p.ID, &p.TenantID, &p.WorkspaceID, &p.Action, &enabledInt, &p.ApproverRule, &stepsJSON, &p.UpdatedBy, &p.CreatedAtMs, &p.UpdatedAtMs); err != nil {
			return nil, err
		}
		p.Enabled = enabledInt == 1
		if err := json.Unmarshal([]byte(stepsJSON), &p.Steps); err != nil || len(p.Steps) == 0 {
			p.Steps = []PolicyStepSpec{{StepOrder: 1, Name: defaultStepName(1), ApproverRule: p.ApproverRule, ApproverUserIDs: []string{}}}
		}
		for i := range p.Steps {
			if p.Steps[i].ApproverUserIDs == nil {
				p.Steps[i].ApproverUserIDs = []string{}
			}
		}
		byAction[p.Action] = p
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()

	pendingByAction := make(map[string]int, len(AllActions))
	pRows, pErr := s.db.QueryContext(ctx, `
		SELECT action, COUNT(1)
		FROM phg_approval_requests
		WHERE tenant_id = ? AND workspace_id = ? AND status = ?
		GROUP BY action`,
		rc.TenantID, workspaceID, StatusPending)
	if pErr != nil {
		return nil, pErr
	}
	defer func() { _ = pRows.Close() }()
	for pRows.Next() {
		var act string
		var cnt int
		if err := pRows.Scan(&act, &cnt); err != nil {
			return nil, err
		}
		pendingByAction[act] = cnt
	}
	if err := pRows.Err(); err != nil {
		return nil, err
	}

	out := make([]PolicyDTO, 0, len(AllActions))
	for _, act := range AllActions {
		var p PolicyDTO
		if existing, ok := byAction[act]; ok {
			p = existing
		} else {
			p = defaultPolicy(rc.TenantID, workspaceID, act)
		}
		p.PendingCount = pendingByAction[act]
		out = append(out, p)
	}
	return out, nil
}

// CheckPolicyRequired checks whether an enabled approval policy is active for (workspace, action).
// Default behavior when no enabled policy exists is required=false so existing actions keep working identically.
func (s *Service) CheckPolicyRequired(ctx context.Context, rc reqctx.RequestContext, workspaceID, action string) (bool, *PolicyDTO, error) {
	if rc.TenantID == "" || strings.TrimSpace(workspaceID) == "" || !IsValidAction(strings.TrimSpace(action)) {
		return false, nil, nil
	}
	var p PolicyDTO
	var enabledInt int
	var stepsJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace_id, action, enabled, approver_rule, steps_json,
		       updated_by, created_at_ms, updated_at_ms
		FROM phg_approval_policies
		WHERE tenant_id = ? AND workspace_id = ? AND action = ?`,
		rc.TenantID, strings.TrimSpace(workspaceID), strings.TrimSpace(action)).Scan(
		&p.ID, &p.TenantID, &p.WorkspaceID, &p.Action, &enabledInt, &p.ApproverRule, &stepsJSON,
		&p.UpdatedBy, &p.CreatedAtMs, &p.UpdatedAtMs,
	)
	if errors.Is(err, db.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	p.Enabled = enabledInt == 1
	if !p.Enabled {
		return false, nil, nil
	}
	_ = json.Unmarshal([]byte(stepsJSON), &p.Steps)
	if len(p.Steps) == 0 {
		p.Steps = []PolicyStepSpec{{StepOrder: 1, Name: defaultStepName(1), ApproverRule: p.ApproverRule, ApproverUserIDs: []string{}}}
	}
	return true, &p, nil
}

// UpsertPolicy creates or updates a workspace approval policy (requires workspace:admin) and appends an audit entry.
func (s *Service) UpsertPolicy(ctx context.Context, rc reqctx.RequestContext, cmd UpsertPolicyCmd) (*PolicyDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, cmd.WorkspaceID, "workspace:admin"); err != nil {
		return nil, err
	}
	act := strings.TrimSpace(cmd.Action)
	if !IsValidAction(act) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_APPROVAL_ACTION", "不支持的审批动作类型")
	}

	steps := cmd.Steps
	topRule := strings.TrimSpace(cmd.ApproverRule)
	if len(steps) == 0 {
		if topRule == "" {
			topRule = RuleWorkspaceAdmins
		}
		steps = []PolicyStepSpec{
			{
				StepOrder:       1,
				Name:            defaultStepName(1),
				ApproverRule:    topRule,
				ApproverUserIDs: uniqueNonEmpty(cmd.ApproverUserIDs),
			},
		}
	}
	if len(steps) > MaxPolicySteps {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TOO_MANY_APPROVAL_STEPS", fmt.Sprintf("审批流程最多支持 %d 级顺序节点", MaxPolicySteps))
	}

	normalizedSteps := make([]PolicyStepSpec, 0, len(steps))
	for i, st := range steps {
		rule := strings.TrimSpace(st.ApproverRule)
		if rule == "" {
			rule = topRule
		}
		if rule == "" {
			rule = RuleWorkspaceAdmins
		}
		if !IsValidApproverRule(rule) {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_APPROVER_RULE", "审批人规则仅支持 specific_users、workspace_admins 或 project_owner")
		}
		name := strings.TrimSpace(st.Name)
		if name == "" {
			name = defaultStepName(i + 1)
		}
		if utf8.RuneCountInString(name) > 60 {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_STEP_NAME", "审批节点名称不能超过 60 个字符")
		}
		uids := uniqueNonEmpty(st.ApproverUserIDs)
		if rule != RuleSpecificUsers {
			uids = []string{}
		}
		normalizedSteps = append(normalizedSteps, PolicyStepSpec{
			StepOrder:       i + 1,
			Name:            name,
			ApproverRule:    rule,
			ApproverUserIDs: uids,
		})
	}
	if topRule == "" || !IsValidApproverRule(topRule) {
		topRule = normalizedSteps[0].ApproverRule
	}

	var saved PolicyDTO
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		for _, st := range normalizedSteps {
			if st.ApproverRule == RuleSpecificUsers {
				if cmd.Enabled && len(st.ApproverUserIDs) == 0 {
					return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SPECIFIC_APPROVERS_REQUIRED", fmt.Sprintf("节点「%s」选择了指定审批人，但未选择任何成员", st.Name))
				}
				if len(st.ApproverUserIDs) > 0 {
					valid, err := s.filterActiveWorkspaceMembers(txCtx, tx, rc.TenantID, cmd.WorkspaceID, st.ApproverUserIDs)
					if err != nil {
						return err
					}
					if len(valid) != len(st.ApproverUserIDs) {
						return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_APPROVER_MEMBER", "指定审批人包含非本空间活跃成员")
					}
				}
			}
		}

		stepsBytes, err := json.Marshal(normalizedSteps)
		if err != nil {
			return err
		}
		enabledInt := 0
		if cmd.Enabled {
			enabledInt = 1
		}
		now := s.nowMs()

		var existingID string
		var existingCreated int64
		qErr := tx.QueryRowContext(txCtx, `
			SELECT id, created_at_ms FROM phg_approval_policies
			WHERE tenant_id = ? AND workspace_id = ? AND action = ?`,
			rc.TenantID, cmd.WorkspaceID, act).Scan(&existingID, &existingCreated)
		if errors.Is(qErr, db.ErrNoRows) {
			existingID = newID(prefixPolicy)
			existingCreated = now
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_approval_policies (
					id, tenant_id, workspace_id, action, enabled, approver_rule,
					steps_json, updated_by, created_at_ms, updated_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				existingID, rc.TenantID, cmd.WorkspaceID, act, enabledInt, topRule,
				string(stepsBytes), rc.ActorID, now, now,
			); err != nil {
				return err
			}
		} else if qErr != nil {
			return qErr
		} else {
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_approval_policies
				SET enabled = ?, approver_rule = ?, steps_json = ?, updated_by = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND id = ?`,
				enabledInt, topRule, string(stepsBytes), rc.ActorID, now, rc.TenantID, existingID,
			); err != nil {
				return err
			}
		}

		type pendingReqRow struct {
			id          string
			projectID   string
			requesterID string
			targetType  string
			targetID    string
		}
		pQuery := `
			SELECT id, project_id, requester_id, target_type, target_id
			FROM phg_approval_requests
			WHERE tenant_id = ? AND workspace_id = ? AND action = ? AND status = ?`
		pArgs := []any{rc.TenantID, cmd.WorkspaceID, act, StatusPending}
		if filterPID := strings.TrimSpace(cmd.ProjectID); filterPID != "" {
			pQuery += ` AND project_id = ?`
			pArgs = append(pArgs, filterPID)
		}
		pRows, err := tx.QueryContext(txCtx, pQuery, pArgs...)
		if err != nil {
			return err
		}
		var pendingReqs []pendingReqRow
		for pRows.Next() {
			var pr pendingReqRow
			if err := pRows.Scan(&pr.id, &pr.projectID, &pr.requesterID, &pr.targetType, &pr.targetID); err != nil {
				_ = pRows.Close()
				return err
			}
			pendingReqs = append(pendingReqs, pr)
		}
		if err := pRows.Err(); err != nil {
			_ = pRows.Close()
			return err
		}
		_ = pRows.Close()

		pendingCount := len(pendingReqs)
		cancelledCount := 0
		if !cmd.Enabled && cmd.CancelPending && len(pendingReqs) > 0 {
			for _, pr := range pendingReqs {
				res, err := tx.ExecContext(txCtx, `
					UPDATE phg_approval_requests
					SET status = ?, updated_at_ms = ?, decided_at_ms = ?
					WHERE tenant_id = ? AND id = ? AND status = ?`,
					StatusCancelled, now, now, rc.TenantID, pr.id, StatusPending)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n != 1 {
					continue
				}
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_approval_steps
					SET decided_by = ?, comment = CASE WHEN comment = '' THEN '审批策略已关闭，自动撤销' ELSE comment END, decided_at_ms = ?
					WHERE tenant_id = ? AND request_id = ? AND status IN (?, ?)`,
					rc.ActorID, now, rc.TenantID, pr.id, StepPending, StepWaiting); err != nil {
					return err
				}
				cancelledCount++
				s.events.Publish(txCtx, events.Event{
					Type:          events.ApprovalDecided,
					TenantID:      rc.TenantID,
					WorkspaceID:   cmd.WorkspaceID,
					ProjectID:     pr.projectID,
					ActorID:       rc.ActorID,
					PrincipalType: rc.PrincipalType,
					TargetType:    events.TargetApproval,
					TargetID:      pr.id,
					Payload: events.ApprovalEventPayload{
						RequestID:   pr.id,
						Action:      act,
						RequesterID: pr.requesterID,
						Decision:    StatusCancelled,
						TargetType:  pr.targetType,
						TargetID:    pr.targetID,
					},
					AtMs: now,
				})
			}
			pendingCount -= cancelledCount
			if pendingCount < 0 {
				pendingCount = 0
			}
		}

		saved = PolicyDTO{
			ID:             existingID,
			TenantID:       rc.TenantID,
			WorkspaceID:    cmd.WorkspaceID,
			Action:         act,
			Enabled:        cmd.Enabled,
			ApproverRule:   topRule,
			Steps:          normalizedSteps,
			UpdatedBy:      rc.ActorID,
			CreatedAtMs:    existingCreated,
			UpdatedAtMs:    now,
			PendingCount:   pendingCount,
			CancelledCount: cancelledCount,
		}

		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "approval.policy_update",
			RiskLevel:     "L2",
			TargetType:    events.TargetApproval,
			TargetID:      existingID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":    cmd.WorkspaceID,
				"action":         act,
				"enabled":        cmd.Enabled,
				"approverRule":   topRule,
				"stepCount":      len(normalizedSteps),
				"pendingCount":   pendingCount,
				"cancelledCount": cancelledCount,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// ============================================================================
// Requests: Submit, Decide, Delegate, Cancel, Get, List
// ============================================================================

type resolvedStep struct {
	order       int
	name        string
	approverIDs []string
}

func (s *Service) resolveStepsInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, projectID, action string, requireEnabled bool) ([]resolvedStep, error) {
	var enabledInt int
	var topRule, stepsJSON string
	qErr := tx.QueryRowContext(ctx, `
		SELECT enabled, approver_rule, steps_json
		FROM phg_approval_policies
		WHERE tenant_id = ? AND workspace_id = ? AND action = ?`,
		tenantID, workspaceID, action).Scan(&enabledInt, &topRule, &stepsJSON)

	var specs []PolicyStepSpec
	if errors.Is(qErr, db.ErrNoRows) || enabledInt == 0 {
		if requireEnabled {
			return nil, errs.New(CodeConflict, http.StatusConflict, "APPROVAL_POLICY_DISABLED", "该动作当前未启用审批策略")
		}
		specs = []PolicyStepSpec{{StepOrder: 1, Name: defaultStepName(1), ApproverRule: RuleWorkspaceAdmins}}
	} else if qErr != nil {
		return nil, qErr
	} else {
		if err := json.Unmarshal([]byte(stepsJSON), &specs); err != nil || len(specs) == 0 {
			specs = []PolicyStepSpec{{StepOrder: 1, Name: defaultStepName(1), ApproverRule: topRule}}
		}
	}

	resolved := make([]resolvedStep, 0, len(specs))
	for i, sp := range specs {
		var ids []string
		var err error
		switch sp.ApproverRule {
		case RuleSpecificUsers:
			ids, err = s.filterActiveWorkspaceMembers(ctx, tx, tenantID, workspaceID, sp.ApproverUserIDs)
		case RuleWorkspaceAdmins:
			ids, err = s.loadWorkspaceAdmins(ctx, tx, tenantID, workspaceID)
		case RuleProjectOwner:
			ids, err = s.loadProjectOwner(ctx, tx, tenantID, workspaceID, projectID)
		default:
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_APPROVER_RULE", "无效的审批人规则")
		}
		if err != nil {
			return nil, err
		}
		ids = uniqueNonEmpty(ids)
		// Approvers who cannot open the project could neither review nor act on the request, leaving it stuck,
		// so only users who can see it are kept. Workspace admins always can.
		if projectID != "" && sp.ApproverRule != RuleWorkspaceAdmins && len(ids) > 0 {
			if ids, err = s.filterProjectVisibleUsers(ctx, tx, tenantID, workspaceID, projectID, ids); err != nil {
				return nil, err
			}
			if len(ids) == 0 && sp.ApproverRule == RuleSpecificUsers {
				return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "APPROVERS_CANNOT_ACCESS_PROJECT", fmt.Sprintf("第 %d 级审批节点的审批人均无权访问该项目，请调整审批策略或将审批人加入项目成员", i+1))
			}
		}
		if sp.ApproverRule == RuleProjectOwner && len(ids) == 0 {
			// Graceful fallback to workspace admins if the project owner was deactivated, cannot see the
			// project, or the request has no project.
			if ids, err = s.loadWorkspaceAdmins(ctx, tx, tenantID, workspaceID); err != nil {
				return nil, err
			}
		}
		if len(ids) == 0 {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "NO_APPROVERS_RESOLVED", fmt.Sprintf("第 %d 级审批节点未能解析到有效审批人，请检查空间管理员或策略配置", i+1))
		}
		name := strings.TrimSpace(sp.Name)
		if name == "" {
			name = defaultStepName(i + 1)
		}
		resolved = append(resolved, resolvedStep{
			order:       i + 1,
			name:        name,
			approverIDs: ids,
		})
	}
	return resolved, nil
}

func defaultTargetType(action string) string {
	switch action {
	case ActionProjectComplete, ActionProjectDelete:
		return "project"
	case ActionMilestoneSignoff:
		return "milestone"
	case ActionBaselineReset:
		return "baseline"
	case ActionPlanChange:
		return "plan_proposal"
	case ActionTimesheetSubmit:
		return "timesheet_period"
	default:
		return "project"
	}
}

// normalizeRequestTarget derives the canonical target of each action. On final approval the executor re-runs the
// action through the gated service, which only accepts the approved request when action and target match
// exactly, so the target must not depend on what the client chose to send.
func normalizeRequestTarget(act, actorID, projectID, targetType, targetID, payloadStr string) (string, string, string, error) {
	payload := map[string]any{}
	_ = json.Unmarshal([]byte(payloadStr), &payload) // a non-object payload simply carries no fields
	field := func(k string) string {
		v, _ := payload[k].(string)
		return strings.TrimSpace(v)
	}
	switch act {
	case ActionProjectComplete, ActionProjectDelete, ActionBaselineReset:
		targetID = projectID
	case ActionMilestoneSignoff:
		if targetID == "" {
			targetID = field("milestoneId")
		}
		if targetID == "" {
			return "", "", "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "MISSING_MILESTONE_ID", "里程碑验收审批必须指定目标里程碑")
		}
	case ActionPlanChange:
		if targetID == "" {
			targetID = field("proposalId")
		}
		if targetID == "" {
			return "", "", "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "MISSING_PROPOSAL_ID", "计划变更申请必须关联一个待确认的排期提案")
		}
		targetType = defaultTargetType(act)
	case ActionTimesheetSubmit:
		raw := field("weekStart")
		weekStart, _, _, err := timesheet.WeekRangeForDate(raw)
		if raw == "" || err != nil {
			return "", "", "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_WEEK_START", "工时提交审批必须指定有效的周起始日期")
		}
		payload["weekStart"] = weekStart
		b, err := json.Marshal(payload)
		if err != nil {
			return "", "", "", err
		}
		payloadStr = string(b)
		targetID = ext.TimesheetApprovalTargetID(actorID, weekStart)
		targetType = defaultTargetType(act)
	}
	if targetType == "" {
		targetType = defaultTargetType(act)
	}
	return targetType, targetID, payloadStr, nil
}

// SubmitRequest creates a pending approval request + sequential steps, writes audit log, and emits approval.requested.
func (s *Service) SubmitRequest(ctx context.Context, rc reqctx.RequestContext, cmd SubmitRequestCmd) (*RequestDTO, error) {
	act := strings.TrimSpace(cmd.Action)
	if !IsValidAction(act) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_APPROVAL_ACTION", "不支持的审批动作类型")
	}

	projectID := strings.TrimSpace(cmd.ProjectID)
	var wsRole string
	var err error
	if isProjectScopedAction(act) {
		wsRole, err = s.authorizeWorkspace(ctx, rc, cmd.WorkspaceID, "")
		if err != nil {
			return nil, err
		}
		if projectID == "" {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "MISSING_PROJECT_ID", "该项目审批动作必须指定关联项目")
		}
		if err := s.authorizeProjectAccess(ctx, rc, cmd.WorkspaceID, projectID, requiredProjectScopeForAction(act)); err != nil {
			return nil, err
		}
	} else {
		// A timesheet submission is the member's own week; any workspace member (including viewer/commenter) may submit it.
		scope := "task:write"
		if act == ActionTimesheetSubmit {
			scope = ""
		}
		wsRole, err = s.authorizeWorkspace(ctx, rc, cmd.WorkspaceID, scope)
		if err != nil {
			return nil, err
		}
		if act == ActionTimesheetSubmit && rc.IsKeyOrAgent() && !rc.HasScope("timesheet:write") && !rc.HasScope("task:write") {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少工时提交审批权限")
		}
		if projectID != "" {
			if err := s.authorizeProjectAccess(ctx, rc, cmd.WorkspaceID, projectID, "project:read"); err != nil {
				return nil, err
			}
		} else if !rc.IsProjectAllowed("") {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "项目受限 API 密钥不允许提交空间级审批请求")
		}
	}

	title := strings.TrimSpace(cmd.Title)
	if n := utf8.RuneCountInString(title); n < 1 || n > MaxTitleRunes {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TITLE", "审批标题长度须在 1..200 个字符之间")
	}
	summary := strings.TrimSpace(cmd.Summary)
	if utf8.RuneCountInString(summary) > MaxSummaryRunes {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_SUMMARY", "审批说明不能超过 2000 个字符")
	}

	payloadStr := "{}"
	if len(cmd.Payload) > 0 {
		trimmed := strings.TrimSpace(string(cmd.Payload))
		if trimmed != "" && trimmed != "null" {
			if !json.Valid([]byte(trimmed)) {
				return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PAYLOAD_JSON", "审批负载数据必须为合法 JSON")
			}
			payloadStr = trimmed
		}
	}

	targetType, targetID, payloadStr, err := normalizeRequestTarget(act, rc.ActorID, projectID, strings.TrimSpace(cmd.TargetType), strings.TrimSpace(cmd.TargetID), payloadStr)
	if err != nil {
		return nil, err
	}

	var reqID string
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if projectID != "" {
			var cnt int
			if err := tx.QueryRowContext(txCtx, `
				SELECT COUNT(1) FROM phg_projects
				WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
				rc.TenantID, cmd.WorkspaceID, projectID).Scan(&cnt); err != nil {
				return err
			}
			if cnt == 0 {
				return errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "关联项目不存在或不属于当前工作空间")
			}
		}
		now := s.nowMs()
		if act == ActionPlanChange {
			// The approver must review exactly what will be applied, so the payload is the proposal's own
			// server-side snapshot; any client-supplied diff is discarded.
			snap, err := s.snapshotPlanChangeProposalInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, projectID, targetID, now)
			if err != nil {
				return err
			}
			payloadStr = snap
		}

		steps, err := s.resolveStepsInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, projectID, act, cmd.RequireEnabledPolicy)
		if err != nil {
			return err
		}

		reqID = newID(prefixRequest)
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_approval_requests (
				id, tenant_id, workspace_id, project_id, action, target_type, target_id,
				title, summary, payload_json, requester_id, status, current_step, total_steps,
				executed, execution_note, created_at_ms, updated_at_ms, decided_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, 0, '', ?, ?, 0)`,
			reqID, rc.TenantID, cmd.WorkspaceID, projectID, act, targetType, targetID,
			title, summary, payloadStr, rc.ActorID, StatusPending, len(steps),
			now, now,
		); err != nil {
			return err
		}

		for _, st := range steps {
			stepID := newID(prefixStep)
			stStatus := StepWaiting
			if st.order == 1 {
				stStatus = StepPending
			}
			appBytes, _ := json.Marshal(st.approverIDs)
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_approval_steps (
					id, tenant_id, request_id, step_order, name, approver_ids_json,
					status, decided_by, comment, decided_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, '', '', 0)`,
				stepID, rc.TenantID, reqID, st.order, st.name, string(appBytes), stStatus,
			); err != nil {
				return err
			}
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "approval.request_create",
			RiskLevel:     "L2",
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId": cmd.WorkspaceID,
				"projectId":   projectID,
				"action":      act,
				"targetType":  targetType,
				"targetId":    targetID,
				"totalSteps":  len(steps),
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.ApprovalRequested,
			TenantID:      rc.TenantID,
			WorkspaceID:   cmd.WorkspaceID,
			ProjectID:     projectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			Payload: events.ApprovalEventPayload{
				RequestID:   reqID,
				Action:      act,
				ApproverIDs: steps[0].approverIDs,
				RequesterID: rc.ActorID,
				Comment:     summary,
				TargetType:  targetType,
				TargetID:    targetID,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.loadHydratedRequest(ctx, rc, cmd.WorkspaceID, reqID, wsRole)
}

// DecideStep approves or rejects the active stage of a pending request.
// Rejections require a non-empty comment. Multi-stage approvals activate the next step; final approval
// executes the underlying project action when applicable.
func (s *Service) DecideStep(ctx context.Context, rc reqctx.RequestContext, cmd DecideCmd) (*RequestDTO, error) {
	// Deciding needs no workspace write role: being listed on the current step is the authorization, so a
	// specific_users approver who is a workspace viewer is not stuck. API keys still need task:write.
	wsRole, err := s.authorizeWorkspace(ctx, rc, cmd.WorkspaceID, "")
	if err != nil {
		return nil, err
	}
	if rc.IsKeyOrAgent() && !rc.HasScope("task:write") {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: task:write")
	}
	decision := strings.ToLower(strings.TrimSpace(cmd.Decision))
	if decision != DecisionApproved && decision != DecisionRejected {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DECISION", "审批决定仅支持 approved 或 rejected")
	}
	comment := strings.TrimSpace(cmd.Comment)
	if utf8.RuneCountInString(comment) > MaxCommentRunes {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "COMMENT_TOO_LONG", "审批意见不能超过 1000 个字符")
	}
	if decision == DecisionRejected && comment == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "REJECT_COMMENT_REQUIRED", "驳回审批时必须填写驳回意见")
	}
	reqID := strings.TrimSpace(cmd.RequestID)
	if reqID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_REQUEST_ID", "缺少审批单 ID")
	}

	var shouldExecute bool
	var execSnapshot RequestDTO

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var req RequestDTO
		var payloadJSON string
		var execInt int
		qErr := tx.QueryRowContext(txCtx, `
			SELECT id, tenant_id, workspace_id, project_id, action, target_type, target_id,
			       title, summary, payload_json, requester_id, status, current_step, total_steps,
			       executed, execution_note, created_at_ms, updated_at_ms, decided_at_ms
			FROM phg_approval_requests
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, cmd.WorkspaceID, reqID).Scan(
			&req.ID, &req.TenantID, &req.WorkspaceID, &req.ProjectID, &req.Action, &req.TargetType, &req.TargetID,
			&req.Title, &req.Summary, &payloadJSON, &req.RequesterID, &req.Status, &req.CurrentStep, &req.TotalSteps,
			&execInt, &req.ExecutionNote, &req.CreatedAtMs, &req.UpdatedAtMs, &req.DecidedAtMs,
		)
		if errors.Is(qErr, db.ErrNoRows) {
			return errs.New(CodeNotFound, http.StatusNotFound, "APPROVAL_REQUEST_NOT_FOUND", "审批请求不存在")
		}
		if qErr != nil {
			return qErr
		}
		req.Payload = json.RawMessage(payloadJSON)

		var stepID, stepStatus, appJSON string
		sErr := tx.QueryRowContext(txCtx, `
			SELECT id, status, approver_ids_json
			FROM phg_approval_steps
			WHERE tenant_id = ? AND request_id = ? AND step_order = ?`,
			rc.TenantID, reqID, req.CurrentStep).Scan(&stepID, &stepStatus, &appJSON)
		if sErr != nil && !errors.Is(sErr, db.ErrNoRows) {
			return sErr
		}
		var approverIDs []string
		_ = json.Unmarshal([]byte(appJSON), &approverIDs)
		isApprover := sErr == nil && stepStatus == StepPending && slices.Contains(approverIDs, rc.ActorID)
		if err := s.checkStepActorAccessInTx(txCtx, tx, rc, cmd.WorkspaceID, wsRole, req.ProjectID, isApprover); err != nil {
			return err
		}
		if req.Status != StatusPending {
			return errs.New(CodeConflict, http.StatusConflict, "APPROVAL_NOT_PENDING", "该审批请求已处理或已撤销，无法再次操作")
		}
		if rc.ActorID == req.RequesterID {
			return errs.New(CodeForbidden, http.StatusForbidden, "SELF_APPROVAL_FORBIDDEN", "申请人不能自行审批自己发起的审批请求")
		}
		if sErr != nil {
			return errs.New(CodeConflict, http.StatusConflict, "APPROVAL_STEP_MISSING", "当前审批节点状态异常")
		}
		if !isApprover {
			return errs.New(CodeForbidden, http.StatusForbidden, "NOT_STEP_APPROVER", "您不是当前审批节点的授权审批人")
		}
		if s.beforeStateWrite != nil {
			s.beforeStateWrite(txCtx, tx)
		}

		now := s.nowMs()
		if decision == DecisionRejected {
			if err := execGuarded(txCtx, tx, `
				UPDATE phg_approval_steps
				SET status = ?, decided_by = ?, comment = ?, decided_at_ms = ?
				WHERE tenant_id = ? AND id = ? AND status = ?`,
				StepRejected, rc.ActorID, comment, now, rc.TenantID, stepID, StepPending,
			); err != nil {
				return err
			}
			if err := execGuarded(txCtx, tx, `
				UPDATE phg_approval_requests
				SET status = ?, updated_at_ms = ?, decided_at_ms = ?
				WHERE tenant_id = ? AND id = ? AND status = ? AND current_step = ?`,
				StatusRejected, now, now, rc.TenantID, reqID, StatusPending, req.CurrentStep,
			); err != nil {
				return err
			}
			if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
				TenantID:      rc.TenantID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				KeyID:         rc.KeyID,
				Action:        "approval.request_reject",
				RiskLevel:     "L2",
				TargetType:    events.TargetApproval,
				TargetID:      reqID,
				RequestID:     rc.RequestID,
				ClientIP:      rc.ClientIP,
				Payload: map[string]any{
					"workspaceId": cmd.WorkspaceID,
					"projectId":   req.ProjectID,
					"action":      req.Action,
					"stepOrder":   req.CurrentStep,
					"comment":     comment,
				},
				CreatedAtMs: now,
			}); err != nil {
				return err
			}
			s.events.Publish(txCtx, events.Event{
				Type:          events.ApprovalDecided,
				TenantID:      rc.TenantID,
				WorkspaceID:   cmd.WorkspaceID,
				ProjectID:     req.ProjectID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				TargetType:    events.TargetApproval,
				TargetID:      reqID,
				Payload: events.ApprovalEventPayload{
					RequestID:   reqID,
					Action:      req.Action,
					RequesterID: req.RequesterID,
					Decision:    DecisionRejected,
					Comment:     comment,
					TargetType:  req.TargetType,
					TargetID:    req.TargetID,
				},
				AtMs: now,
			})
			return nil
		}

		// Approved current step
		if err := execGuarded(txCtx, tx, `
			UPDATE phg_approval_steps
			SET status = ?, decided_by = ?, comment = ?, decided_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND status = ?`,
			StepApproved, rc.ActorID, comment, now, rc.TenantID, stepID, StepPending,
		); err != nil {
			return err
		}

		if req.CurrentStep < req.TotalSteps {
			nextStepOrder := req.CurrentStep + 1
			var nextStepID, nextAppJSON string
			if err := tx.QueryRowContext(txCtx, `
				SELECT id, approver_ids_json
				FROM phg_approval_steps
				WHERE tenant_id = ? AND request_id = ? AND step_order = ?`,
				rc.TenantID, reqID, nextStepOrder).Scan(&nextStepID, &nextAppJSON); err != nil {
				return err
			}
			var nextApprovers []string
			_ = json.Unmarshal([]byte(nextAppJSON), &nextApprovers)

			if err := execGuarded(txCtx, tx, `
				UPDATE phg_approval_steps SET status = ? WHERE tenant_id = ? AND id = ? AND status = ?`,
				StepPending, rc.TenantID, nextStepID, StepWaiting); err != nil {
				return err
			}
			if err := execGuarded(txCtx, tx, `
				UPDATE phg_approval_requests SET current_step = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND id = ? AND status = ? AND current_step = ?`,
				nextStepOrder, now, rc.TenantID, reqID, StatusPending, req.CurrentStep); err != nil {
				return err
			}
			if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
				TenantID:      rc.TenantID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				KeyID:         rc.KeyID,
				Action:        "approval.step_approve",
				RiskLevel:     "L2",
				TargetType:    events.TargetApproval,
				TargetID:      reqID,
				RequestID:     rc.RequestID,
				ClientIP:      rc.ClientIP,
				Payload: map[string]any{
					"workspaceId": cmd.WorkspaceID,
					"action":      req.Action,
					"stepOrder":   req.CurrentStep,
					"nextStep":    nextStepOrder,
					"comment":     comment,
				},
				CreatedAtMs: now,
			}); err != nil {
				return err
			}
			s.events.Publish(txCtx, events.Event{
				Type:          events.ApprovalRequested,
				TenantID:      rc.TenantID,
				WorkspaceID:   cmd.WorkspaceID,
				ProjectID:     req.ProjectID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				TargetType:    events.TargetApproval,
				TargetID:      reqID,
				Payload: events.ApprovalEventPayload{
					RequestID:   reqID,
					Action:      req.Action,
					ApproverIDs: nextApprovers,
					RequesterID: req.RequesterID,
					Comment:     comment,
					TargetType:  req.TargetType,
					TargetID:    req.TargetID,
				},
				AtMs: now,
			})
			return nil
		}

		// Final step approved!
		if err := execGuarded(txCtx, tx, `
			UPDATE phg_approval_requests
			SET status = ?, updated_at_ms = ?, decided_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND status = ? AND current_step = ?`,
			StatusApproved, now, now, rc.TenantID, reqID, StatusPending, req.CurrentStep,
		); err != nil {
			return err
		}
		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "approval.request_approve",
			RiskLevel:     "L2",
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId": cmd.WorkspaceID,
				"projectId":   req.ProjectID,
				"action":      req.Action,
				"stepOrder":   req.CurrentStep,
				"comment":     comment,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}
		s.events.Publish(txCtx, events.Event{
			Type:          events.ApprovalDecided,
			TenantID:      rc.TenantID,
			WorkspaceID:   cmd.WorkspaceID,
			ProjectID:     req.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			Payload: events.ApprovalEventPayload{
				RequestID:   reqID,
				Action:      req.Action,
				RequesterID: req.RequesterID,
				Decision:    DecisionApproved,
				Comment:     comment,
				TargetType:  req.TargetType,
				TargetID:    req.TargetID,
			},
			AtMs: now,
		})

		shouldExecute = true
		execSnapshot = req
		return nil
	})
	if err != nil {
		return nil, err
	}

	if shouldExecute {
		executed, note := s.executeApprovedTarget(ctx, rc, execSnapshot)
		execFlag := 0
		errMsg := note
		if executed {
			execFlag = 1
			errMsg = ""
		}
		nextPayload := patchPayloadExecutionError(execSnapshot.Payload, errMsg)
		// A losing concurrent execution (its claim failed) must not overwrite the record of the one that ran.
		_ = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			_, uErr := tx.ExecContext(txCtx, `
				UPDATE phg_approval_requests
				SET executed = ?, execution_note = ?, payload_json = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND id = ? AND status = ? AND (executed = 0 OR ? = 1)`,
				execFlag, note, nextPayload, s.nowMs(), rc.TenantID, reqID, StatusApproved, execFlag)
			return uErr
		})
	}

	return s.loadHydratedRequest(ctx, rc, cmd.WorkspaceID, reqID, wsRole)
}

// RetryExecute re-attempts post-approval target execution for an approved request whose executed flag is still 0.
// Allowed for the requester, any approver on the request, or workspace owner/admin.
func (s *Service) RetryExecute(ctx context.Context, rc reqctx.RequestContext, workspaceID, requestID string) (*RequestDTO, error) {
	wsRole, err := s.authorizeWorkspace(ctx, rc, workspaceID, "")
	if err != nil {
		return nil, err
	}
	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_REQUEST_ID", "缺少审批单 ID")
	}

	var req RequestDTO
	var payloadJSON string
	var execInt int
	err = s.db.QueryRowContext(ctx, `
		SELECT id, tenant_id, workspace_id, project_id, action, target_type, target_id,
		       title, summary, payload_json, requester_id, status, current_step, total_steps,
		       executed, execution_note, created_at_ms, updated_at_ms, decided_at_ms
		FROM phg_approval_requests
		WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
		rc.TenantID, workspaceID, reqID).Scan(
		&req.ID, &req.TenantID, &req.WorkspaceID, &req.ProjectID, &req.Action, &req.TargetType, &req.TargetID,
		&req.Title, &req.Summary, &payloadJSON, &req.RequesterID, &req.Status, &req.CurrentStep, &req.TotalSteps,
		&execInt, &req.ExecutionNote, &req.CreatedAtMs, &req.UpdatedAtMs, &req.DecidedAtMs,
	)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "APPROVAL_REQUEST_NOT_FOUND", "审批请求不存在")
	}
	if err != nil {
		return nil, err
	}
	req.Executed = execInt == 1
	if strings.TrimSpace(payloadJSON) == "" {
		payloadJSON = "{}"
	}
	req.Payload = json.RawMessage(payloadJSON)

	stepsMap, err := s.loadHydratedStepsBatch(ctx, rc.TenantID, []string{req.ID})
	if err != nil {
		return nil, err
	}
	req.Steps = stepsMap[req.ID]

	isAnyApprover := false
	for _, st := range req.Steps {
		if st.DecidedBy == rc.ActorID || slices.Contains(st.ApproverIDs, rc.ActorID) {
			isAnyApprover = true
			break
		}
	}
	isAdmin := rc.PrincipalType == reqctx.PrincipalSystem || wsRole == "owner" || wsRole == "admin"
	isRequester := req.RequesterID == rc.ActorID

	if !rc.IsProjectAllowed(req.ProjectID) {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "目标项目不在 API 密钥允许范围内")
	}
	if !isAdmin && !isAnyApprover {
		accessible, err := s.canAccessRequestProject(ctx, rc, workspaceID, wsRole, req.ProjectID)
		if err != nil {
			return nil, err
		}
		if !accessible {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "APPROVAL_REQUEST_NOT_FOUND", "审批请求不存在")
		}
	}
	if !isAdmin && !isRequester && !isAnyApprover {
		return nil, errs.New(CodeForbidden, http.StatusForbidden, "RETRY_EXECUTE_FORBIDDEN", "仅申请人、审批人或空间管理员可重试执行该审批单")
	}
	if rc.IsKeyOrAgent() {
		if req.Action == ActionTimesheetSubmit {
			if !rc.HasScope("timesheet:write") && !rc.HasScope("task:write") {
				return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少重试执行权限")
			}
		} else if !rc.HasScope("task:write") {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: task:write")
		}
	}

	if req.Status != StatusApproved || req.Executed {
		return nil, errs.New(CodeConflict, http.StatusConflict, "APPROVAL_NOT_RETRYABLE", "仅已通过且尚未执行成功的审批单支持重试执行")
	}

	executed, note := s.executeApprovedTarget(ctx, rc, req)
	now := s.nowMs()
	if executed {
		nextPayload := patchPayloadExecutionError(req.Payload, "")
		if err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_approval_requests
				SET executed = 1, execution_note = ?, payload_json = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND id = ? AND status = ?`,
				note, nextPayload, now, rc.TenantID, reqID, StatusApproved); err != nil {
				return err
			}
			_, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
				TenantID:      rc.TenantID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				KeyID:         rc.KeyID,
				Action:        "approval.retry_execute",
				RiskLevel:     "L2",
				TargetType:    events.TargetApproval,
				TargetID:      reqID,
				RequestID:     rc.RequestID,
				ClientIP:      rc.ClientIP,
				Payload: map[string]any{
					"workspaceId": workspaceID,
					"projectId":   req.ProjectID,
					"action":      req.Action,
					"success":     true,
					"note":        note,
				},
				CreatedAtMs: now,
			})
			return err
		}); err != nil {
			return nil, err
		}
		return s.loadHydratedRequest(ctx, rc, workspaceID, reqID, wsRole)
	}

	nextPayload := patchPayloadExecutionError(req.Payload, note)
	_ = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_approval_requests
			SET executed = 0, execution_note = ?, payload_json = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND status = ? AND executed = 0`,
			note, nextPayload, now, rc.TenantID, reqID, StatusApproved); err != nil {
			return err
		}
		_, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "approval.retry_execute",
			RiskLevel:     "L2",
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId": workspaceID,
				"projectId":   req.ProjectID,
				"action":      req.Action,
				"success":     false,
				"error":       note,
			},
			CreatedAtMs: now,
		})
		return err
	})
	return nil, errs.New(CodeConflict, http.StatusConflict, "APPROVAL_EXECUTION_FAILED", note)
}

func (s *Service) executeApprovedTarget(ctx context.Context, approverRC reqctx.RequestContext, req RequestDTO) (bool, string) {
	// Use system principal when executing approved workspace-governed project actions so authorized
	// non-admin approvers (e.g. project_owner or specific_users) can still trigger final state transitions
	// while preserving approverRC.ActorID for audit attribution.
	execRC := approverRC
	execRC.PrincipalType = reqctx.PrincipalSystem

	var payloadMap map[string]any
	if len(req.Payload) > 0 {
		_ = json.Unmarshal(req.Payload, &payloadMap)
	}
	if payloadMap == nil {
		payloadMap = map[string]any{}
	}
	// Gated services accept the call only because ctx carries this approved request (claimed once).
	ctx = withApprovedExecution(ctx, req.ID)

	switch req.Action {
	case ActionProjectComplete:
		if s.prjSvc == nil {
			return false, "审批已通过（项目服务未挂载，需手动执行结项）"
		}
		pid := strings.TrimSpace(req.ProjectID)
		if pid == "" || !s.projectBelongsToWorkspace(ctx, approverRC.TenantID, req.WorkspaceID, pid) {
			return false, "审批已通过，但目标项目不存在或不属于当前工作空间"
		}
		forceComplete, _ := payloadMap["forceCompleteUnfinished"].(bool)
		dto, err := s.prjSvc.TransitionProjectStatus(ctx, execRC, project.TransitionProjectCmd{
			ProjectID:               pid,
			TargetStatus:            project.ProjectCompleted,
			ForceCompleteUnfinished: forceComplete,
		})
		if err != nil {
			return false, "审批已通过，自动结项未完成：" + err.Error()
		}
		if s.roomNotifier != nil {
			s.roomNotifier.BroadcastExternalMutation(approverRC.TenantID, pid, "approval.project.complete", dto.Rev)
		}
		return true, fmt.Sprintf("已自动执行项目结项（rev=%d）", dto.Rev)

	case ActionMilestoneSignoff:
		if s.prjSvc == nil {
			return false, "审批已通过（项目服务未挂载，需手动验收里程碑）"
		}
		pid := strings.TrimSpace(req.ProjectID)
		mlsID := req.TargetID
		if mlsID == "" {
			mlsID, _ = payloadMap["milestoneId"].(string)
		}
		if pid == "" || mlsID == "" || !s.projectBelongsToWorkspace(ctx, approverRC.TenantID, req.WorkspaceID, pid) {
			return false, "审批已通过，但缺少有效项目或里程碑标识"
		}
		achieved := project.MilestoneAchieved
		mls, err := s.prjSvc.UpdateMilestone(ctx, execRC, project.UpdateMilestoneCmd{
			ProjectID:   pid,
			MilestoneID: mlsID,
			Status:      &achieved,
		})
		if err != nil {
			return false, "审批已通过，自动验收里程碑失败：" + err.Error()
		}
		if s.roomNotifier != nil {
			var rev int64
			_ = s.db.QueryRowContext(ctx, `SELECT rev FROM phg_projects WHERE tenant_id = ? AND id = ?`, approverRC.TenantID, pid).Scan(&rev)
			if rev > 0 {
				s.roomNotifier.BroadcastExternalMutation(approverRC.TenantID, pid, "approval.milestone.signoff", rev)
			}
		}
		return true, fmt.Sprintf("已自动验收里程碑「%s」", mls.Name)

	case ActionBaselineReset:
		if s.prjSvc == nil {
			return false, "审批已通过（项目服务未挂载，需手动捕获基线）"
		}
		pid := strings.TrimSpace(req.ProjectID)
		if pid == "" || !s.projectBelongsToWorkspace(ctx, approverRC.TenantID, req.WorkspaceID, pid) {
			return false, "审批已通过，但目标项目不存在或不属于当前工作空间"
		}
		name, _ := payloadMap["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			name = strings.TrimSpace(req.Title)
		}
		if utf8.RuneCountInString(name) > 80 {
			name = string([]rune(name)[:80])
		}
		note, _ := payloadMap["note"].(string)
		if strings.TrimSpace(note) == "" {
			note = req.Summary
		}
		setAsActive := true
		if v, ok := payloadMap["setAsActive"].(bool); ok {
			setAsActive = v
		}
		bsl, err := s.prjSvc.CaptureBaseline(ctx, execRC, project.CaptureBaselineCmd{
			ProjectID:   pid,
			Name:        name,
			Note:        note,
			SetAsActive: setAsActive,
		})
		if err != nil {
			return false, "审批已通过，自动捕获基线失败：" + err.Error()
		}
		if s.roomNotifier != nil {
			var rev int64
			_ = s.db.QueryRowContext(ctx, `SELECT rev FROM phg_projects WHERE tenant_id = ? AND id = ?`, approverRC.TenantID, pid).Scan(&rev)
			if rev > 0 {
				s.roomNotifier.BroadcastExternalMutation(approverRC.TenantID, pid, "approval.baseline.reset", rev)
			}
		}
		return true, fmt.Sprintf("已自动捕获并重设基线「%s」(%s)", bsl.Name, bsl.ID)

	case ActionPlanChange:
		if s.aiSvc == nil {
			return false, "审批已通过（AI 服务未挂载，需手动应用排期提案）"
		}
		pid := strings.TrimSpace(req.ProjectID)
		proposalID := strings.TrimSpace(req.TargetID)
		expectedHash, _ := payloadMap["payloadHash"].(string)
		if pid == "" || proposalID == "" || expectedHash == "" || !s.projectBelongsToWorkspace(ctx, approverRC.TenantID, req.WorkspaceID, pid) {
			return false, "审批已通过，但审批单缺少服务端记录的提案快照，无法安全应用"
		}
		if approverRC.PrincipalType != reqctx.PrincipalUserJWT {
			return false, "审批已通过，但计划变更提案须由人类登录会话确认应用"
		}
		claimed, err := s.aiSvc.ClaimHumanToken(ctx, approverRC, pid, proposalID)
		if err != nil {
			return false, "审批已通过，计划变更提案认领失败：" + err.Error()
		}
		// Apply only the exact plan the approvers reviewed.
		if claimed.PayloadHash != expectedHash {
			return false, "审批已通过，但排期提案内容与审批时不一致（摘要校验失败），已拒绝应用，请基于最新提案重新提交计划变更申请"
		}
		if _, err := s.aiSvc.ConfirmProposal(ctx, approverRC, pid, proposalID, claimed.ConfirmToken, expectedHash); err != nil {
			return false, "审批已通过，计划变更提案原子应用失败：" + err.Error()
		}
		return true, fmt.Sprintf("已原子应用计划变更提案 %s", proposalID)

	case ActionProjectDelete:
		if s.prjSvc == nil {
			return false, "审批已通过（项目服务未挂载，需手动删除项目）"
		}
		pid := strings.TrimSpace(req.ProjectID)
		if pid == "" || !s.projectBelongsToWorkspace(ctx, approverRC.TenantID, req.WorkspaceID, pid) {
			return false, "审批已通过，但目标项目不存在或不属于当前工作空间"
		}
		if err := s.prjSvc.DeleteProject(ctx, execRC, pid, ""); err != nil {
			return false, "审批已通过，自动删除项目失败：" + err.Error()
		}
		if ev, ok := s.roomNotifier.(projectRoomEvictor); ok {
			ev.EvictProjectRoom(approverRC.TenantID, pid)
		}
		return true, "已自动删除项目"

	case ActionTimesheetSubmit:
		if s.timesheetSvc == nil {
			return false, "审批已通过（工时服务未挂载，需手动提交工时）"
		}
		weekStart, _ := payloadMap["weekStart"].(string)
		if strings.TrimSpace(weekStart) == "" {
			return false, "审批已通过，但审批单缺少工时周信息"
		}
		// The week belongs to the requester, so it is submitted on their behalf.
		tsRC := execRC
		tsRC.ActorID = req.RequesterID
		tsRC.KeyID = ""
		tsRC.AllowedScopes = nil
		tsRC.AllowedProjects = nil
		if _, err := s.timesheetSvc.SubmitPeriod(ctx, tsRC, req.WorkspaceID, weekStart); err != nil {
			return false, "审批已通过，自动提交工时失败：" + err.Error()
		}
		return true, fmt.Sprintf("已自动提交 %s 周工时", weekStart)

	default:
		return true, "审批已通过"
	}
}

// projectRoomEvictor is implemented by the collab coordinator; deleted projects must drop their live room.
type projectRoomEvictor interface {
	EvictProjectRoom(tenantID, projectID string)
}

// DelegateStep transfers a pending step from the calling approver to another active workspace member.
func (s *Service) DelegateStep(ctx context.Context, rc reqctx.RequestContext, cmd DelegateCmd) (*RequestDTO, error) {
	// Like deciding, delegating is authorized by being on the current step, not by a workspace write role.
	wsRole, err := s.authorizeWorkspace(ctx, rc, cmd.WorkspaceID, "")
	if err != nil {
		return nil, err
	}
	if rc.IsKeyOrAgent() && !rc.HasScope("task:write") {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: task:write")
	}
	targetUID := strings.TrimSpace(cmd.TargetUserID)
	if targetUID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "MISSING_TARGET_USER", "请选择要转交的目标审批人")
	}
	if targetUID == rc.ActorID {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "CANNOT_DELEGATE_TO_SELF", "不能将审批转交给自己")
	}
	comment := strings.TrimSpace(cmd.Comment)
	if utf8.RuneCountInString(comment) > MaxCommentRunes {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "COMMENT_TOO_LONG", "转交说明不能超过 1000 个字符")
	}
	reqID := strings.TrimSpace(cmd.RequestID)
	if reqID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_REQUEST_ID", "缺少审批单 ID")
	}

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		valid, err := s.filterActiveWorkspaceMembers(txCtx, tx, rc.TenantID, cmd.WorkspaceID, []string{targetUID})
		if err != nil {
			return err
		}
		if len(valid) != 1 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DELEGATE_TARGET", "目标转交人不是当前工作空间的活跃成员")
		}

		var reqStatus, action, projectID, requesterID, targetType, targetID string
		var currentStep int
		qErr := tx.QueryRowContext(txCtx, `
			SELECT status, action, project_id, requester_id, target_type, target_id, current_step
			FROM phg_approval_requests
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, cmd.WorkspaceID, reqID).Scan(
			&reqStatus, &action, &projectID, &requesterID, &targetType, &targetID, &currentStep,
		)
		if errors.Is(qErr, db.ErrNoRows) {
			return errs.New(CodeNotFound, http.StatusNotFound, "APPROVAL_REQUEST_NOT_FOUND", "审批请求不存在")
		}
		if qErr != nil {
			return qErr
		}

		var stepID, stepStatus, appJSON, stepComment string
		sErr := tx.QueryRowContext(txCtx, `
			SELECT id, status, approver_ids_json, comment
			FROM phg_approval_steps
			WHERE tenant_id = ? AND request_id = ? AND step_order = ?`,
			rc.TenantID, reqID, currentStep).Scan(&stepID, &stepStatus, &appJSON, &stepComment)
		if sErr != nil && !errors.Is(sErr, db.ErrNoRows) {
			return sErr
		}
		var approverIDs []string
		_ = json.Unmarshal([]byte(appJSON), &approverIDs)
		isApprover := sErr == nil && stepStatus == StepPending && slices.Contains(approverIDs, rc.ActorID)
		if err := s.checkStepActorAccessInTx(txCtx, tx, rc, cmd.WorkspaceID, wsRole, projectID, isApprover); err != nil {
			return err
		}
		if reqStatus != StatusPending {
			return errs.New(CodeConflict, http.StatusConflict, "APPROVAL_NOT_PENDING", "仅待审批状态的请求支持转交")
		}
		if sErr != nil {
			return errs.New(CodeConflict, http.StatusConflict, "APPROVAL_STEP_MISSING", "当前审批节点状态异常")
		}
		if !isApprover {
			return errs.New(CodeForbidden, http.StatusForbidden, "NOT_STEP_APPROVER", "您不是当前审批节点的授权审批人")
		}
		if targetUID == requesterID {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "DELEGATE_TO_REQUESTER_FORBIDDEN", "不能转交给发起人本人，发起人无法自审")
		}
		if slices.Contains(approverIDs, targetUID) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "DELEGATE_ALREADY_APPROVER", "目标成员已在当前审批节点的审批人列表中")
		}
		// The delegate becomes an approver who may act regardless of project visibility, so handing a private
		// project's request to someone outside it would both leak it and leave it undecidable.
		if projectID != "" {
			visible, err := s.filterProjectVisibleUsers(txCtx, tx, rc.TenantID, cmd.WorkspaceID, projectID, valid)
			if err != nil {
				return err
			}
			if len(visible) != 1 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "DELEGATE_CANNOT_ACCESS_PROJECT", "目标转交人无权访问该项目，请先将其加入项目成员")
			}
		}
		if s.beforeStateWrite != nil {
			s.beforeStateWrite(txCtx, tx)
		}

		nextApprovers := make([]string, 0, len(approverIDs))
		for _, uid := range approverIDs {
			if uid == rc.ActorID {
				nextApprovers = append(nextApprovers, targetUID)
			} else {
				nextApprovers = append(nextApprovers, uid)
			}
		}
		nextApprovers = uniqueNonEmpty(nextApprovers)
		nextBytes, _ := json.Marshal(nextApprovers)
		now := s.nowMs()

		actorLabel := rc.ActorID
		var actorName string
		if nErr := tx.QueryRowContext(txCtx, `SELECT display_name FROM phg_users WHERE tenant_id = ? AND id = ?`, rc.TenantID, rc.ActorID).Scan(&actorName); nErr == nil && strings.TrimSpace(actorName) != "" {
			actorLabel = strings.TrimSpace(actorName)
		}
		delegationNote := fmt.Sprintf("由 %s 转交", actorLabel)
		if comment != "" {
			delegationNote = fmt.Sprintf("由 %s 转交：%s", actorLabel, comment)
		}
		nextComment := delegationNote
		if strings.TrimSpace(stepComment) != "" {
			nextComment = strings.TrimSpace(stepComment) + "\n" + delegationNote
		}
		if runes := []rune(nextComment); len(runes) > MaxCommentRunes {
			nextComment = string(runes[:MaxCommentRunes])
		}

		// Matching the approver list that was read keeps a concurrent delegate or decision from being lost.
		if err := execGuarded(txCtx, tx, `
			UPDATE phg_approval_steps
			SET approver_ids_json = ?, comment = ?
			WHERE tenant_id = ? AND id = ? AND status = ? AND approver_ids_json = ?`,
			string(nextBytes), nextComment, rc.TenantID, stepID, StepPending, appJSON); err != nil {
			return err
		}
		if err := execGuarded(txCtx, tx, `
			UPDATE phg_approval_requests SET updated_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND status = ? AND current_step = ?`,
			now, rc.TenantID, reqID, StatusPending, currentStep); err != nil {
			return err
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "approval.step_delegate",
			RiskLevel:     "L2",
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":  cmd.WorkspaceID,
				"stepOrder":    currentStep,
				"fromUserId":   rc.ActorID,
				"targetUserId": targetUID,
				"comment":      comment,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		notifyComment := comment
		if notifyComment == "" {
			notifyComment = "原审批人已将此审批转交给你处理"
		}
		s.events.Publish(txCtx, events.Event{
			Type:          events.ApprovalRequested,
			TenantID:      rc.TenantID,
			WorkspaceID:   cmd.WorkspaceID,
			ProjectID:     projectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			Payload: events.ApprovalEventPayload{
				RequestID:   reqID,
				Action:      action,
				ApproverIDs: []string{targetUID},
				RequesterID: requesterID,
				Comment:     notifyComment,
				TargetType:  targetType,
				TargetID:    targetID,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.loadHydratedRequest(ctx, rc, cmd.WorkspaceID, reqID, wsRole)
}

// CancelRequest allows the requester (or a workspace admin/owner) to cancel a pending request.
func (s *Service) CancelRequest(ctx context.Context, rc reqctx.RequestContext, workspaceID, requestID string) (*RequestDTO, error) {
	wsRole, err := s.authorizeWorkspace(ctx, rc, workspaceID, "")
	if err != nil {
		return nil, err
	}
	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_REQUEST_ID", "缺少审批单 ID")
	}

	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var status, action, projectID, requesterID, targetType, targetID string
		qErr := tx.QueryRowContext(txCtx, `
			SELECT status, action, project_id, requester_id, target_type, target_id
			FROM phg_approval_requests
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, reqID).Scan(
			&status, &action, &projectID, &requesterID, &targetType, &targetID,
		)
		if errors.Is(qErr, db.ErrNoRows) {
			return errs.New(CodeNotFound, http.StatusNotFound, "APPROVAL_REQUEST_NOT_FOUND", "审批请求不存在")
		}
		if qErr != nil {
			return qErr
		}
		if err := s.checkRequestProjectAccessInTx(txCtx, tx, rc, workspaceID, wsRole, projectID); err != nil {
			return err
		}
		if requesterID != rc.ActorID && wsRole != "owner" && wsRole != "admin" {
			return errs.New(CodeForbidden, http.StatusForbidden, "CANCEL_FORBIDDEN", "仅申请人本人或空间管理员可以撤销审批请求")
		}
		// Allow any workspace member (including viewer/commenter) to cancel their own timesheet.submit request,
		// while preserving task:write guards on project-modifying approval actions.
		if action == ActionTimesheetSubmit {
			if rc.IsKeyOrAgent() && !rc.HasScope("timesheet:write") && !rc.HasScope("task:write") {
				return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少撤销工时审批权限")
			}
		} else {
			if rc.IsKeyOrAgent() && !rc.HasScope("task:write") {
				return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: task:write")
			}
			if wsRole != "owner" && wsRole != "admin" && !roleAllowsApprovalScope(wsRole, "task:write") {
				return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前角色权限不足")
			}
		}
		if status != StatusPending {
			return errs.New(CodeConflict, http.StatusConflict, "APPROVAL_NOT_PENDING", "该审批请求已结束，无法撤销")
		}
		if s.beforeStateWrite != nil {
			s.beforeStateWrite(txCtx, tx)
		}

		now := s.nowMs()
		if err := execGuarded(txCtx, tx, `
			UPDATE phg_approval_requests
			SET status = ?, updated_at_ms = ?, decided_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND status = ?`,
			StatusCancelled, now, now, rc.TenantID, reqID, StatusPending); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_approval_steps
			SET decided_by = ?, comment = CASE WHEN comment = '' THEN '申请已撤销' ELSE comment END, decided_at_ms = ?
			WHERE tenant_id = ? AND request_id = ? AND status IN (?, ?)`,
			rc.ActorID, now, rc.TenantID, reqID, StepPending, StepWaiting); err != nil {
			return err
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "approval.request_cancel",
			RiskLevel:     "L2",
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId": workspaceID,
				"action":      action,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.ApprovalDecided,
			TenantID:      rc.TenantID,
			WorkspaceID:   workspaceID,
			ProjectID:     projectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetApproval,
			TargetID:      reqID,
			Payload: events.ApprovalEventPayload{
				RequestID:   reqID,
				Action:      action,
				RequesterID: requesterID,
				Decision:    StatusCancelled,
				TargetType:  targetType,
				TargetID:    targetID,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.loadHydratedRequest(ctx, rc, workspaceID, reqID, wsRole)
}

// GetRequest loads a single approval request with hydrated step and user info.
func (s *Service) GetRequest(ctx context.Context, rc reqctx.RequestContext, workspaceID, requestID string) (*RequestDTO, error) {
	wsRole, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read")
	if err != nil {
		return nil, err
	}
	req, err := s.loadHydratedRequest(ctx, rc, workspaceID, strings.TrimSpace(requestID), wsRole)
	if err != nil {
		return nil, err
	}
	accessible, err := s.canAccessRequestProject(ctx, rc, workspaceID, wsRole, req.ProjectID)
	if err != nil {
		return nil, err
	}
	// The current step's approvers must be able to open the request they are asked to decide, even when
	// project visibility would hide it from them.
	if !accessible && !(rc.IsProjectAllowed(req.ProjectID) && isCurrentStepApprover(rc.ActorID, req)) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "APPROVAL_REQUEST_NOT_FOUND", "审批请求不存在")
	}
	if !s.canViewRequest(rc.ActorID, wsRole, req) {
		return nil, errs.New(CodeForbidden, http.StatusForbidden, "APPROVAL_VIEW_FORBIDDEN", "无权查看该审批请求")
	}
	return req, nil
}

// ListRequests lists workspace approval requests filtered by scope ("pending_me"|"mine"|"all") and optional status.
func (s *Service) ListRequests(ctx context.Context, rc reqctx.RequestContext, workspaceID, scope, statusFilter string) ([]RequestDTO, error) {
	wsRole, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read")
	if err != nil {
		return nil, err
	}
	sc := strings.TrimSpace(scope)
	if sc == "" {
		sc = ScopePendingMe
	}
	switch sc {
	case ScopePendingMe, ScopeMine, ScopeAll:
	default:
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_SCOPE", "scope 仅支持 pending_me、mine 或 all")
	}
	st := strings.TrimSpace(statusFilter)
	if st != "" && !IsValidStatus(st) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_STATUS", "无效的审批状态筛选")
	}

	query := `
		SELECT r.id, r.tenant_id, r.workspace_id, r.project_id,
		       COALESCE(p.code, ''), COALESCE(p.name, ''),
		       COALESCE(p.visibility, 'workspace'), COALESCE(pm.role, ''),
		       r.action, r.target_type, r.target_id, r.title, r.summary, r.payload_json,
		       r.requester_id, COALESCE(u.display_name, ''), COALESCE(u.avatar_color, '#4F46E5'),
		       r.status, r.current_step, r.total_steps, r.executed, r.execution_note,
		       r.created_at_ms, r.updated_at_ms, r.decided_at_ms
		FROM phg_approval_requests r
		LEFT JOIN phg_projects p ON p.id = r.project_id AND p.tenant_id = r.tenant_id
		LEFT JOIN phg_project_members pm ON pm.tenant_id = r.tenant_id AND pm.project_id = r.project_id AND pm.user_id = ?
		LEFT JOIN phg_users u ON u.id = r.requester_id AND u.tenant_id = r.tenant_id
		WHERE r.tenant_id = ? AND r.workspace_id = ?`
	args := []any{rc.ActorID, rc.TenantID, workspaceID}

	if sc == ScopeMine {
		query += ` AND r.requester_id = ?`
		args = append(args, rc.ActorID)
	}
	if sc == ScopePendingMe {
		query += ` AND r.status = 'pending'`
	} else if st != "" {
		query += ` AND r.status = ?`
		args = append(args, st)
	}
	query += ` ORDER BY r.created_at_ms DESC, r.id DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}

	rawList := make([]RequestDTO, 0)
	reqIDs := make([]string, 0)
	// hiddenByProject marks private-project rows the caller can only see as a current-step approver; that
	// needs the steps, which are loaded below.
	hiddenByProject := make([]bool, 0)
	for rows.Next() {
		var r RequestDTO
		var visibility, prjRole string
		var payloadJSON string
		var execInt int
		if err := rows.Scan(
			&r.ID, &r.TenantID, &r.WorkspaceID, &r.ProjectID,
			&r.ProjectCode, &r.ProjectName,
			&visibility, &prjRole,
			&r.Action, &r.TargetType, &r.TargetID, &r.Title, &r.Summary, &payloadJSON,
			&r.RequesterID, &r.RequesterName, &r.RequesterAvatarColor,
			&r.Status, &r.CurrentStep, &r.TotalSteps, &execInt, &r.ExecutionNote,
			&r.CreatedAtMs, &r.UpdatedAtMs, &r.DecidedAtMs,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !rc.IsProjectAllowed(r.ProjectID) {
			continue
		}
		hidden := r.ProjectID != "" && rc.PrincipalType != reqctx.PrincipalSystem && wsRole != "owner" && wsRole != "admin" && visibility == "private" && prjRole == ""
		r.Executed = execInt == 1
		if strings.TrimSpace(payloadJSON) == "" {
			payloadJSON = "{}"
		}
		r.Payload = json.RawMessage(payloadJSON)
		r.ExecutionError = extractExecutionError(r.Payload)
		rawList = append(rawList, r)
		reqIDs = append(reqIDs, r.ID)
		hiddenByProject = append(hiddenByProject, hidden)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	if len(rawList) == 0 {
		return []RequestDTO{}, nil
	}

	stepsByReq, err := s.loadHydratedStepsBatch(ctx, rc.TenantID, reqIDs)
	if err != nil {
		return nil, err
	}

	keyCanWrite := !rc.IsKeyOrAgent() || rc.HasScope("task:write")
	keyCanCancelTS := !rc.IsKeyOrAgent() || rc.HasScope("timesheet:write") || rc.HasScope("task:write")
	canWrite := roleAllowsApprovalScope(wsRole, "task:write") && keyCanWrite
	out := make([]RequestDTO, 0, len(rawList))
	for i := range rawList {
		r := rawList[i]
		r.Steps = stepsByReq[r.ID]
		if r.Steps == nil {
			r.Steps = []StepDTO{}
		}
		projectCancelledSteps(r.Status, r.Steps)
		isApprover := isCurrentStepApprover(rc.ActorID, &r)
		if hiddenByProject[i] && !isApprover {
			continue
		}
		r.CanDecide = keyCanWrite && isApprover
		if r.Action == ActionTimesheetSubmit {
			r.CanCancel = keyCanCancelTS && r.Status == StatusPending && (r.RequesterID == rc.ActorID || wsRole == "owner" || wsRole == "admin")
		} else {
			r.CanCancel = canWrite && r.Status == StatusPending && (r.RequesterID == rc.ActorID || wsRole == "owner" || wsRole == "admin")
		}

		switch sc {
		case ScopePendingMe:
			if !r.CanDecide {
				continue
			}
		case ScopeAll:
			if !s.canViewRequest(rc.ActorID, wsRole, &r) {
				continue
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func isCurrentStepApprover(actorID string, req *RequestDTO) bool {
	if req.Status != StatusPending || req.RequesterID == actorID {
		return false
	}
	for _, st := range req.Steps {
		if st.StepOrder == req.CurrentStep && st.Status == StepPending && slices.Contains(st.ApproverIDs, actorID) {
			return true
		}
	}
	return false
}

func (s *Service) canViewRequest(actorID, wsRole string, req *RequestDTO) bool {
	if wsRole == "owner" || wsRole == "admin" {
		return true
	}
	if req.RequesterID == actorID {
		return true
	}
	for _, st := range req.Steps {
		if st.DecidedBy == actorID || slices.Contains(st.ApproverIDs, actorID) {
			return true
		}
	}
	return false
}

func (s *Service) loadHydratedRequest(ctx context.Context, rc reqctx.RequestContext, workspaceID, reqID, wsRole string) (*RequestDTO, error) {
	var r RequestDTO
	var payloadJSON string
	var execInt int
	err := s.db.QueryRowContext(ctx, `
		SELECT r.id, r.tenant_id, r.workspace_id, r.project_id,
		       COALESCE(p.code, ''), COALESCE(p.name, ''),
		       r.action, r.target_type, r.target_id, r.title, r.summary, r.payload_json,
		       r.requester_id, COALESCE(u.display_name, ''), COALESCE(u.avatar_color, '#4F46E5'),
		       r.status, r.current_step, r.total_steps, r.executed, r.execution_note,
		       r.created_at_ms, r.updated_at_ms, r.decided_at_ms
		FROM phg_approval_requests r
		LEFT JOIN phg_projects p ON p.id = r.project_id AND p.tenant_id = r.tenant_id
		LEFT JOIN phg_users u ON u.id = r.requester_id AND u.tenant_id = r.tenant_id
		WHERE r.tenant_id = ? AND r.workspace_id = ? AND r.id = ?`,
		rc.TenantID, workspaceID, reqID).Scan(
		&r.ID, &r.TenantID, &r.WorkspaceID, &r.ProjectID,
		&r.ProjectCode, &r.ProjectName,
		&r.Action, &r.TargetType, &r.TargetID, &r.Title, &r.Summary, &payloadJSON,
		&r.RequesterID, &r.RequesterName, &r.RequesterAvatarColor,
		&r.Status, &r.CurrentStep, &r.TotalSteps, &execInt, &r.ExecutionNote,
		&r.CreatedAtMs, &r.UpdatedAtMs, &r.DecidedAtMs,
	)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "APPROVAL_REQUEST_NOT_FOUND", "审批请求不存在")
	}
	if err != nil {
		return nil, err
	}
	r.Executed = execInt == 1
	if strings.TrimSpace(payloadJSON) == "" {
		payloadJSON = "{}"
	}
	r.Payload = json.RawMessage(payloadJSON)
	r.ExecutionError = extractExecutionError(r.Payload)

	stepsMap, err := s.loadHydratedStepsBatch(ctx, rc.TenantID, []string{r.ID})
	if err != nil {
		return nil, err
	}
	r.Steps = stepsMap[r.ID]
	if r.Steps == nil {
		r.Steps = []StepDTO{}
	}
	projectCancelledSteps(r.Status, r.Steps)
	keyCanWrite := !rc.IsKeyOrAgent() || rc.HasScope("task:write")
	keyCanCancelTS := !rc.IsKeyOrAgent() || rc.HasScope("timesheet:write") || rc.HasScope("task:write")
	canWrite := roleAllowsApprovalScope(wsRole, "task:write") && keyCanWrite
	// Being on the current step is what authorizes a decision, whatever the workspace role.
	r.CanDecide = keyCanWrite && rc.IsProjectAllowed(r.ProjectID) && isCurrentStepApprover(rc.ActorID, &r)
	if r.Action == ActionTimesheetSubmit {
		r.CanCancel = keyCanCancelTS && r.Status == StatusPending && (r.RequesterID == rc.ActorID || wsRole == "owner" || wsRole == "admin")
	} else {
		r.CanCancel = canWrite && r.Status == StatusPending && (r.RequesterID == rc.ActorID || wsRole == "owner" || wsRole == "admin")
	}
	return &r, nil
}

func (s *Service) loadHydratedStepsBatch(ctx context.Context, tenantID string, reqIDs []string) (map[string][]StepDTO, error) {
	out := make(map[string][]StepDTO, len(reqIDs))
	if len(reqIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(reqIDs))
	args := make([]any, 0, 1+len(reqIDs))
	args = append(args, tenantID)
	for i, rid := range reqIDs {
		placeholders[i] = "?"
		args = append(args, rid)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, request_id, step_order, name, approver_ids_json, status, decided_by, comment, decided_at_ms
		FROM phg_approval_steps
		WHERE tenant_id = ? AND request_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY request_id ASC, step_order ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	userIDSet := make(map[string]struct{})
	for rows.Next() {
		var st StepDTO
		var appJSON string
		if err := rows.Scan(&st.ID, &st.RequestID, &st.StepOrder, &st.Name, &appJSON, &st.Status, &st.DecidedBy, &st.Comment, &st.DecidedAtMs); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(appJSON), &st.ApproverIDs)
		if st.ApproverIDs == nil {
			st.ApproverIDs = []string{}
		}
		for _, uid := range st.ApproverIDs {
			if uid != "" {
				userIDSet[uid] = struct{}{}
			}
		}
		if st.DecidedBy != "" {
			userIDSet[st.DecidedBy] = struct{}{}
		}
		out[st.RequestID] = append(out[st.RequestID], st)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// Batch load user display names and avatar colors.
	userMap := make(map[string]ApproverUserDTO, len(userIDSet))
	if len(userIDSet) > 0 {
		uPlaceholders := make([]string, 0, len(userIDSet))
		uArgs := make([]any, 0, 1+len(userIDSet))
		uArgs = append(uArgs, tenantID)
		for uid := range userIDSet {
			uPlaceholders = append(uPlaceholders, "?")
			uArgs = append(uArgs, uid)
		}
		uRows, err := s.db.QueryContext(ctx, `
			SELECT id, display_name, avatar_color
			FROM phg_users
			WHERE tenant_id = ? AND id IN (`+strings.Join(uPlaceholders, ",")+`)`, uArgs...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = uRows.Close() }()
		for uRows.Next() {
			var u ApproverUserDTO
			if err := uRows.Scan(&u.UserID, &u.DisplayName, &u.AvatarColor); err != nil {
				return nil, err
			}
			userMap[u.UserID] = u
		}
		if err := uRows.Err(); err != nil {
			return nil, err
		}
	}

	for rid, steps := range out {
		for i := range steps {
			approvers := make([]ApproverUserDTO, 0, len(steps[i].ApproverIDs))
			for _, uid := range steps[i].ApproverIDs {
				if u, ok := userMap[uid]; ok {
					approvers = append(approvers, u)
				} else {
					approvers = append(approvers, ApproverUserDTO{UserID: uid, DisplayName: uid, AvatarColor: "#4F46E5"})
				}
			}
			steps[i].Approvers = approvers
			if steps[i].DecidedBy != "" {
				if u, ok := userMap[steps[i].DecidedBy]; ok {
					steps[i].DecidedByName = u.DisplayName
				}
			}
		}
		out[rid] = steps
	}
	return out, nil
}
