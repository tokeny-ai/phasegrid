package timesheet

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Config wires dependencies into the Timesheet service.
type Config struct {
	DB      *db.DBBundle
	Events  *events.Bus
	Audit   ext.AuditLogger
	NowFunc func() int64
	// ApprovalGate holds submissions back for an enabled timesheet.submit policy; nil leaves them direct.
	ApprovalGate ext.ApprovalGate
}

// Service implements all timesheet business rules, RBAC, tenant isolation, and analytics.
type Service struct {
	db      *db.DBBundle
	events  *events.Bus
	audit   ext.AuditLogger
	nowFunc func() int64
	gate    ext.ApprovalGate
}

// NewService constructs a Timesheet Service with safe defaults for optional seams.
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
		db:      cfg.DB,
		events:  cfg.Events,
		audit:   al,
		nowFunc: nf,
		gate:    cfg.ApprovalGate,
	}
}

func (s *Service) nowMs() int64 {
	return s.nowFunc()
}

func roleAllowsTimesheetScope(role, scope string) bool {
	switch scope {
	case "project:read", "task:read", "export:read":
		return role == "viewer" || role == "commenter" || role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "timesheet:write":
		return role == "commenter" || role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "task:write":
		return role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "workspace:admin":
		return role == "admin" || role == "owner"
	default:
		return false
	}
}

// visibleProjectPredicate limits p (phg_projects) to the projects a non-admin caller, bound to its one ?, may see.
const visibleProjectPredicate = `(
		      COALESCE(p.visibility, 'workspace') <> 'private'
		      OR EXISTS (
		          SELECT 1 FROM phg_project_members pm
		          WHERE pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		      )
		  )`

func (s *Service) loadVisibleProjectIDs(ctx context.Context, rc reqctx.RequestContext, workspaceID, wsRole string) (visible map[string]struct{}, restricted bool, err error) {
	if rc.PrincipalType == reqctx.PrincipalSystem || wsRole == "owner" || wsRole == "admin" {
		return nil, false, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id
		FROM phg_projects p
		WHERE p.tenant_id = ? AND p.workspace_id = ?
		  AND `+visibleProjectPredicate,
		rc.TenantID, workspaceID, rc.ActorID)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	visible = make(map[string]struct{})
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, false, err
		}
		visible[pid] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return visible, true, nil
}

// authorizeTimesheetWrite checks workspace membership plus D09 §4.14 project-level commenter/editor/manager elevation.
func (s *Service) authorizeTimesheetWrite(ctx context.Context, rc reqctx.RequestContext, workspaceID string) (string, error) {
	role, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read")
	if err != nil {
		return "", err
	}
	if rc.IsKeyOrAgent() && !rc.HasScope("timesheet:write") && !rc.HasScope("task:write") {
		return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少工时填报权限")
	}
	if roleAllowsTimesheetScope(role, "timesheet:write") {
		return role, nil
	}
	// Workspace viewer may still log timesheets on projects where they hold commenter/editor/manager override.
	var elevated int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM phg_project_members pm
		JOIN phg_projects p ON p.id = pm.project_id AND p.tenant_id = pm.tenant_id
		WHERE pm.tenant_id = ? AND p.workspace_id = ? AND pm.user_id = ?
		  AND pm.role IN ('manager', 'editor', 'commenter')`,
		rc.TenantID, workspaceID, rc.ActorID).Scan(&elevated); err == nil && elevated > 0 {
		return "commenter", nil
	}
	return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前角色权限不足")
}

// authorizeWorkspace verifies tenant-scoped workspace membership, API key bounds, and role permissions.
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
	if requiredScope != "" && !roleAllowsTimesheetScope(role, requiredScope) {
		return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前角色权限不足")
	}
	return role, nil
}

func (s *Service) isWorkspaceProjectOwner(ctx context.Context, tenantID, workspaceID, userID, wsRole string) (bool, error) {
	var cnt int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM phg_projects p
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.workspace_id = ?
		  AND (
		      pm.role = 'manager'
		      OR (p.owner_id = ? AND ? = 'member' AND COALESCE(pm.role, '') = '')
		  )`,
		userID, tenantID, workspaceID, userID, wsRole).Scan(&cnt); err != nil {
		return false, err
	}
	return cnt > 0, nil
}

// loadManagedProjectIDs returns the workspace projects the actor effectively manages
// (phg_project_members.role='manager', or a non-demoted project owner), the same predicate as canReviewPeriodInTx.
func (s *Service) loadManagedProjectIDs(ctx context.Context, tenantID, workspaceID, actorID, wsRole string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id
		FROM phg_projects p
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.workspace_id = ?
		  AND (
		      pm.role = 'manager'
		      OR (p.owner_id = ? AND ? = 'member' AND COALESCE(pm.role, '') = '')
		  )`,
		actorID, tenantID, workspaceID, actorID, wsRole)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	managed := make(map[string]bool)
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		managed[pid] = true
	}
	return managed, rows.Err()
}

// canReviewPeriodInTx checks whether caller is workspace admin/owner, or is an effective project manager
// (phg_project_members.role='manager' or non-demoted project owner) for all involved projects of the period.
func (s *Service) canReviewPeriodInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, actorID, wsRole, periodUserID, weekStart, weekEnd string) (bool, error) {
	if wsRole == "owner" || wsRole == "admin" {
		return true, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT e.project_id, COALESCE(p.owner_id, ''), COALESCE(pm.role, '')
		FROM phg_timesheet_entries e
		LEFT JOIN phg_projects p ON p.id = e.project_id AND p.tenant_id = e.tenant_id
		LEFT JOIN phg_project_members pm ON pm.tenant_id = e.tenant_id AND pm.project_id = e.project_id AND pm.user_id = ?
		WHERE e.tenant_id = ? AND e.workspace_id = ? AND e.user_id = ?
		  AND e.work_date >= ? AND e.work_date <= ?
		  AND e.project_id IS NOT NULL`,
		actorID, tenantID, workspaceID, periodUserID, weekStart, weekEnd)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	projectCount := 0
	for rows.Next() {
		var pid, ownerID, prjRole string
		if err := rows.Scan(&pid, &ownerID, &prjRole); err != nil {
			return false, err
		}
		projectCount++
		isMgr := prjRole == "manager" || (ownerID == actorID && wsRole == "member" && prjRole == "")
		if !isMgr {
			return false, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return projectCount > 0, nil
}

func (s *Service) checkPeriodEditableInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, userID, weekStart string) error {
	var status string
	err := tx.QueryRowContext(ctx, `
		SELECT status FROM phg_timesheet_periods
		WHERE tenant_id = ? AND workspace_id = ? AND user_id = ? AND week_start = ?`,
		tenantID, workspaceID, userID, weekStart).Scan(&status)
	if errors.Is(err, db.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status == StatusSubmitted || status == StatusApproved {
		return errs.New(CodePeriodLocked, http.StatusConflict, "TIMESHEET_PERIOD_LOCKED", "本周工时已提交审核或已通过，无法修改")
	}
	return nil
}

func (s *Service) refreshPeriodTotalInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, userID, workDate string, now int64, isDelete bool) error {
	weekStart, weekEnd, _, err := WeekRangeForDate(workDate)
	if err != nil {
		return err
	}
	var total, count int
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(minutes), 0), COUNT(1) FROM phg_timesheet_entries
		WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?
		  AND work_date >= ? AND work_date <= ?`,
		tenantID, workspaceID, userID, weekStart, weekEnd).Scan(&total, &count); err != nil {
		return err
	}
	var periodStatus string
	pErr := tx.QueryRowContext(ctx, `
		SELECT status FROM phg_timesheet_periods
		WHERE tenant_id = ? AND workspace_id = ? AND user_id = ? AND week_start = ?`,
		tenantID, workspaceID, userID, weekStart).Scan(&periodStatus)
	if errors.Is(pErr, db.ErrNoRows) {
		return nil
	}
	if pErr != nil {
		return pErr
	}
	if periodStatus != StatusDraft && periodStatus != StatusRejected {
		return nil
	}
	nextStatus := periodStatus
	// Adding/updating an entry in a rejected period, or deleting its last entry, resets the period
	// (preserving review_comment) and all remaining rejected entries cleanly back to draft.
	if periodStatus == StatusRejected && (!isDelete || count == 0) {
		nextStatus = StatusDraft
		if count > 0 {
			if _, err := tx.ExecContext(ctx, `
				UPDATE phg_timesheet_entries
				SET status = 'draft', updated_at_ms = ?
				WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?
				  AND work_date >= ? AND work_date <= ? AND status = 'rejected'`,
				now, tenantID, workspaceID, userID, weekStart, weekEnd); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE phg_timesheet_periods
		SET total_minutes = ?, status = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND workspace_id = ? AND user_id = ? AND week_start = ?
		  AND status IN ('draft', 'rejected')`,
		total, nextStatus, now, tenantID, workspaceID, userID, weekStart)
	return err
}

// lockUserTimesheetInTx serializes one user's timesheet writes on MySQL. Under REPEATABLE READ the period
// status check, the 24 h daily-cap SUM and the week submit each read a snapshot, so concurrent requests could
// all pass: an entry created while its week is being submitted stays draft inside a submitted week, and two
// cells saved together can exceed 24 h in a day. The cap spans every workspace of the tenant, so the lock is
// the user row, not a workspace row. It must run before any plain read in the transaction, so the snapshot
// is taken after the lock is held. SQLite needs nothing: its write transactions lock the database up front.
func (s *Service) lockUserTimesheetInTx(ctx context.Context, tx db.Tx, tenantID, userID string) error {
	if s.db.Driver() != "mysql" {
		return nil
	}
	var locked string
	err := tx.QueryRowContext(ctx, `SELECT id FROM phg_users WHERE tenant_id = ? AND id = ? FOR UPDATE`, tenantID, userID).Scan(&locked)
	if err != nil && !errors.Is(err, db.ErrNoRows) {
		return err
	}
	return nil
}

func (s *Service) checkDailyCapInTx(ctx context.Context, tx db.Tx, tenantID, userID, workDate string, excludeIDs []string, addMinutes int) error {
	var existing int
	if len(excludeIDs) == 0 {
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(minutes), 0) FROM phg_timesheet_entries
			WHERE tenant_id = ? AND user_id = ? AND work_date = ?`,
			tenantID, userID, workDate).Scan(&existing); err != nil {
			return err
		}
	} else {
		placeholders := make([]string, len(excludeIDs))
		args := make([]any, 0, 3+len(excludeIDs))
		args = append(args, tenantID, userID, workDate)
		for i, eid := range excludeIDs {
			placeholders[i] = "?"
			args = append(args, eid)
		}
		q := `SELECT COALESCE(SUM(minutes), 0) FROM phg_timesheet_entries
			WHERE tenant_id = ? AND user_id = ? AND work_date = ? AND id NOT IN (` + strings.Join(placeholders, ",") + `)`
		if err := tx.QueryRowContext(ctx, q, args...).Scan(&existing); err != nil {
			return err
		}
	}
	if existing+addMinutes > MaxDailyMinutes {
		return errs.New(CodeDailyLimitExceeded, http.StatusUnprocessableEntity, "DAILY_HOURS_LIMIT_EXCEEDED", "单日填报工时总计不能超过 24 小时（1440 分钟）").
			WithDetail("existingMinutes", existing).
			WithDetail("requestedMinutes", addMinutes).
			WithDetail("maxDailyMinutes", MaxDailyMinutes)
	}
	return nil
}

func (s *Service) resolveProjectAndTaskInTx(ctx context.Context, tx db.Tx, rc reqctx.RequestContext, workspaceID, category, projectID, taskID string) (resolvedCat string, resolvedPrj *string, resolvedTask *string, err error) {
	cat := strings.TrimSpace(category)
	pid := strings.TrimSpace(projectID)
	tid := strings.TrimSpace(taskID)

	if cat == "" {
		if pid != "" || tid != "" {
			cat = CategoryProject
		} else {
			cat = CategoryOther
		}
	}
	if !IsValidCategory(cat) {
		return "", nil, nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_CATEGORY", "工时分类须为 project、meeting、support 或 other")
	}

	if tid != "" {
		var taskPrjID, prjWSID string
		qErr := tx.QueryRowContext(ctx, `
			SELECT t.project_id, p.workspace_id
			FROM phg_tasks t
			JOIN phg_projects p ON p.id = t.project_id AND p.tenant_id = t.tenant_id
			WHERE t.tenant_id = ? AND t.id = ?`,
			rc.TenantID, tid).Scan(&taskPrjID, &prjWSID)
		if errors.Is(qErr, db.ErrNoRows) || prjWSID != workspaceID {
			return "", nil, nil, errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "关联任务不存在或不属于当前工作空间")
		}
		if qErr != nil {
			return "", nil, nil, qErr
		}
		if pid != "" && pid != taskPrjID {
			return "", nil, nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TASK_PROJECT_MISMATCH", "所选任务与所属项目不匹配")
		}
		pid = taskPrjID
	}

	if pid != "" {
		if !rc.IsProjectAllowed(pid) {
			return "", nil, nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "目标项目不在 API 密钥允许范围内")
		}
		var visibility string
		if qErr := tx.QueryRowContext(ctx, `
			SELECT COALESCE(visibility, 'workspace') FROM phg_projects
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, pid).Scan(&visibility); qErr != nil {
			if errors.Is(qErr, db.ErrNoRows) {
				return "", nil, nil, errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "关联项目不存在或不属于当前工作空间")
			}
			return "", nil, nil, qErr
		}
		if rc.PrincipalType != reqctx.PrincipalSystem {
			var wsRole, prjRole string
			_ = tx.QueryRowContext(ctx, `SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				rc.TenantID, workspaceID, rc.ActorID).Scan(&wsRole)
			if wsRole != "owner" && wsRole != "admin" {
				_ = tx.QueryRowContext(ctx, `SELECT role FROM phg_project_members WHERE tenant_id = ? AND project_id = ? AND user_id = ?`,
					rc.TenantID, pid, rc.ActorID).Scan(&prjRole)
				if visibility == "private" && prjRole == "" {
					return "", nil, nil, errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "关联项目不存在或不属于当前工作空间")
				}
				effective := wsRole
				if prjRole != "" {
					effective = prjRole
				}
				if !roleAllowsTimesheetScope(effective, "timesheet:write") {
					return "", nil, nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前项目角色不允许填报工时")
				}
			}
		}
	}

	if cat == CategoryProject && pid == "" {
		return "", nil, nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "PROJECT_REQUIRED", "项目工时必须关联项目或任务")
	}

	if pid != "" {
		p := pid
		resolvedPrj = &p
	}
	if tid != "" {
		t := tid
		resolvedTask = &t
	}
	return cat, resolvedPrj, resolvedTask, nil
}

func validateNote(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if utf8.RuneCountInString(clean) > MaxNoteRunes {
		return "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "NOTE_TOO_LONG", "工时备注不能超过 1000 个字符")
	}
	return clean, nil
}

func (s *Service) loadEntryByIDInTx(ctx context.Context, tx db.Tx, tenantID, entryID string) (*EntryDTO, error) {
	var e EntryDTO
	var prjID, prjCode, prjName, taskID, taskTitle, userName, userAvatar sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT e.id, e.workspace_id, e.project_id, p.code, p.name, e.task_id, t.title,
		       e.user_id, u.display_name, u.avatar_color, e.category, e.work_date,
		       e.minutes, e.note, e.status, e.created_at_ms, e.updated_at_ms
		FROM phg_timesheet_entries e
		LEFT JOIN phg_projects p ON p.id = e.project_id AND p.tenant_id = e.tenant_id
		LEFT JOIN phg_tasks t ON t.id = e.task_id AND t.tenant_id = e.tenant_id
		LEFT JOIN phg_users u ON u.id = e.user_id AND u.tenant_id = e.tenant_id
		WHERE e.tenant_id = ? AND e.id = ?`,
		tenantID, entryID).Scan(
		&e.ID, &e.WorkspaceID, &prjID, &prjCode, &prjName, &taskID, &taskTitle,
		&e.UserID, &userName, &userAvatar, &e.Category, &e.WorkDate,
		&e.Minutes, &e.Note, &e.Status, &e.CreatedAtMs, &e.UpdatedAtMs,
	)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "ENTRY_NOT_FOUND", "工时记录不存在")
	}
	if err != nil {
		return nil, err
	}
	e.ProjectID = prjID.String
	e.ProjectCode = prjCode.String
	e.ProjectName = prjName.String
	e.TaskID = taskID.String
	e.TaskTitle = taskTitle.String
	e.UserName = userName.String
	e.UserAvatar = userAvatar.String
	e.Hours = minutesToHours(e.Minutes)
	return &e, nil
}

// CreateOrUpsertEntry creates a new daily entry or upserts a weekly grid cell when cmd.Upsert is true.
func (s *Service) CreateOrUpsertEntry(ctx context.Context, rc reqctx.RequestContext, cmd CreateEntryCmd) (*CreateEntryResult, error) {
	if _, err := s.authorizeTimesheetWrite(ctx, rc, cmd.WorkspaceID); err != nil {
		return nil, err
	}
	_, workDate, err := ParseWorkDate(cmd.WorkDate)
	if err != nil {
		return nil, err
	}
	weekStart, _, _, err := WeekRangeForDate(workDate)
	if err != nil {
		return nil, err
	}
	cleanNote, err := validateNote(cmd.Note)
	if err != nil {
		return nil, err
	}
	if cmd.Upsert {
		if cmd.Minutes < 0 || cmd.Minutes > MaxDailyMinutes {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MINUTES", "单条工时须在 0 到 1440 分钟之间")
		}
	} else {
		if cmd.Minutes < 1 || cmd.Minutes > MaxDailyMinutes {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MINUTES", "单条工时须在 1 到 1440 分钟（24 小时）之间")
		}
	}

	now := s.nowMs()
	var res CreateEntryResult
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.lockUserTimesheetInTx(txCtx, tx, rc.TenantID, rc.ActorID); err != nil {
			return err
		}
		if err := s.checkPeriodEditableInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, weekStart); err != nil {
			return err
		}
		cat, prjPtr, taskPtr, err := s.resolveProjectAndTaskInTx(txCtx, tx, rc, cmd.WorkspaceID, cmd.Category, cmd.ProjectID, cmd.TaskID)
		if err != nil {
			return err
		}

		if cmd.Upsert {
			existingIDs, err := findCellEntryIDsInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, workDate, cat, prjPtr, taskPtr)
			if err != nil {
				return err
			}
			// Guard against locked entries even if period row is absent.
			if len(existingIDs) > 0 {
				if err := ensureEntriesEditableInTx(txCtx, tx, rc.TenantID, existingIDs); err != nil {
					return err
				}
			}
			if cmd.Minutes == 0 {
				for _, eid := range existingIDs {
					if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_timesheet_entries WHERE tenant_id = ? AND id = ?`, rc.TenantID, eid); err != nil {
						return err
					}
				}
				if err := s.refreshPeriodTotalInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, workDate, now, true); err != nil {
					return err
				}
				res.Deleted = len(existingIDs) > 0
				return nil
			}
			if err := s.checkDailyCapInTx(txCtx, tx, rc.TenantID, rc.ActorID, workDate, existingIDs, cmd.Minutes); err != nil {
				return err
			}
			if len(existingIDs) > 0 {
				keepID := existingIDs[0]
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_timesheet_entries
					SET minutes = ?, note = CASE WHEN ? <> '' THEN ? ELSE note END, status = 'draft', updated_at_ms = ?
					WHERE tenant_id = ? AND id = ?`,
					cmd.Minutes, cleanNote, cleanNote, now, rc.TenantID, keepID); err != nil {
					return err
				}
				for _, extraID := range existingIDs[1:] {
					if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_timesheet_entries WHERE tenant_id = ? AND id = ?`, rc.TenantID, extraID); err != nil {
						return err
					}
				}
				if err := s.refreshPeriodTotalInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, workDate, now, false); err != nil {
					return err
				}
				loaded, err := s.loadEntryByIDInTx(txCtx, tx, rc.TenantID, keepID)
				if err != nil {
					return err
				}
				res.Entry = loaded
				res.Created = false
				return nil
			}
		} else {
			if err := s.checkDailyCapInTx(txCtx, tx, rc.TenantID, rc.ActorID, workDate, nil, cmd.Minutes); err != nil {
				return err
			}
		}

		entryID := newID(prefixEntry)
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_timesheet_entries
				(id, tenant_id, workspace_id, project_id, task_id, user_id, category, work_date, minutes, note, status, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'draft', ?, ?)`,
			entryID, rc.TenantID, cmd.WorkspaceID, nullableStr(prjPtr), nullableStr(taskPtr),
			rc.ActorID, cat, workDate, cmd.Minutes, cleanNote, now, now); err != nil {
			return err
		}
		if err := s.refreshPeriodTotalInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, workDate, now, false); err != nil {
			return err
		}
		loaded, err := s.loadEntryByIDInTx(txCtx, tx, rc.TenantID, entryID)
		if err != nil {
			return err
		}
		res.Entry = loaded
		res.Created = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func findCellEntryIDsInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, userID, workDate, category string, prjID, taskID *string) ([]string, error) {
	var q strings.Builder
	args := []any{tenantID, workspaceID, userID, workDate, category}
	q.WriteString(`SELECT id FROM phg_timesheet_entries WHERE tenant_id = ? AND workspace_id = ? AND user_id = ? AND work_date = ? AND category = ?`)
	if prjID == nil {
		q.WriteString(` AND project_id IS NULL`)
	} else {
		q.WriteString(` AND project_id = ?`)
		args = append(args, *prjID)
	}
	if taskID == nil {
		q.WriteString(` AND task_id IS NULL`)
	} else {
		q.WriteString(` AND task_id = ?`)
		args = append(args, *taskID)
	}
	q.WriteString(` ORDER BY created_at_ms ASC`)
	rows, err := tx.QueryContext(ctx, q.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var eid string
		if err := rows.Scan(&eid); err != nil {
			return nil, err
		}
		ids = append(ids, eid)
	}
	return ids, rows.Err()
}

func ensureEntriesEditableInTx(ctx context.Context, tx db.Tx, tenantID string, entryIDs []string) error {
	for _, eid := range entryIDs {
		var st string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM phg_timesheet_entries WHERE tenant_id = ? AND id = ?`, tenantID, eid).Scan(&st); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				continue
			}
			return err
		}
		if st == StatusSubmitted || st == StatusApproved {
			return errs.New(CodePeriodLocked, http.StatusConflict, "TIMESHEET_ENTRY_LOCKED", "工时记录已提交审核或已通过，无法修改")
		}
	}
	return nil
}

// UpdateEntry edits an existing draft or rejected entry owned by the caller.
func (s *Service) UpdateEntry(ctx context.Context, rc reqctx.RequestContext, cmd UpdateEntryCmd) (*EntryDTO, error) {
	if _, err := s.authorizeTimesheetWrite(ctx, rc, cmd.WorkspaceID); err != nil {
		return nil, err
	}
	entryID := strings.TrimSpace(cmd.EntryID)
	if entryID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_ENTRY_ID", "缺少工时记录标识")
	}

	now := s.nowMs()
	var updated *EntryDTO
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.lockUserTimesheetInTx(txCtx, tx, rc.TenantID, rc.ActorID); err != nil {
			return err
		}
		cur, err := s.loadEntryByIDInTx(txCtx, tx, rc.TenantID, entryID)
		if err != nil {
			return err
		}
		if cur.WorkspaceID != cmd.WorkspaceID {
			return errs.New(CodeNotFound, http.StatusNotFound, "ENTRY_NOT_FOUND", "工时记录不存在")
		}
		if cur.UserID != rc.ActorID {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "NOT_ENTRY_OWNER", "只能修改本人填报的工时记录")
		}
		if !rc.IsProjectAllowed(cur.ProjectID) {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "该工时记录关联的项目不在 API 密钥允许范围内")
		}
		if cur.Status == StatusSubmitted || cur.Status == StatusApproved {
			return errs.New(CodePeriodLocked, http.StatusConflict, "TIMESHEET_ENTRY_LOCKED", "工时记录已提交审核或已通过，无法修改")
		}

		oldWeekStart, _, _, err := WeekRangeForDate(cur.WorkDate)
		if err != nil {
			return err
		}
		if err := s.checkPeriodEditableInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, oldWeekStart); err != nil {
			return err
		}

		nextWorkDate := cur.WorkDate
		if cmd.WorkDate != nil {
			_, wd, err := ParseWorkDate(*cmd.WorkDate)
			if err != nil {
				return err
			}
			nextWorkDate = wd
		}
		newWeekStart, _, _, err := WeekRangeForDate(nextWorkDate)
		if err != nil {
			return err
		}
		if newWeekStart != oldWeekStart {
			if err := s.checkPeriodEditableInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, newWeekStart); err != nil {
				return err
			}
		}

		nextMinutes := cur.Minutes
		if cmd.Minutes != nil {
			nextMinutes = *cmd.Minutes
		}
		if nextMinutes < 1 || nextMinutes > MaxDailyMinutes {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MINUTES", "单条工时须在 1 到 1440 分钟（24 小时）之间")
		}
		if err := s.checkDailyCapInTx(txCtx, tx, rc.TenantID, rc.ActorID, nextWorkDate, []string{entryID}, nextMinutes); err != nil {
			return err
		}

		nextNote := cur.Note
		if cmd.Note != nil {
			n, err := validateNote(*cmd.Note)
			if err != nil {
				return err
			}
			nextNote = n
		}

		nextCat := cur.Category
		if cmd.Category != nil {
			nextCat = *cmd.Category
		}
		nextPrj := cur.ProjectID
		if cmd.ProjectID != nil {
			nextPrj = *cmd.ProjectID
		}
		nextTask := cur.TaskID
		if cmd.TaskID != nil {
			nextTask = *cmd.TaskID
		}

		resolvedCat, prjPtr, taskPtr, err := s.resolveProjectAndTaskInTx(txCtx, tx, rc, cmd.WorkspaceID, nextCat, nextPrj, nextTask)
		if err != nil {
			return err
		}

		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_timesheet_entries
			SET project_id = ?, task_id = ?, category = ?, work_date = ?, minutes = ?, note = ?, status = 'draft', updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			nullableStr(prjPtr), nullableStr(taskPtr), resolvedCat, nextWorkDate, nextMinutes, nextNote, now, rc.TenantID, entryID); err != nil {
			return err
		}
		if err := s.refreshPeriodTotalInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, cur.WorkDate, now, newWeekStart != oldWeekStart); err != nil {
			return err
		}
		if newWeekStart != oldWeekStart {
			if err := s.refreshPeriodTotalInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, nextWorkDate, now, false); err != nil {
				return err
			}
		}
		updated, err = s.loadEntryByIDInTx(txCtx, tx, rc.TenantID, entryID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// DeleteEntry deletes a draft or rejected entry owned by the caller.
func (s *Service) DeleteEntry(ctx context.Context, rc reqctx.RequestContext, workspaceID, entryID string) error {
	if _, err := s.authorizeTimesheetWrite(ctx, rc, workspaceID); err != nil {
		return err
	}
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_ENTRY_ID", "缺少工时记录标识")
	}

	now := s.nowMs()
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.lockUserTimesheetInTx(txCtx, tx, rc.TenantID, rc.ActorID); err != nil {
			return err
		}
		cur, err := s.loadEntryByIDInTx(txCtx, tx, rc.TenantID, entryID)
		if err != nil {
			return err
		}
		if cur.WorkspaceID != workspaceID {
			return errs.New(CodeNotFound, http.StatusNotFound, "ENTRY_NOT_FOUND", "工时记录不存在")
		}
		if cur.UserID != rc.ActorID {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "NOT_ENTRY_OWNER", "只能删除本人填报的工时记录")
		}
		if !rc.IsProjectAllowed(cur.ProjectID) {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "该工时记录关联的项目不在 API 密钥允许范围内")
		}
		if cur.Status == StatusSubmitted || cur.Status == StatusApproved {
			return errs.New(CodePeriodLocked, http.StatusConflict, "TIMESHEET_ENTRY_LOCKED", "工时记录已提交审核或已通过，无法删除")
		}
		weekStart, _, _, err := WeekRangeForDate(cur.WorkDate)
		if err != nil {
			return err
		}
		if err := s.checkPeriodEditableInTx(txCtx, tx, rc.TenantID, workspaceID, rc.ActorID, weekStart); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_timesheet_entries WHERE tenant_id = ? AND id = ?`, rc.TenantID, entryID); err != nil {
			return err
		}
		return s.refreshPeriodTotalInTx(txCtx, tx, rc.TenantID, workspaceID, rc.ActorID, cur.WorkDate, now, true)
	})
}

// GetWeek returns entries, period status, daily totals, and assignable workspace tasks for a Mon..Sun week.
func (s *Service) GetWeek(ctx context.Context, rc reqctx.RequestContext, workspaceID, rawWeekStart, targetUserID string) (*WeekTimesheetDTO, error) {
	role, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rawWeekStart) == "" {
		rawWeekStart = CurrentDateCST(s.nowMs())
	}
	weekStart, weekEnd, days, err := WeekRangeForDate(rawWeekStart)
	if err != nil {
		return nil, err
	}

	userID := strings.TrimSpace(targetUserID)
	if userID == "" {
		userID = rc.ActorID
	}
	isAdmin := role == "owner" || role == "admin"
	isPrjOwner := false
	if !isAdmin {
		isPrjOwner, err = s.isWorkspaceProjectOwner(ctx, rc.TenantID, workspaceID, rc.ActorID, role)
		if err != nil {
			return nil, err
		}
	}
	// Viewing a colleague's week requires being able to review it: workspace admin, or manager of every
	// project in that week. Managing some unrelated project must not expose the whole week.
	if userID != rc.ActorID && !isAdmin {
		allowed, err := s.canReviewPeriodInTx(ctx, s.db, rc.TenantID, workspaceID, rc.ActorID, role, userID, weekStart, weekEnd)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "CANNOT_VIEW_OTHER_USER_TIMESHEET", "无权查看其他成员的工时明细")
		}
	}

	var userName string
	if err := s.db.QueryRowContext(ctx, `
		SELECT u.display_name
		FROM phg_users u
		JOIN phg_workspace_members wm ON wm.user_id = u.id AND wm.tenant_id = u.tenant_id
		WHERE u.tenant_id = ? AND wm.workspace_id = ? AND u.id = ?`,
		rc.TenantID, workspaceID, userID).Scan(&userName); err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "USER_NOT_IN_WORKSPACE", "目标成员不在该工作空间内")
		}
		return nil, err
	}

	entries, err := s.queryEntriesForUserRange(ctx, rc, workspaceID, role, userID, weekStart, weekEnd)
	if err != nil {
		return nil, err
	}

	dailyTotals := make(map[string]int, 7)
	for _, d := range days {
		dailyTotals[d] = 0
	}
	totalMinutes := 0
	entryTaskIDs := make(map[string]bool)
	for _, e := range entries {
		totalMinutes += e.Minutes
		dailyTotals[e.WorkDate] += e.Minutes
		if e.TaskID != "" {
			entryTaskIDs[e.TaskID] = true
		}
	}

	period, err := s.loadPeriodByUserWeek(ctx, rc.TenantID, workspaceID, userID, weekStart)
	if err != nil {
		return nil, err
	}
	status := StatusDraft
	reviewComment := ""
	reviewerName := ""
	if period != nil {
		status = period.Status
		reviewComment = period.ReviewComment
		reviewerName = period.ReviewerName
	}

	editable := userID == rc.ActorID && (roleAllowsTimesheetScope(role, "timesheet:write") || func() bool {
		_, aErr := s.authorizeTimesheetWrite(ctx, rc, workspaceID)
		return aErr == nil
	}()) && (status == StatusDraft || status == StatusRejected)
	tasks, err := s.loadAssignableTasks(ctx, rc, workspaceID, role, userID, entryTaskIDs)
	if err != nil {
		return nil, err
	}

	return &WeekTimesheetDTO{
		WorkspaceID:   workspaceID,
		UserID:        userID,
		UserName:      userName,
		WeekStart:     weekStart,
		WeekEnd:       weekEnd,
		Days:          days,
		Period:        period,
		Status:        status,
		ReviewComment: reviewComment,
		ReviewerName:  reviewerName,
		TotalMinutes:  totalMinutes,
		TotalHours:    minutesToHours(totalMinutes),
		DailyTotals:   dailyTotals,
		Editable:      editable,
		CanReview:     isAdmin || isPrjOwner,
		Entries:       entries,
		Tasks:         tasks,
	}, nil
}

func (s *Service) queryEntriesForUserRange(ctx context.Context, rc reqctx.RequestContext, workspaceID, wsRole, userID, fromDate, toDate string) ([]EntryDTO, error) {
	visiblePrjs, restricted, err := s.loadVisibleProjectIDs(ctx, rc, workspaceID, wsRole)
	if err != nil {
		return nil, err
	}
	entries, err := s.queryRawEntries(ctx, rc.TenantID, workspaceID, []string{userID}, fromDate, toDate)
	if err != nil {
		return nil, err
	}
	return filterViewableEntries(rc, entries, visiblePrjs, restricted), nil
}

// queryRawEntries loads every entry of userIDs dated within [fromDate, toDate], before visibility filtering.
func (s *Service) queryRawEntries(ctx context.Context, tenantID, workspaceID string, userIDs []string, fromDate, toDate string) ([]EntryDTO, error) {
	args := make([]any, 0, 4+len(userIDs))
	args = append(args, tenantID, workspaceID)
	for _, uid := range userIDs {
		args = append(args, uid)
	}
	args = append(args, fromDate, toDate)
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, e.workspace_id, e.project_id, p.code, p.name, e.task_id, t.title,
		       e.user_id, u.display_name, u.avatar_color, e.category, e.work_date,
		       e.minutes, e.note, e.status, e.created_at_ms, e.updated_at_ms
		FROM phg_timesheet_entries e
		LEFT JOIN phg_projects p ON p.id = e.project_id AND p.tenant_id = e.tenant_id
		LEFT JOIN phg_tasks t ON t.id = e.task_id AND t.tenant_id = e.tenant_id
		LEFT JOIN phg_users u ON u.id = e.user_id AND u.tenant_id = e.tenant_id
		WHERE e.tenant_id = ? AND e.workspace_id = ? AND e.user_id IN (`+sqlPlaceholders(len(userIDs))+`)
		  AND e.work_date >= ? AND e.work_date <= ?
		ORDER BY e.work_date ASC, e.created_at_ms ASC`,
		args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]EntryDTO, 0)
	for rows.Next() {
		var e EntryDTO
		var prjID, prjCode, prjName, taskID, taskTitle, userName, userAvatar sql.NullString
		if err := rows.Scan(
			&e.ID, &e.WorkspaceID, &prjID, &prjCode, &prjName, &taskID, &taskTitle,
			&e.UserID, &userName, &userAvatar, &e.Category, &e.WorkDate,
			&e.Minutes, &e.Note, &e.Status, &e.CreatedAtMs, &e.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		e.ProjectID = prjID.String
		e.ProjectCode = prjCode.String
		e.ProjectName = prjName.String
		e.TaskID = taskID.String
		e.TaskTitle = taskTitle.String
		e.UserName = userName.String
		e.UserAvatar = userAvatar.String
		e.Hours = minutesToHours(e.Minutes)
		out = append(out, e)
	}
	return out, rows.Err()
}

// filterViewableEntries keeps the entries the caller may see, reusing the backing array of entries.
func filterViewableEntries(rc reqctx.RequestContext, entries []EntryDTO, visiblePrjs map[string]struct{}, restricted bool) []EntryDTO {
	out := entries[:0]
	for _, e := range entries {
		if e.ProjectID != "" {
			if !rc.IsProjectAllowed(e.ProjectID) {
				continue
			}
			if restricted {
				if _, ok := visiblePrjs[e.ProjectID]; !ok {
					continue
				}
			}
		} else if e.UserID != rc.ActorID && rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
			// A project-scoped key never sees a colleague's no-project time (meetings, leave, support).
			continue
		}
		out = append(out, e)
	}
	return out
}

// sqlPlaceholders returns "?,?,…" with n placeholders (n >= 1).
func sqlPlaceholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func (s *Service) loadPeriodByUserWeek(ctx context.Context, tenantID, workspaceID, userID, weekStart string) (*PeriodDTO, error) {
	var p PeriodDTO
	var userName, userAvatar, reviewerID, reviewerName sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT tp.id, tp.workspace_id, tp.user_id, u.display_name, u.avatar_color,
		       tp.week_start, tp.total_minutes, tp.status, tp.reviewer_id, r.display_name,
		       tp.review_comment, tp.submitted_at_ms, tp.reviewed_at_ms, tp.created_at_ms, tp.updated_at_ms
		FROM phg_timesheet_periods tp
		LEFT JOIN phg_users u ON u.id = tp.user_id AND u.tenant_id = tp.tenant_id
		LEFT JOIN phg_users r ON r.id = tp.reviewer_id AND r.tenant_id = tp.tenant_id
		WHERE tp.tenant_id = ? AND tp.workspace_id = ? AND tp.user_id = ? AND tp.week_start = ?`,
		tenantID, workspaceID, userID, weekStart).Scan(
		&p.ID, &p.WorkspaceID, &p.UserID, &userName, &userAvatar,
		&p.WeekStart, &p.TotalMinutes, &p.Status, &reviewerID, &reviewerName,
		&p.ReviewComment, &p.SubmittedAtMs, &p.ReviewedAtMs, &p.CreatedAtMs, &p.UpdatedAtMs,
	)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, weekEnd, _, _ := WeekRangeForDate(p.WeekStart)
	p.WeekEnd = weekEnd
	p.UserName = userName.String
	p.UserAvatarColor = userAvatar.String
	p.ReviewerID = reviewerID.String
	p.ReviewerName = reviewerName.String
	p.TotalHours = minutesToHours(p.TotalMinutes)
	return &p, nil
}

// assignableTaskColumns and assignableTaskJoins build leaf-task queries over t; tm is the target user's
// collaborator row (bound to the joins' ?), at most one per task because (task_id, user_id, role) is the key.
const assignableTaskColumns = `
		SELECT t.id, t.project_id, p.code, p.name, p.status, t.title, t.status, t.priority,
		       t.assignee_id, t.duration_half_days, t.allocation_pct, t.planned_hours_override_tenths,
		       CASE WHEN tm.task_id IS NULL THEN 0 ELSE 1 END`

const assignableTaskJoins = `
		JOIN phg_projects p ON p.id = t.project_id AND p.tenant_id = t.tenant_id
		LEFT JOIN phg_task_members tm
		  ON tm.tenant_id = t.tenant_id AND tm.task_id = t.id AND tm.user_id = ? AND tm.role = 'collaborator'`

// writeProjectScopeSQL appends the caller's project visibility and API-key project whitelist on p.
func writeProjectScopeSQL(q *strings.Builder, args []any, rc reqctx.RequestContext, wsRole string) []any {
	if rc.PrincipalType != reqctx.PrincipalSystem && wsRole != "owner" && wsRole != "admin" {
		q.WriteString(` AND ` + visibleProjectPredicate)
		args = append(args, rc.ActorID)
	}
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		q.WriteString(` AND p.id IN (` + sqlPlaceholders(len(rc.AllowedProjects)) + `)`)
		for _, pid := range rc.AllowedProjects {
			args = append(args, pid)
		}
	}
	return args
}

// loadAssignableTasks lists the tasks the week grid offers by default: those assigned to userID, those userID
// collaborates on, and those with entries this week. Other workspace tasks are found via SearchAssignableTasks,
// so a week view never scans every task of the workspace.
func (s *Service) loadAssignableTasks(ctx context.Context, rc reqctx.RequestContext, workspaceID, wsRole, userID string, includeTaskIDs map[string]bool) ([]AssignableTaskDTO, error) {
	// Start from the user's own task IDs (both branches use an index) instead of OR-filtering every task.
	var q strings.Builder
	q.WriteString(assignableTaskColumns + `
		FROM (
		    SELECT id AS task_id FROM phg_tasks WHERE tenant_id = ? AND assignee_id = ?
		    UNION
		    SELECT task_id FROM phg_task_members WHERE tenant_id = ? AND user_id = ? AND role = 'collaborator'`)
	args := []any{rc.TenantID, userID, rc.TenantID, userID}
	if len(includeTaskIDs) > 0 {
		q.WriteString(`
		    UNION
		    SELECT id FROM phg_tasks WHERE tenant_id = ? AND id IN (` + sqlPlaceholders(len(includeTaskIDs)) + `)`)
		args = append(args, rc.TenantID)
		for tid := range includeTaskIDs {
			args = append(args, tid)
		}
	}
	q.WriteString(`
		) mine
		JOIN phg_tasks t ON t.id = mine.task_id AND t.tenant_id = ?` + assignableTaskJoins + `
		WHERE p.workspace_id = ? AND t.is_summary = 0`)
	args = append(args, rc.TenantID, userID, workspaceID)
	args = writeProjectScopeSQL(&q, args, rc, wsRole)
	out, err := s.queryAssignableTasks(ctx, rc.TenantID, workspaceID, userID, q.String(), args, func(tid, pStatus, tStatus string) bool {
		return includeTaskIDs[tid] || (pStatus != "archived" && pStatus != "completed" && tStatus != "cancelled")
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].AssignedToMe != out[j].AssignedToMe {
			return out[i].AssignedToMe
		}
		iHas := includeTaskIDs[out[i].TaskID]
		jHas := includeTaskIDs[out[j].TaskID]
		if iHas != jHas {
			return iHas
		}
		if out[i].ProjectCode != out[j].ProjectCode {
			return out[i].ProjectCode < out[j].ProjectCode
		}
		return out[i].Title < out[j].Title
	})
	return out, nil
}

// SearchAssignableTasks finds open leaf tasks the caller can see by task title, project code, or project name,
// for adding rows beyond the defaults of GetWeek. An empty query returns the most recently updated tasks.
func (s *Service) SearchAssignableTasks(ctx context.Context, rc reqctx.RequestContext, workspaceID, query string, limit int) ([]AssignableTaskDTO, error) {
	role, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read")
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	if utf8.RuneCountInString(needle) > MaxTaskSearchRunes {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SEARCH_QUERY_TOO_LONG", "搜索关键词不能超过 100 个字符")
	}
	if limit <= 0 || limit > MaxTaskSearchLimit {
		limit = MaxTaskSearchLimit
	}
	var q strings.Builder
	q.WriteString(assignableTaskColumns + `
		FROM phg_tasks t` + assignableTaskJoins + `
		WHERE t.tenant_id = ? AND p.workspace_id = ? AND t.is_summary = 0`)
	args := []any{rc.ActorID, rc.TenantID, workspaceID}
	args = writeProjectScopeSQL(&q, args, rc, role)
	q.WriteString(` AND p.status NOT IN ('archived', 'completed') AND t.status <> 'cancelled'`)
	if needle != "" {
		// INSTR instead of LIKE: user input needs no wildcard escaping, and both engines support it.
		q.WriteString(` AND (INSTR(LOWER(t.title), ?) > 0 OR INSTR(LOWER(p.code), ?) > 0 OR INSTR(LOWER(p.name), ?) > 0)`)
		args = append(args, needle, needle, needle)
	}
	q.WriteString(` ORDER BY p.updated_at_ms DESC, t.updated_at_ms DESC, t.id ASC LIMIT ?`)
	args = append(args, limit)
	return s.queryAssignableTasks(ctx, rc.TenantID, workspaceID, rc.ActorID, q.String(), args, nil)
}

// queryAssignableTasks runs an assignableTaskColumns query, keeps rows accepted by keep (all when nil), and
// fills lifetime logged minutes for just those tasks.
func (s *Service) queryAssignableTasks(ctx context.Context, tenantID, workspaceID, userID, query string, args []any, keep func(taskID, projectStatus, taskStatus string) bool) ([]AssignableTaskDTO, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	out := make([]AssignableTaskDTO, 0)
	for rows.Next() {
		var tid, pid, pCode, pName, pStatus, title, tStatus, prio string
		var assignee sql.NullString
		var durHD, allocPct, collab int
		var override sql.NullInt64
		if err := rows.Scan(&tid, &pid, &pCode, &pName, &pStatus, &title, &tStatus, &prio, &assignee, &durHD, &allocPct, &override, &collab); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if keep != nil && !keep(tid, pStatus, tStatus) {
			continue
		}
		var ovPtr *int
		if override.Valid {
			v := int(override.Int64)
			ovPtr = &v
		}
		out = append(out, AssignableTaskDTO{
			TaskID:       tid,
			ProjectID:    pid,
			ProjectCode:  pCode,
			ProjectName:  pName,
			Title:        title,
			Status:       tStatus,
			Priority:     prio,
			AssignedToMe: (assignee.Valid && assignee.String == userID) || collab == 1,
			PlannedHours: ComputePlannedHours(durHD, allocPct, ovPtr),
		})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	// Close before the next query: a transaction-bound caller shares one connection.
	_ = rows.Close()
	if len(out) == 0 {
		return out, nil
	}

	prjSeen := make(map[string]bool)
	prjArgs := make([]any, 0)
	taskArgs := make([]any, 0, len(out))
	for _, t := range out {
		if !prjSeen[t.ProjectID] {
			prjSeen[t.ProjectID] = true
			prjArgs = append(prjArgs, t.ProjectID)
		}
		taskArgs = append(taskArgs, t.TaskID)
	}
	lArgs := make([]any, 0, 2+len(prjArgs)+len(taskArgs))
	lArgs = append(lArgs, tenantID, workspaceID)
	lArgs = append(lArgs, prjArgs...)
	lArgs = append(lArgs, taskArgs...)
	// project_id IN (...) lets the (tenant_id, project_id, task_id) index serve the aggregate.
	lRows, err := s.db.QueryContext(ctx, `
		SELECT task_id, COALESCE(SUM(minutes), 0)
		FROM phg_timesheet_entries
		WHERE tenant_id = ? AND workspace_id = ?
		  AND project_id IN (`+sqlPlaceholders(len(prjArgs))+`)
		  AND task_id IN (`+sqlPlaceholders(len(taskArgs))+`)
		GROUP BY task_id`,
		lArgs...)
	if err != nil {
		return nil, err
	}
	defer lRows.Close()
	loggedByTask := make(map[string]int, len(out))
	for lRows.Next() {
		var tid string
		var mins int
		if err := lRows.Scan(&tid, &mins); err != nil {
			return nil, err
		}
		loggedByTask[tid] = mins
	}
	if err := lRows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].LoggedMinutesTotal = loggedByTask[out[i].TaskID]
	}
	return out, nil
}

// SubmitPeriod locks all entries in a Mon..Sun week as submitted, upserts the period row, and publishes timesheet.submitted.
func (s *Service) SubmitPeriod(ctx context.Context, rc reqctx.RequestContext, workspaceID, rawWeekStart string) (*PeriodDTO, error) {
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "项目受限 API 密钥不允许提交整周工时")
	}
	if _, err := s.authorizeTimesheetWrite(ctx, rc, workspaceID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(rawWeekStart) == "" {
		rawWeekStart = CurrentDateCST(s.nowMs())
	}
	weekStart, weekEnd, _, err := WeekRangeForDate(rawWeekStart)
	if err != nil {
		return nil, err
	}

	now := s.nowMs()
	var periodID string
	var pending error
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.lockUserTimesheetInTx(txCtx, tx, rc.TenantID, rc.ActorID); err != nil {
			return err
		}
		var existingID, existingStatus string
		err := tx.QueryRowContext(txCtx, `
			SELECT id, status FROM phg_timesheet_periods
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ? AND week_start = ?`,
			rc.TenantID, workspaceID, rc.ActorID, weekStart).Scan(&existingID, &existingStatus)
		if err != nil && !errors.Is(err, db.ErrNoRows) {
			return err
		}
		if existingStatus == StatusSubmitted || existingStatus == StatusApproved {
			return errs.New(CodePeriodLocked, http.StatusConflict, "TIMESHEET_ALREADY_SUBMITTED", "本周工时已提交或已通过，不可重复提交")
		}

		var totalMinutes, entryCount int
		if err := tx.QueryRowContext(txCtx, `
			SELECT COALESCE(SUM(minutes), 0), COUNT(1)
			FROM phg_timesheet_entries
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?
			  AND work_date >= ? AND work_date <= ?`,
			rc.TenantID, workspaceID, rc.ActorID, weekStart, weekEnd).Scan(&totalMinutes, &entryCount); err != nil {
			return err
		}
		if entryCount == 0 || totalMinutes <= 0 {
			return errs.New(CodeEmptyWeek, http.StatusUnprocessableEntity, "EMPTY_TIMESHEET_WEEK", "本周暂无已填报的工时记录，无法提交审核")
		}

		if s.gate != nil {
			if _, gErr := s.gate.RequireApproval(txCtx, rc, ext.ApprovalTarget{
				WorkspaceID: workspaceID,
				Action:      ext.ApprovalActionTimesheetSubmit,
				TargetType:  "timesheet_period",
				TargetID:    ext.TimesheetApprovalTargetID(rc.ActorID, weekStart),
				Title:       "工时提交：" + weekStart + " 当周",
				Payload:     map[string]any{"weekStart": weekStart, "totalMinutes": totalMinutes, "entryCount": entryCount},
			}); gErr != nil {
				if _, ok := ext.AsApprovalPending(gErr); ok {
					// Commit only the approval request; the week is submitted when it is approved.
					pending = gErr
					return nil
				}
				return gErr
			}
		}

		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_timesheet_entries
			SET status = 'submitted', updated_at_ms = ?
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?
			  AND work_date >= ? AND work_date <= ?`,
			now, rc.TenantID, workspaceID, rc.ActorID, weekStart, weekEnd); err != nil {
			return err
		}

		if existingID == "" {
			periodID = newID(prefixPeriod)
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_timesheet_periods
					(id, tenant_id, workspace_id, user_id, week_start, total_minutes, status, reviewer_id, review_comment, submitted_at_ms, reviewed_at_ms, created_at_ms, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, 'submitted', NULL, '', ?, 0, ?, ?)`,
				periodID, rc.TenantID, workspaceID, rc.ActorID, weekStart, totalMinutes, now, now, now); err != nil {
				return err
			}
		} else {
			periodID = existingID
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_timesheet_periods
				SET total_minutes = ?, status = 'submitted', reviewer_id = NULL, review_comment = '',
				    submitted_at_ms = ?, reviewed_at_ms = 0, updated_at_ms = ?
				WHERE tenant_id = ? AND id = ?`,
				totalMinutes, now, now, rc.TenantID, periodID); err != nil {
				return err
			}
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "timesheet.submit",
			RiskLevel:     "L1",
			TargetType:    events.TargetTimesheetPeriod,
			TargetID:      periodID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":  workspaceID,
				"weekStart":    weekStart,
				"totalMinutes": totalMinutes,
				"entryCount":   entryCount,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.TimesheetSubmitted,
			TenantID:      rc.TenantID,
			WorkspaceID:   workspaceID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetTimesheetPeriod,
			TargetID:      periodID,
			Payload: events.TimesheetPeriodPayload{
				PeriodID:  periodID,
				UserID:    rc.ActorID,
				WeekStart: weekStart,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if pending != nil {
		return nil, pending
	}
	return s.loadPeriodByUserWeek(ctx, rc.TenantID, workspaceID, rc.ActorID, weekStart)
}

// ReviewPeriod approves or rejects a submitted weekly period, writes an audit log, and emits a domain event.
func (s *Service) ReviewPeriod(ctx context.Context, rc reqctx.RequestContext, cmd ReviewPeriodCmd) (*PeriodDTO, error) {
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "项目受限 API 密钥不允许审核整周工时")
	}
	role, err := s.authorizeWorkspace(ctx, rc, cmd.WorkspaceID, "project:read")
	if err != nil {
		return nil, err
	}
	if rc.IsKeyOrAgent() && !rc.HasScope("task:write") {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: task:write")
	}
	periodID := strings.TrimSpace(cmd.PeriodID)
	if periodID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_PERIOD_ID", "缺少工时周期标识")
	}
	decision := strings.TrimSpace(cmd.Decision)
	if decision != StatusApproved && decision != StatusRejected {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DECISION", "审核决定须为 approved 或 rejected")
	}
	reason, err := validateNote(cmd.Reason)
	if err != nil {
		return nil, err
	}
	if decision == StatusRejected && reason == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "REJECT_REASON_REQUIRED", "驳回工时必须填写驳回理由")
	}

	now := s.nowMs()
	var periodUserID, weekStart string
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var pWSID, pStatus string
		var totalMinutes int
		err := tx.QueryRowContext(txCtx, `
			SELECT workspace_id, user_id, week_start, total_minutes, status
			FROM phg_timesheet_periods
			WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, periodID).Scan(&pWSID, &periodUserID, &weekStart, &totalMinutes, &pStatus)
		if errors.Is(err, db.ErrNoRows) || pWSID != cmd.WorkspaceID {
			return errs.New(CodeNotFound, http.StatusNotFound, "PERIOD_NOT_FOUND", "工时周期不存在")
		}
		if err != nil {
			return err
		}
		if pStatus != StatusSubmitted {
			return errs.New(CodeInvalidState, http.StatusConflict, "PERIOD_NOT_SUBMITTED", "仅待审核状态的工时周期可执行审核操作")
		}

		_, weekEnd, _, err := WeekRangeForDate(weekStart)
		if err != nil {
			return err
		}
		allowed, err := s.canReviewPeriodInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, role, periodUserID, weekStart, weekEnd)
		if err != nil {
			return err
		}
		if !allowed {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "REVIEWER_PERMISSION_REQUIRED", "仅工作空间管理员或所涉及项目的负责人可审核工时")
		}

		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_timesheet_periods
			SET status = ?, reviewer_id = ?, review_comment = ?, reviewed_at_ms = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			decision, rc.ActorID, reason, now, now, rc.TenantID, periodID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_timesheet_entries
			SET status = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?
			  AND work_date >= ? AND work_date <= ?`,
			decision, now, rc.TenantID, cmd.WorkspaceID, periodUserID, weekStart, weekEnd); err != nil {
			return err
		}

		auditAction := "timesheet.approve"
		evType := events.TimesheetApproved
		if decision == StatusRejected {
			auditAction = "timesheet.reject"
			evType = events.TimesheetRejected
		}
		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        auditAction,
			RiskLevel:     "L2",
			TargetType:    events.TargetTimesheetPeriod,
			TargetID:      periodID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":  cmd.WorkspaceID,
				"periodId":     periodID,
				"userId":       periodUserID,
				"weekStart":    weekStart,
				"decision":     decision,
				"reason":       reason,
				"totalMinutes": totalMinutes,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          evType,
			TenantID:      rc.TenantID,
			WorkspaceID:   cmd.WorkspaceID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetTimesheetPeriod,
			TargetID:      periodID,
			Payload: events.TimesheetPeriodPayload{
				PeriodID:  periodID,
				UserID:    periodUserID,
				WeekStart: weekStart,
				Reviewer:  rc.ActorID,
				Reason:    reason,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.loadPeriodByUserWeek(ctx, rc.TenantID, cmd.WorkspaceID, periodUserID, weekStart)
}

// WithdrawPeriod allows the period owner to pull a submitted weekly period back to draft,
// also transitioning submitted entries back to draft and cancelling any pending timesheet.submit approval request.
func (s *Service) WithdrawPeriod(ctx context.Context, rc reqctx.RequestContext, workspaceID, periodID string) (*PeriodDTO, error) {
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "项目受限 API 密钥不允许撤回整周工时")
	}
	if _, err := s.authorizeTimesheetWrite(ctx, rc, workspaceID); err != nil {
		return nil, err
	}
	periodID = strings.TrimSpace(periodID)
	if periodID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_PERIOD_ID", "缺少工时周期标识")
	}

	now := s.nowMs()
	var periodUserID, weekStart string
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.lockUserTimesheetInTx(txCtx, tx, rc.TenantID, rc.ActorID); err != nil {
			return err
		}
		var pWSID, pStatus string
		var totalMinutes int
		err := tx.QueryRowContext(txCtx, `
			SELECT workspace_id, user_id, week_start, total_minutes, status
			FROM phg_timesheet_periods
			WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, periodID).Scan(&pWSID, &periodUserID, &weekStart, &totalMinutes, &pStatus)
		if errors.Is(err, db.ErrNoRows) || pWSID != workspaceID {
			return errs.New(CodeNotFound, http.StatusNotFound, "PERIOD_NOT_FOUND", "工时周期不存在")
		}
		if err != nil {
			return err
		}
		if periodUserID != rc.ActorID {
			return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "NOT_PERIOD_OWNER", "仅提交人本人可撤回待审核的工时周期")
		}
		if pStatus != StatusSubmitted {
			return errs.New(CodeInvalidState, http.StatusConflict, "PERIOD_NOT_SUBMITTED", "仅待审核状态的工时周期可执行撤回操作")
		}

		_, weekEnd, _, err := WeekRangeForDate(weekStart)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_timesheet_periods
			SET status = 'draft', submitted_at_ms = 0, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			now, rc.TenantID, periodID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_timesheet_entries
			SET status = 'draft', updated_at_ms = ?
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?
			  AND work_date >= ? AND work_date <= ? AND status = 'submitted'`,
			now, rc.TenantID, workspaceID, periodUserID, weekStart, weekEnd); err != nil {
			return err
		}

		// Cancel any open pending timesheet.submit approval request targeting this period (dual-engine safe: materialize before updating).
		targetKey := ext.TimesheetApprovalTargetID(periodUserID, weekStart)
		rows, qErr := tx.QueryContext(txCtx, `
			SELECT id FROM phg_approval_requests
			WHERE tenant_id = ? AND workspace_id = ? AND action = ? AND status = 'pending'
			  AND (target_id = ? OR target_id = ?)`,
			rc.TenantID, workspaceID, ext.ApprovalActionTimesheetSubmit, targetKey, periodID)
		if qErr == nil {
			var pendingReqIDs []string
			for rows.Next() {
				var rid string
				if err := rows.Scan(&rid); err != nil {
					_ = rows.Close()
					return err
				}
				pendingReqIDs = append(pendingReqIDs, rid)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
			for _, rid := range pendingReqIDs {
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_approval_requests
					SET status = 'cancelled', decided_at_ms = ?, updated_at_ms = ?
					WHERE tenant_id = ? AND id = ? AND status = 'pending'`,
					now, now, rc.TenantID, rid); err != nil {
					return err
				}
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_approval_steps
					SET decided_by = ?, comment = CASE WHEN comment = '' THEN '提交人已撤回工时' ELSE comment END, decided_at_ms = ?
					WHERE tenant_id = ? AND request_id = ? AND status IN ('pending', 'waiting')`,
					rc.ActorID, now, rc.TenantID, rid); err != nil {
					return err
				}
			}
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "timesheet.withdraw",
			RiskLevel:     "L1",
			TargetType:    events.TargetTimesheetPeriod,
			TargetID:      periodID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":  workspaceID,
				"periodId":     periodID,
				"weekStart":    weekStart,
				"totalMinutes": totalMinutes,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.loadPeriodByUserWeek(ctx, rc.TenantID, workspaceID, periodUserID, weekStart)
}

// ReopenPeriod allows a workspace owner/admin or the original reviewer (who still holds review rights)
// to reopen an approved weekly period back to draft or rejected, recording an L2 audit log and notifying the submitter.
func (s *Service) ReopenPeriod(ctx context.Context, rc reqctx.RequestContext, cmd ReopenPeriodCmd) (*PeriodDTO, error) {
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_SCOPED_KEY_FORBIDDEN", "项目受限 API 密钥不允许重开整周工时")
	}
	role, err := s.authorizeWorkspace(ctx, rc, cmd.WorkspaceID, "project:read")
	if err != nil {
		return nil, err
	}
	if rc.IsKeyOrAgent() && !rc.HasScope("task:write") {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: task:write")
	}
	periodID := strings.TrimSpace(cmd.PeriodID)
	if periodID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_PERIOD_ID", "缺少工时周期标识")
	}
	reason, err := validateNote(cmd.Reason)
	if err != nil {
		return nil, err
	}
	if reason == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "REOPEN_REASON_REQUIRED", "重开已通过的工时必须填写原因")
	}
	targetStatus := strings.TrimSpace(cmd.TargetStatus)
	if targetStatus == "" {
		targetStatus = StatusDraft
	}
	if targetStatus != StatusDraft && targetStatus != StatusRejected {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TARGET_STATUS", "重开目标状态须为 draft 或 rejected")
	}

	now := s.nowMs()
	var periodUserID, weekStart string
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var pWSID, pStatus, pReviewerID string
		var totalMinutes int
		err := tx.QueryRowContext(txCtx, `
			SELECT workspace_id, user_id, week_start, total_minutes, status, COALESCE(reviewer_id, '')
			FROM phg_timesheet_periods
			WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, periodID).Scan(&pWSID, &periodUserID, &weekStart, &totalMinutes, &pStatus, &pReviewerID)
		if errors.Is(err, db.ErrNoRows) || pWSID != cmd.WorkspaceID {
			return errs.New(CodeNotFound, http.StatusNotFound, "PERIOD_NOT_FOUND", "工时周期不存在")
		}
		if err != nil {
			return err
		}
		if err := s.lockUserTimesheetInTx(txCtx, tx, rc.TenantID, periodUserID); err != nil {
			return err
		}
		// Re-check status after taking the user lock (MySQL REPEATABLE READ safety).
		if err := tx.QueryRowContext(txCtx, `
			SELECT status, COALESCE(reviewer_id, '')
			FROM phg_timesheet_periods
			WHERE tenant_id = ? AND id = ?`,
			rc.TenantID, periodID).Scan(&pStatus, &pReviewerID); err != nil {
			return err
		}
		if pStatus != StatusApproved {
			return errs.New(CodeInvalidState, http.StatusConflict, "PERIOD_NOT_APPROVED", "仅已通过状态的工时周期可执行重开操作")
		}

		_, weekEnd, _, err := WeekRangeForDate(weekStart)
		if err != nil {
			return err
		}
		isAdmin := role == "owner" || role == "admin"
		if !isAdmin {
			if pReviewerID == "" || pReviewerID != rc.ActorID {
				return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "REOPEN_PERMISSION_REQUIRED", "仅工作空间管理员或原审核人可重开已通过的工时周期")
			}
			allowed, err := s.canReviewPeriodInTx(txCtx, tx, rc.TenantID, cmd.WorkspaceID, rc.ActorID, role, periodUserID, weekStart, weekEnd)
			if err != nil {
				return err
			}
			if !allowed {
				return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "REOPEN_PERMISSION_REQUIRED", "原审核人当前已无权审核该工时周期，无法重开")
			}
		}

		if targetStatus == StatusDraft {
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_timesheet_periods
				SET status = ?, reviewer_id = ?, review_comment = ?, submitted_at_ms = 0, reviewed_at_ms = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND id = ?`,
				targetStatus, rc.ActorID, reason, now, now, rc.TenantID, periodID); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_timesheet_periods
				SET status = ?, reviewer_id = ?, review_comment = ?, reviewed_at_ms = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND id = ?`,
				targetStatus, rc.ActorID, reason, now, now, rc.TenantID, periodID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_timesheet_entries
			SET status = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?
			  AND work_date >= ? AND work_date <= ? AND status = 'approved'`,
			targetStatus, now, rc.TenantID, cmd.WorkspaceID, periodUserID, weekStart, weekEnd); err != nil {
			return err
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "timesheet.reopen",
			RiskLevel:     "L2",
			TargetType:    events.TargetTimesheetPeriod,
			TargetID:      periodID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":  cmd.WorkspaceID,
				"periodId":     periodID,
				"userId":       periodUserID,
				"weekStart":    weekStart,
				"targetStatus": targetStatus,
				"reason":       reason,
				"totalMinutes": totalMinutes,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.TimesheetRejected,
			TenantID:      rc.TenantID,
			WorkspaceID:   cmd.WorkspaceID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetTimesheetPeriod,
			TargetID:      periodID,
			Payload: events.TimesheetPeriodPayload{
				PeriodID:  periodID,
				UserID:    periodUserID,
				WeekStart: weekStart,
				Reviewer:  rc.ActorID,
				Reason:    reason,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.loadPeriodByUserWeek(ctx, rc.TenantID, cmd.WorkspaceID, periodUserID, weekStart)
}

// ListPeriods returns weekly approval periods for either the caller ("mine") or reviewable team members ("team").
func (s *Service) ListPeriods(ctx context.Context, rc reqctx.RequestContext, workspaceID, statusFilter, scope string) ([]PeriodDTO, error) {
	role, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read")
	if err != nil {
		return nil, err
	}
	cleanScope := strings.TrimSpace(scope)
	if cleanScope == "" {
		cleanScope = "mine"
	}
	if cleanScope != "mine" && cleanScope != "team" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_SCOPE", "scope 参数须为 mine 或 team")
	}
	cleanStatus := strings.TrimSpace(statusFilter)
	if cleanStatus != "" && cleanStatus != StatusDraft && cleanStatus != StatusSubmitted && cleanStatus != StatusApproved && cleanStatus != StatusRejected {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_STATUS", "状态过滤参数不合法")
	}

	isAdmin := role == "owner" || role == "admin"
	// Managed projects use the same predicate as isWorkspaceProjectOwner, so one query answers both questions.
	// Loaded BEFORE opening the outer rows cursor to avoid nested cursors (SQL #4).
	var ownedProjects map[string]bool
	if cleanScope == "team" && !isAdmin {
		ownedProjects, err = s.loadManagedProjectIDs(ctx, rc.TenantID, workspaceID, rc.ActorID, role)
		if err != nil {
			return nil, err
		}
		if len(ownedProjects) == 0 {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "TEAM_TIMESHEET_FORBIDDEN", "仅工作空间管理员或项目负责人可查看团队待审工时")
		}
	}

	var q strings.Builder
	args := []any{rc.TenantID, workspaceID}
	q.WriteString(`
		SELECT tp.id, tp.workspace_id, tp.user_id, u.display_name, u.avatar_color,
		       tp.week_start, tp.total_minutes, tp.status, tp.reviewer_id, r.display_name,
		       tp.review_comment, tp.submitted_at_ms, tp.reviewed_at_ms, tp.created_at_ms, tp.updated_at_ms
		FROM phg_timesheet_periods tp
		LEFT JOIN phg_users u ON u.id = tp.user_id AND u.tenant_id = tp.tenant_id
		LEFT JOIN phg_users r ON r.id = tp.reviewer_id AND r.tenant_id = tp.tenant_id
		WHERE tp.tenant_id = ? AND tp.workspace_id = ?`)
	if cleanScope == "mine" {
		q.WriteString(` AND tp.user_id = ?`)
		args = append(args, rc.ActorID)
	}
	if cleanStatus != "" {
		q.WriteString(` AND tp.status = ?`)
		args = append(args, cleanStatus)
	}
	q.WriteString(` ORDER BY tp.week_start DESC, tp.submitted_at_ms DESC LIMIT 200`)

	rows, err := s.db.QueryContext(ctx, q.String(), args...)
	if err != nil {
		return nil, err
	}

	periods := make([]PeriodDTO, 0)
	for rows.Next() {
		var p PeriodDTO
		var userName, userAvatar, reviewerID, reviewerName sql.NullString
		if err := rows.Scan(
			&p.ID, &p.WorkspaceID, &p.UserID, &userName, &userAvatar,
			&p.WeekStart, &p.TotalMinutes, &p.Status, &reviewerID, &reviewerName,
			&p.ReviewComment, &p.SubmittedAtMs, &p.ReviewedAtMs, &p.CreatedAtMs, &p.UpdatedAtMs,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_, weekEnd, _, _ := WeekRangeForDate(p.WeekStart)
		p.WeekEnd = weekEnd
		p.UserName = userName.String
		p.UserAvatarColor = userAvatar.String
		p.ReviewerID = reviewerID.String
		p.ReviewerName = reviewerName.String
		p.TotalHours = minutesToHours(p.TotalMinutes)
		periods = append(periods, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	if len(periods) == 0 {
		return periods, nil
	}

	// Load every listed period's entries in one ranged query (users × [oldest week, newest week]) and bucket
	// them by period, instead of two queries plus a visibility reload per period.
	visiblePrjs, restricted, err := s.loadVisibleProjectIDs(ctx, rc, workspaceID, role)
	if err != nil {
		return nil, err
	}
	type periodKey struct{ userID, weekStart string }
	listed := make(map[periodKey]bool, len(periods))
	userIDs := make([]string, 0)
	userSeen := make(map[string]bool)
	fromDate, toDate := periods[0].WeekStart, periods[0].WeekEnd
	for _, p := range periods {
		listed[periodKey{p.UserID, p.WeekStart}] = true
		if !userSeen[p.UserID] {
			userSeen[p.UserID] = true
			userIDs = append(userIDs, p.UserID)
		}
		if p.WeekStart < fromDate {
			fromDate = p.WeekStart
		}
		if p.WeekEnd > toDate {
			toDate = p.WeekEnd
		}
	}
	raw, err := s.queryRawEntries(ctx, rc.TenantID, workspaceID, userIDs, fromDate, toDate)
	if err != nil {
		return nil, err
	}
	entriesByPeriod := make(map[periodKey][]EntryDTO, len(periods))
	// Project sets cover ALL entries of the period, including private projects invisible to the caller, so a
	// project manager only sees periods whose project entries are all under projects they manage.
	projectsByPeriod := make(map[periodKey]map[string]bool)
	for _, e := range raw {
		weekStart, _, _, err := WeekRangeForDate(e.WorkDate)
		if err != nil {
			return nil, err
		}
		k := periodKey{e.UserID, weekStart}
		if !listed[k] {
			continue
		}
		entriesByPeriod[k] = append(entriesByPeriod[k], e)
		if e.ProjectID != "" {
			if projectsByPeriod[k] == nil {
				projectsByPeriod[k] = make(map[string]bool)
			}
			projectsByPeriod[k][e.ProjectID] = true
		}
	}

	out := make([]PeriodDTO, 0, len(periods))
	for i := range periods {
		k := periodKey{periods[i].UserID, periods[i].WeekStart}
		if cleanScope == "team" && !isAdmin {
			prjs := projectsByPeriod[k]
			if len(prjs) == 0 {
				continue
			}
			allOwned := true
			for pid := range prjs {
				if !ownedProjects[pid] {
					allOwned = false
					break
				}
			}
			if !allOwned {
				continue
			}
		}
		weekEntries := entriesByPeriod[k]
		if weekEntries == nil {
			weekEntries = make([]EntryDTO, 0)
		}
		periods[i].Entries = filterViewableEntries(rc, weekEntries, visiblePrjs, restricted)
		out = append(out, periods[i])
	}
	return out, nil
}

// GetTaskTimesheet returns planned vs logged hours and entries for a single task (caller already verified AuthorizeProjectAccess).
func (s *Service) GetTaskTimesheet(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) (*TaskTimesheetDTO, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return nil, errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	var workspaceID, title string
	var durHD, allocPct int
	var override sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT p.workspace_id, t.title, t.duration_half_days, t.allocation_pct, t.planned_hours_override_tenths
		FROM phg_tasks t
		JOIN phg_projects p ON p.id = t.project_id AND p.tenant_id = t.tenant_id
		WHERE t.tenant_id = ? AND t.project_id = ? AND t.id = ?`,
		rc.TenantID, projectID, taskID).Scan(&workspaceID, &title, &durHD, &allocPct, &override)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在或无权访问")
	}
	if err != nil {
		return nil, err
	}

	var ovPtr *int
	if override.Valid {
		v := int(override.Int64)
		ovPtr = &v
	}
	planned := ComputePlannedHours(durHD, allocPct, ovPtr)

	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, e.workspace_id, e.project_id, p.code, p.name, e.task_id, t.title,
		       e.user_id, u.display_name, u.avatar_color, e.category, e.work_date,
		       e.minutes, e.note, e.status, e.created_at_ms, e.updated_at_ms
		FROM phg_timesheet_entries e
		LEFT JOIN phg_projects p ON p.id = e.project_id AND p.tenant_id = e.tenant_id
		LEFT JOIN phg_tasks t ON t.id = e.task_id AND t.tenant_id = e.tenant_id
		LEFT JOIN phg_users u ON u.id = e.user_id AND u.tenant_id = e.tenant_id
		WHERE e.tenant_id = ? AND e.project_id = ? AND e.task_id = ?
		ORDER BY e.work_date DESC, e.created_at_ms DESC`,
		rc.TenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]EntryDTO, 0)
	loggedMinutes := 0
	for rows.Next() {
		var e EntryDTO
		var prjID, prjCode, prjName, tid, tTitle, uName, uAvatar sql.NullString
		if err := rows.Scan(
			&e.ID, &e.WorkspaceID, &prjID, &prjCode, &prjName, &tid, &tTitle,
			&e.UserID, &uName, &uAvatar, &e.Category, &e.WorkDate,
			&e.Minutes, &e.Note, &e.Status, &e.CreatedAtMs, &e.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		e.ProjectID = prjID.String
		e.ProjectCode = prjCode.String
		e.ProjectName = prjName.String
		e.TaskID = tid.String
		e.TaskTitle = tTitle.String
		e.UserName = uName.String
		e.UserAvatar = uAvatar.String
		e.Hours = minutesToHours(e.Minutes)
		loggedMinutes += e.Minutes
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	loggedHours := minutesToHours(loggedMinutes)
	variance := round2(loggedHours - planned)
	overrun := (planned > 0 || (ovPtr != nil && *ovPtr == 0)) && loggedHours > planned

	return &TaskTimesheetDTO{
		ProjectID:     projectID,
		WorkspaceID:   workspaceID,
		TaskID:        taskID,
		TaskTitle:     title,
		LoggedMinutes: loggedMinutes,
		LoggedHours:   loggedHours,
		PlannedHours:  planned,
		VarianceHours: variance,
		Overrun:       overrun,
		Entries:       entries,
	}, nil
}

// GetSummary computes Planned vs Actual hours and overrun breakdown grouped by project, user, or task.
func (s *Service) GetSummary(ctx context.Context, rc reqctx.RequestContext, q SummaryQuery) (*SummaryReportDTO, error) {
	wsRole, err := s.authorizeWorkspace(ctx, rc, q.WorkspaceID, "project:read")
	if err != nil {
		return nil, err
	}
	visiblePrjs, restricted, err := s.loadVisibleProjectIDs(ctx, rc, q.WorkspaceID, wsRole)
	if err != nil {
		return nil, err
	}
	fromStr, toStr, err := s.normalizeDateRange(q.From, q.To)
	if err != nil {
		return nil, err
	}
	groupBy := strings.TrimSpace(q.GroupBy)
	if groupBy == "" {
		groupBy = "project"
	}
	if groupBy != "project" && groupBy != "user" && groupBy != "task" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_GROUP_BY", "groupBy 参数须为 user、project 或 task")
	}

	prjFilter := strings.TrimSpace(q.ProjectID)
	if prjFilter != "" {
		if !rc.IsProjectAllowed(prjFilter) {
			return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "目标项目不在 API 密钥允许范围内")
		}
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, q.WorkspaceID, prjFilter).Scan(&exists); err != nil {
			return nil, err
		}
		if exists == 0 {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或不属于当前工作空间")
		}
		if restricted {
			if _, ok := visiblePrjs[prjFilter]; !ok {
				return nil, errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或不属于当前工作空间")
			}
		}
	}

	entries, err := s.loadReportEntries(ctx, rc, q.WorkspaceID, wsRole, fromStr, toStr, prjFilter, visiblePrjs, restricted)
	if err != nil {
		return nil, err
	}

	// Load leaf tasks for planned hours calculation.
	type taskInfo struct {
		id           string
		projectID    string
		projectCode  string
		projectName  string
		projectState string
		title        string
		assigneeID   string
		assigneeName string
		plannedHours float64
	}
	taskArgs := []any{rc.TenantID, q.WorkspaceID}
	taskSQL := `
		SELECT t.id, t.project_id, p.code, p.name, p.status, t.title,
		       COALESCE(t.assignee_id, ''), COALESCE(u.display_name, ''),
		       t.duration_half_days, t.allocation_pct, t.planned_hours_override_tenths
		FROM phg_tasks t
		JOIN phg_projects p ON p.id = t.project_id AND p.tenant_id = t.tenant_id
		LEFT JOIN phg_users u ON u.id = t.assignee_id AND u.tenant_id = t.tenant_id
		WHERE t.tenant_id = ? AND p.workspace_id = ? AND t.is_summary = 0 AND t.status <> 'cancelled'`
	if prjFilter != "" {
		taskSQL += ` AND t.project_id = ?`
		taskArgs = append(taskArgs, prjFilter)
	}
	tRows, err := s.db.QueryContext(ctx, taskSQL, taskArgs...)
	if err != nil {
		return nil, err
	}
	defer tRows.Close()

	entryProjectSet := make(map[string]bool)
	entryTaskSet := make(map[string]bool)
	for _, e := range entries {
		if e.ProjectID != "" {
			entryProjectSet[e.ProjectID] = true
		}
		if e.TaskID != "" {
			entryTaskSet[e.TaskID] = true
		}
	}

	tasks := make([]taskInfo, 0)
	for tRows.Next() {
		var ti taskInfo
		var durHD, allocPct int
		var override sql.NullInt64
		if err := tRows.Scan(&ti.id, &ti.projectID, &ti.projectCode, &ti.projectName, &ti.projectState, &ti.title, &ti.assigneeID, &ti.assigneeName, &durHD, &allocPct, &override); err != nil {
			return nil, err
		}
		if !rc.IsProjectAllowed(ti.projectID) {
			continue
		}
		if restricted {
			if _, ok := visiblePrjs[ti.projectID]; !ok {
				continue
			}
		}
		if ti.projectState == "archived" && prjFilter == "" && !entryProjectSet[ti.projectID] {
			continue
		}
		var ovPtr *int
		if override.Valid {
			v := int(override.Int64)
			ovPtr = &v
		}
		ti.plannedHours = ComputePlannedHours(durHD, allocPct, ovPtr)
		tasks = append(tasks, ti)
	}
	if err := tRows.Err(); err != nil {
		_ = tRows.Close()
		return nil, err
	}
	_ = tRows.Close()

	buckets := make(map[string]*SummaryRowDTO)
	ensureBucket := func(key string, initFn func() *SummaryRowDTO) *SummaryRowDTO {
		if b, ok := buckets[key]; ok {
			return b
		}
		b := initFn()
		buckets[key] = b
		return b
	}

	switch groupBy {
	case "project":
		// Ensure all non-archived projects (or filtered project) appear even if 0 tasks/entries.
		pArgs := []any{rc.TenantID, q.WorkspaceID}
		pSQL := `SELECT id, code, name, status FROM phg_projects WHERE tenant_id = ? AND workspace_id = ?`
		if prjFilter != "" {
			pSQL += ` AND id = ?`
			pArgs = append(pArgs, prjFilter)
		}
		pRows, pErr := s.db.QueryContext(ctx, pSQL, pArgs...)
		if pErr != nil {
			return nil, pErr
		}
		for pRows.Next() {
			var pid, pCode, pName, pSt string
			if err := pRows.Scan(&pid, &pCode, &pName, &pSt); err != nil {
				_ = pRows.Close()
				return nil, err
			}
			if !rc.IsProjectAllowed(pid) {
				continue
			}
			if restricted {
				if _, ok := visiblePrjs[pid]; !ok {
					continue
				}
			}
			if pSt == "archived" && prjFilter == "" && !entryProjectSet[pid] {
				continue
			}
			ensureBucket("prj:"+pid, func() *SummaryRowDTO {
				return &SummaryRowDTO{
					Key:         "prj:" + pid,
					Label:       pName,
					SubLabel:    pCode,
					ProjectID:   pid,
					ProjectCode: pCode,
				}
			})
		}
		_ = pRows.Close()

		for _, ti := range tasks {
			b := ensureBucket("prj:"+ti.projectID, func() *SummaryRowDTO {
				return &SummaryRowDTO{
					Key:         "prj:" + ti.projectID,
					Label:       ti.projectName,
					SubLabel:    ti.projectCode,
					ProjectID:   ti.projectID,
					ProjectCode: ti.projectCode,
				}
			})
			b.PlannedHours = round2(b.PlannedHours + ti.plannedHours)
		}
		for _, e := range entries {
			if e.ProjectID != "" {
				b := ensureBucket("prj:"+e.ProjectID, func() *SummaryRowDTO {
					return &SummaryRowDTO{
						Key:         "prj:" + e.ProjectID,
						Label:       e.ProjectName,
						SubLabel:    e.ProjectCode,
						ProjectID:   e.ProjectID,
						ProjectCode: e.ProjectCode,
					}
				})
				b.LoggedMinutes += e.Minutes
				b.EntryCount++
			} else {
				b := ensureBucket("non_project", func() *SummaryRowDTO {
					return &SummaryRowDTO{
						Key:      "non_project",
						Label:    "非项目工时（会议 / 支持 / 其他）",
						Category: CategoryOther,
					}
				})
				b.LoggedMinutes += e.Minutes
				b.EntryCount++
			}
		}

	case "user":
		// Preload workspace members so names are always populated.
		uRows, uErr := s.db.QueryContext(ctx, `
			SELECT u.id, u.display_name, wm.role
			FROM phg_workspace_members wm
			JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
			WHERE wm.tenant_id = ? AND wm.workspace_id = ?`,
			rc.TenantID, q.WorkspaceID)
		if uErr != nil {
			return nil, uErr
		}
		for uRows.Next() {
			var uid, uname, urole string
			if err := uRows.Scan(&uid, &uname, &urole); err != nil {
				_ = uRows.Close()
				return nil, err
			}
			ensureBucket("usr:"+uid, func() *SummaryRowDTO {
				return &SummaryRowDTO{
					Key:      "usr:" + uid,
					Label:    uname,
					SubLabel: urole,
					UserID:   uid,
				}
			})
		}
		_ = uRows.Close()

		for _, ti := range tasks {
			if ti.assigneeID == "" {
				if ti.plannedHours > 0 {
					b := ensureBucket("usr:unassigned", func() *SummaryRowDTO {
						return &SummaryRowDTO{
							Key:      "usr:unassigned",
							Label:    "未指派任务",
							SubLabel: "无负责人",
						}
					})
					b.PlannedHours = round2(b.PlannedHours + ti.plannedHours)
				}
				continue
			}
			b := ensureBucket("usr:"+ti.assigneeID, func() *SummaryRowDTO {
				lbl := ti.assigneeName
				if lbl == "" {
					lbl = ti.assigneeID
				}
				return &SummaryRowDTO{
					Key:    "usr:" + ti.assigneeID,
					Label:  lbl,
					UserID: ti.assigneeID,
				}
			})
			b.PlannedHours = round2(b.PlannedHours + ti.plannedHours)
		}
		for _, e := range entries {
			b := ensureBucket("usr:"+e.UserID, func() *SummaryRowDTO {
				lbl := e.UserName
				if lbl == "" {
					lbl = e.UserID
				}
				return &SummaryRowDTO{
					Key:    "usr:" + e.UserID,
					Label:  lbl,
					UserID: e.UserID,
				}
			})
			b.LoggedMinutes += e.Minutes
			b.EntryCount++
		}

	case "task":
		for _, ti := range tasks {
			if prjFilter == "" && !entryTaskSet[ti.id] && ti.projectState == "completed" {
				continue
			}
			b := ensureBucket("tsk:"+ti.id, func() *SummaryRowDTO {
				return &SummaryRowDTO{
					Key:         "tsk:" + ti.id,
					Label:       ti.title,
					SubLabel:    ti.projectCode + " · " + ti.projectName,
					ProjectID:   ti.projectID,
					ProjectCode: ti.projectCode,
					TaskID:      ti.id,
					Category:    CategoryProject,
				}
			})
			b.PlannedHours = round2(b.PlannedHours + ti.plannedHours)
		}
		for _, e := range entries {
			if e.TaskID != "" {
				b := ensureBucket("tsk:"+e.TaskID, func() *SummaryRowDTO {
					lbl := e.TaskTitle
					if lbl == "" {
						lbl = "已删除任务"
					}
					return &SummaryRowDTO{
						Key:         "tsk:" + e.TaskID,
						Label:       lbl,
						SubLabel:    e.ProjectCode + " · " + e.ProjectName,
						ProjectID:   e.ProjectID,
						ProjectCode: e.ProjectCode,
						TaskID:      e.TaskID,
						Category:    e.Category,
					}
				})
				b.LoggedMinutes += e.Minutes
				b.EntryCount++
			} else if e.ProjectID != "" {
				key := "prj_general:" + e.ProjectID + ":" + e.Category
				b := ensureBucket(key, func() *SummaryRowDTO {
					return &SummaryRowDTO{
						Key:         key,
						Label:       e.ProjectName + "（" + CategoryLabelZH(e.Category) + "）",
						SubLabel:    e.ProjectCode,
						ProjectID:   e.ProjectID,
						ProjectCode: e.ProjectCode,
						Category:    e.Category,
					}
				})
				b.LoggedMinutes += e.Minutes
				b.EntryCount++
			} else {
				key := "cat:" + e.Category
				b := ensureBucket(key, func() *SummaryRowDTO {
					return &SummaryRowDTO{
						Key:      key,
						Label:    "非项目 · " + CategoryLabelZH(e.Category),
						SubLabel: "非项目工时",
						Category: e.Category,
					}
				})
				b.LoggedMinutes += e.Minutes
				b.EntryCount++
			}
		}
	}

	rows := make([]SummaryRowDTO, 0, len(buckets))
	var totalPlanned float64
	var totalLoggedMin int
	var overrunCount int
	for _, b := range buckets {
		b.LoggedHours = minutesToHours(b.LoggedMinutes)
		b.VarianceHours = round2(b.LoggedHours - b.PlannedHours)
		b.Overrun = b.PlannedHours > 0 && b.LoggedHours > b.PlannedHours
		if b.Overrun {
			overrunCount++
		}
		totalPlanned = round2(totalPlanned + b.PlannedHours)
		totalLoggedMin += b.LoggedMinutes
		rows = append(rows, *b)
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Overrun != rows[j].Overrun {
			return rows[i].Overrun
		}
		if rows[i].LoggedMinutes != rows[j].LoggedMinutes {
			return rows[i].LoggedMinutes > rows[j].LoggedMinutes
		}
		if rows[i].PlannedHours != rows[j].PlannedHours {
			return rows[i].PlannedHours > rows[j].PlannedHours
		}
		return rows[i].Label < rows[j].Label
	})

	projectMinutes := 0
	nonProjectMinutes := 0
	for _, e := range entries {
		if e.Category == CategoryProject {
			projectMinutes += e.Minutes
		} else {
			nonProjectMinutes += e.Minutes
		}
	}

	totalLoggedHours := minutesToHours(totalLoggedMin)
	totalVariance := round2(totalLoggedHours - totalPlanned)

	return &SummaryReportDTO{
		WorkspaceID:       q.WorkspaceID,
		From:              fromStr,
		To:                toStr,
		ProjectID:         prjFilter,
		GroupBy:           groupBy,
		PlannedHours:      totalPlanned,
		LoggedMinutes:     totalLoggedMin,
		LoggedHours:       totalLoggedHours,
		VarianceHours:     totalVariance,
		Overrun:           totalPlanned > 0 && totalLoggedHours > totalPlanned,
		OverrunCount:      overrunCount,
		ProjectMinutes:    projectMinutes,
		NonProjectMinutes: nonProjectMinutes,
		Rows:              rows,
	}, nil
}

func (s *Service) normalizeDateRange(rawFrom, rawTo string) (string, string, error) {
	defFrom, defTo := DefaultMonthRangeCST(s.nowMs())
	fromStr := strings.TrimSpace(rawFrom)
	toStr := strings.TrimSpace(rawTo)
	if fromStr == "" {
		fromStr = defFrom
	}
	if toStr == "" {
		toStr = defTo
	}
	ft, fs, err := ParseWorkDate(fromStr)
	if err != nil {
		return "", "", err
	}
	tt, ts, err := ParseWorkDate(toStr)
	if err != nil {
		return "", "", err
	}
	if tt.Before(ft) {
		return "", "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DATE_RANGE", "结束日期不能早于开始日期")
	}
	return fs, ts, nil
}

// loadReportEntries returns the workspace entries a caller may see in summaries and exports (D09 §4.14).
// Workspace owner/admin see every member; everyone else sees their own entries plus colleagues' entries on
// projects they manage. A colleague's no-project time (meetings, leave, support) is admin-only and never
// reaches a project-scoped API key. A colleague's note survives only when the caller could review that
// colleague's week, i.e. manages every project in it (the canReviewPeriodInTx rule).
func (s *Service) loadReportEntries(ctx context.Context, rc reqctx.RequestContext, workspaceID, wsRole, fromDate, toDate, projectID string, visiblePrjs map[string]struct{}, restricted bool) ([]EntryDTO, error) {
	isAdmin := rc.PrincipalType == reqctx.PrincipalSystem || wsRole == "owner" || wsRole == "admin"
	projectScopedKey := rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0
	var managed map[string]bool
	if !isAdmin {
		var err error
		if managed, err = s.loadManagedProjectIDs(ctx, rc.TenantID, workspaceID, rc.ActorID, wsRole); err != nil {
			return nil, err
		}
	}
	raw, err := s.queryWorkspaceEntriesForRange(ctx, rc, workspaceID, fromDate, toDate, projectID)
	if err != nil {
		return nil, err
	}
	entries := raw[:0]
	othersVisible := false
	for _, e := range raw {
		if restricted && e.ProjectID != "" {
			if _, ok := visiblePrjs[e.ProjectID]; !ok {
				continue
			}
		}
		if e.UserID != rc.ActorID {
			if e.ProjectID == "" {
				if !isAdmin || projectScopedKey {
					continue
				}
			} else if !isAdmin && !managed[e.ProjectID] {
				continue
			}
			othersVisible = true
		}
		entries = append(entries, e)
	}
	if isAdmin || !othersVisible {
		return entries, nil
	}

	reviewable, err := s.loadReviewableWeeks(ctx, rc, workspaceID, managed, fromDate, toDate)
	if err != nil {
		return nil, err
	}
	weekOf := make(map[string]string)
	for i := range entries {
		e := &entries[i]
		if e.UserID == rc.ActorID {
			continue
		}
		ws, ok := weekOf[e.WorkDate]
		if !ok {
			ws, _, _, _ = WeekRangeForDate(e.WorkDate)
			weekOf[e.WorkDate] = ws
		}
		if !reviewable[e.UserID+"|"+ws] {
			e.Note = ""
		}
	}
	return entries, nil
}

// loadReviewableWeeks reports, per "userID|weekStart" of colleagues within the weeks covering [fromDate, toDate],
// whether every project in that week is managed by the caller. It looks at all of the colleague's project
// entries in the week, not just the requested range or project filter, so a partial filter cannot widen access.
func (s *Service) loadReviewableWeeks(ctx context.Context, rc reqctx.RequestContext, workspaceID string, managed map[string]bool, fromDate, toDate string) (map[string]bool, error) {
	weekFrom, _, _, err := WeekRangeForDate(fromDate)
	if err != nil {
		return nil, err
	}
	_, weekTo, _, err := WeekRangeForDate(toDate)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT user_id, work_date, project_id
		FROM phg_timesheet_entries
		WHERE tenant_id = ? AND workspace_id = ? AND user_id <> ?
		  AND work_date >= ? AND work_date <= ? AND project_id IS NOT NULL`,
		rc.TenantID, workspaceID, rc.ActorID, weekFrom, weekTo)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	reviewable := make(map[string]bool)
	weekOf := make(map[string]string)
	for rows.Next() {
		var userID, workDate, projectID string
		if err := rows.Scan(&userID, &workDate, &projectID); err != nil {
			return nil, err
		}
		ws, ok := weekOf[workDate]
		if !ok {
			ws, _, _, _ = WeekRangeForDate(workDate)
			weekOf[workDate] = ws
		}
		key := userID + "|" + ws
		if prev, seen := reviewable[key]; !seen || prev {
			reviewable[key] = managed[projectID]
		}
	}
	return reviewable, rows.Err()
}

func (s *Service) queryWorkspaceEntriesForRange(ctx context.Context, rc reqctx.RequestContext, workspaceID, fromDate, toDate, projectID string) ([]EntryDTO, error) {
	args := []any{rc.TenantID, workspaceID, fromDate, toDate}
	q := `
		SELECT e.id, e.workspace_id, e.project_id, p.code, p.name, e.task_id, t.title,
		       e.user_id, u.display_name, u.avatar_color, e.category, e.work_date,
		       e.minutes, e.note, e.status, e.created_at_ms, e.updated_at_ms
		FROM phg_timesheet_entries e
		LEFT JOIN phg_projects p ON p.id = e.project_id AND p.tenant_id = e.tenant_id
		LEFT JOIN phg_tasks t ON t.id = e.task_id AND t.tenant_id = e.tenant_id
		LEFT JOIN phg_users u ON u.id = e.user_id AND u.tenant_id = e.tenant_id
		WHERE e.tenant_id = ? AND e.workspace_id = ?
		  AND e.work_date >= ? AND e.work_date <= ?`
	if projectID != "" {
		q += ` AND e.project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY e.work_date ASC, u.display_name ASC, e.created_at_ms ASC`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]EntryDTO, 0)
	for rows.Next() {
		var e EntryDTO
		var prjID, prjCode, prjName, taskID, taskTitle, userName, userAvatar sql.NullString
		if err := rows.Scan(
			&e.ID, &e.WorkspaceID, &prjID, &prjCode, &prjName, &taskID, &taskTitle,
			&e.UserID, &userName, &userAvatar, &e.Category, &e.WorkDate,
			&e.Minutes, &e.Note, &e.Status, &e.CreatedAtMs, &e.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		e.ProjectID = prjID.String
		if e.ProjectID != "" && !rc.IsProjectAllowed(e.ProjectID) {
			continue
		}
		e.ProjectCode = prjCode.String
		e.ProjectName = prjName.String
		e.TaskID = taskID.String
		e.TaskTitle = taskTitle.String
		e.UserName = userName.String
		e.UserAvatar = userAvatar.String
		e.Hours = minutesToHours(e.Minutes)
		out = append(out, e)
	}
	return out, rows.Err()
}

func nullableStr(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}
