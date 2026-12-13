package taskextras

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// RevBroadcaster notifies live collab rooms when a mutation bumps a project's rev.
type RevBroadcaster interface {
	BroadcastExternalMutation(tenantID, projectID, kind string, newRev int64)
}

// Config wires dependencies into the taskextras Service.
type Config struct {
	DB          *db.DBBundle
	ProjectSvc  project.Service
	Events      *events.Bus
	Audit       ext.AuditLogger
	Broadcaster RevBroadcaster
	IDGen       *id.Generator
	NowFunc     func() int64
}

// Service implements checklists, recurring tasks, and workspace task templates (D09 §4.11).
type Service struct {
	db          *db.DBBundle
	prjSvc      project.Service
	events      *events.Bus
	audit       ext.AuditLogger
	broadcaster RevBroadcaster
	idGen       *id.Generator
	nowFunc     func() int64
}

// NewService constructs a taskextras Service with safe defaults for optional collaborators.
func NewService(cfg Config) *Service {
	al := cfg.Audit
	if al == nil {
		al = ext.NoopAuditLogger{}
	}
	idg := cfg.IDGen
	if idg == nil {
		idg = id.DefaultGenerator
	}
	nf := cfg.NowFunc
	if nf == nil {
		nf = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &Service{
		db:          cfg.DB,
		prjSvc:      cfg.ProjectSvc,
		events:      cfg.Events,
		audit:       al,
		broadcaster: cfg.Broadcaster,
		idGen:       idg,
		nowFunc:     nf,
	}
}

func (s *Service) nowMs() int64 {
	return s.nowFunc()
}

// currentEvalSlot mirrors project.DomainService.currentEvalSlot (Asia/Shanghai UTC+8).
func (s *Service) currentEvalSlot() int {
	cstSec := s.nowMs()/1000 + 8*3600
	daysSince1970 := int(cstSec / 86400)
	dayIdx := daysSince1970 - 18262
	if dayIdx < 0 {
		return 0
	}
	if dayIdx >= cpm.MaxDays {
		return cpm.MaxSlots - 1
	}
	secInDay := cstSec % 86400
	if secInDay >= 12*3600 {
		return dayIdx*2 + 1
	}
	return dayIdx * 2
}

func (s *Service) broadcastRev(tenantID, projectID, kind string, newRev int64) {
	if s.broadcaster != nil && newRev > 0 {
		s.broadcaster.BroadcastExternalMutation(tenantID, projectID, kind, newRev)
	}
}

// ============================================================================
// Authorization & Metadata Lookups
// ============================================================================

type projectMeta struct {
	ID              string
	WorkspaceID     string
	CalendarID      string
	Status          string
	AnchorStartSlot int
}

type taskMeta struct {
	ID               string
	ParentTaskID     *string
	MilestoneID      *string
	WBSDepth         int
	IsSummary        int
	Title            string
	Description      string
	Status           string
	Priority         string
	AssigneeID       *string
	AllocationPct    int
	DurationHalfDays int
	StartSlot        int
	EndSlot          int
	ProgressPct      int
	ItemType         string
}

func roleAllowsScope(role, scope string) bool {
	switch scope {
	case "workspace:read", "project:read", "task:read":
		return role == "viewer" || role == "commenter" || role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "task:write":
		return role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "project:write":
		return role == "manager" || role == "admin" || role == "owner"
	default:
		return false
	}
}

func rejectProjectScopedKeyForTemplateWrite(rc reqctx.RequestContext) error {
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "限定项目白名单的 API 密钥不允许修改工作空间级任务模板")
	}
	return nil
}

func (s *Service) requireWorkspaceAccess(ctx context.Context, rc reqctx.RequestContext, workspaceID, requiredScope string) (string, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_workspaces WHERE tenant_id = ? AND id = ? AND status = 'active'`,
			rc.TenantID, workspaceID).Scan(&exists); err != nil || exists == 0 {
			return "", errs.New(CodeNotFound, http.StatusNotFound, "WORKSPACE_NOT_FOUND", "工作空间不存在")
		}
		return "owner", nil
	}
	if rc.IsKeyOrAgent() {
		if rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
			return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许访问其他工作空间")
		}
		if requiredScope != "" && !rc.HasScope(requiredScope) {
			return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥未授予所需权限域")
		}
	}
	var role string
	err := s.db.QueryRowContext(ctx, `
		SELECT wm.role
		FROM phg_workspace_members wm
		JOIN phg_workspaces w ON w.id = wm.workspace_id AND w.tenant_id = wm.tenant_id AND w.status = 'active'
		WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND wm.user_id = ?`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&role)
	if err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "WORKSPACE_MEMBER_REQUIRED", "非当前工作空间成员或工作空间不存在")
		}
		return "", err
	}
	if requiredScope != "" && !roleAllowsScope(role, requiredScope) {
		return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前工作空间角色权限不足")
	}
	return role, nil
}

func (s *Service) requireProjectAccess(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (projectMeta, string, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return projectMeta{}, "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	var pm projectMeta
	var visibility string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, workspace_id, calendar_id, status, anchor_start_slot, visibility
		FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		rc.TenantID, projectID).Scan(&pm.ID, &pm.WorkspaceID, &pm.CalendarID, &pm.Status, &pm.AnchorStartSlot, &visibility)
	if err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return projectMeta{}, "", errs.New(project.CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
		}
		return projectMeta{}, "", err
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		return pm, "owner", nil
	}
	var wsRole string
	err = s.db.QueryRowContext(ctx, `
		SELECT role FROM phg_workspace_members
		WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		rc.TenantID, pm.WorkspaceID, rc.ActorID).Scan(&wsRole)
	if err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return projectMeta{}, "", errs.New(project.CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
		}
		return projectMeta{}, "", err
	}
	effectiveRole := wsRole
	if wsRole != "owner" && wsRole != "admin" {
		var prjRole string
		pErr := s.db.QueryRowContext(ctx, `
			SELECT role FROM phg_project_members
			WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
			rc.TenantID, pm.ID, rc.ActorID).Scan(&prjRole)
		if pErr == nil && prjRole != "" {
			effectiveRole = prjRole
		} else if errors.Is(pErr, db.ErrNoRows) {
			if visibility == "private" {
				return projectMeta{}, "", errs.New(project.CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
			}
		} else if pErr != nil {
			return projectMeta{}, "", pErr
		}
	}
	if requiredScope != "" && !roleAllowsScope(effectiveRole, requiredScope) {
		return projectMeta{}, "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前角色权限不足")
	}
	if rc.IsKeyOrAgent() {
		if rc.BoundWorkspace != "" && rc.BoundWorkspace != pm.WorkspaceID {
			return projectMeta{}, "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥工作空间不匹配")
		}
		if requiredScope != "" && !rc.HasScope(requiredScope) {
			return projectMeta{}, "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥未授予所需权限域")
		}
		if !rc.IsProjectAllowed(projectID) {
			return projectMeta{}, "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_API_KEY_WHITELIST", "目标项目不在 API 密钥白名单内")
		}
	}
	return pm, effectiveRole, nil
}

func requireProjectWritable(pm projectMeta, verb string) error {
	if pm.Status == project.ProjectArchived {
		return errs.New(project.CodeArchivedReadonly, http.StatusConflict, "PROJECT_IS_ARCHIVED", "归档项目不可"+verb)
	}
	if pm.Status == project.ProjectCompleted {
		return errs.New(project.CodeCompletedReadonly, http.StatusConflict, "PROJECT_IS_COMPLETED", "已结项项目请先恢复为推进中后再"+verb)
	}
	return nil
}

func (s *Service) loadTaskMeta(ctx context.Context, tenantID, projectID, taskID string) (taskMeta, error) {
	var tm taskMeta
	var parentID, mlsID, assigneeID *string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, parent_task_id, milestone_id, wbs_depth, is_summary, title, description,
		       status, priority, assignee_id, allocation_pct, duration_half_days,
		       start_slot, end_slot, progress_pct, item_type
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, taskID).Scan(
		&tm.ID, &parentID, &mlsID, &tm.WBSDepth, &tm.IsSummary, &tm.Title, &tm.Description,
		&tm.Status, &tm.Priority, &assigneeID, &tm.AllocationPct, &tm.DurationHalfDays,
		&tm.StartSlot, &tm.EndSlot, &tm.ProgressPct, &tm.ItemType,
	)
	if err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return taskMeta{}, errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
		}
		return taskMeta{}, err
	}
	tm.ParentTaskID = parentID
	tm.MilestoneID = mlsID
	tm.AssigneeID = assigneeID
	return tm, nil
}

func (s *Service) isActiveWorkspaceMember(ctx context.Context, tenantID, workspaceID, userID string) (bool, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return false, nil
	}
	var cnt int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND wm.user_id = ? AND u.status = 'active'`,
		tenantID, workspaceID, uid).Scan(&cnt)
	return cnt > 0, err
}

func (s *Service) loadCompiledCalendar(ctx context.Context, tenantID, calendarID string) (*cpm.BitsetCalendar, error) {
	var cfg cpm.CalendarConfig
	var mask, isBuiltin, isDef int
	var ovJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, code, name, timezone_iana, workweek_mask, overrides_json, is_builtin, is_default, version
		FROM phg_calendars
		WHERE tenant_id = ? AND id = ?`, tenantID, calendarID).
		Scan(&cfg.ID, &cfg.Code, &cfg.Name, &cfg.TimezoneIANA, &mask, &ovJSON, &isBuiltin, &isDef, &cfg.Version)
	if err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return cpm.MustCompileDefaultChinaCalendar(), nil
		}
		return nil, err
	}
	cfg.WorkweekMask = uint8(mask)
	cfg.IsBuiltin = isBuiltin == 1
	cfg.IsDefault = isDef == 1
	_ = json.Unmarshal([]byte(ovJSON), &cfg.Overrides)
	compiled, cErr := cpm.CompileCalendar(cfg)
	if cErr != nil {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "CALENDAR_COMPILE_FAILED", cErr.Error())
	}
	return compiled, nil
}

func (s *Service) publishEvent(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectID string, ev events.Event) {
	if s.events == nil {
		return
	}
	ev.TenantID = rc.TenantID
	ev.WorkspaceID = workspaceID
	ev.ProjectID = projectID
	ev.ActorID = rc.ActorID
	ev.PrincipalType = rc.PrincipalType
	if ev.AtMs == 0 {
		ev.AtMs = s.nowMs()
	}
	s.events.Publish(ctx, ev)
}
