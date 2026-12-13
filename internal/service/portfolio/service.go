package portfolio

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// ProjectAuthorizer optionally verifies per-project visibility/RBAC (implemented by auth.Service).
type ProjectAuthorizer interface {
	AuthorizeProjectAccess(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (workspaceID string, role string, err error)
}

// CollabBroadcaster optionally broadcasts external schedule mutations to connected project rooms.
type CollabBroadcaster interface {
	BroadcastExternalMutation(tenantID, projectID, kind string, newRev int64)
}

// Config wires dependencies into the Portfolio & Reports service.
type Config struct {
	DB      *db.DBBundle
	Project project.Service
	Authz   ProjectAuthorizer
	Collab  CollabBroadcaster
	Events  *events.Bus
	Audit   ext.AuditLogger
	NowFunc func() int64
}

type calCacheKey struct {
	id      string
	version int64
}

// Service implements Multi-Project Portfolios, Cross-Project Gantt, Resource Heatmap,
// Cross-Project Dependencies, Schedule Variance / Earned Value (SPI/CPI), Reports Center & Exports.
type Service struct {
	db      *db.DBBundle
	prjSvc  project.Service
	authz   ProjectAuthorizer
	collab  CollabBroadcaster
	events  *events.Bus
	audit   ext.AuditLogger
	nowFunc func() int64

	calMu    sync.RWMutex
	calCache map[calCacheKey]*cpm.BitsetCalendar

	// alignHops maps tenant+task to the hop count of a pending cross-project alignment reschedule
	// (see takeAlignHop); entries live until that reschedule's event is handled.
	alignMu   sync.Mutex
	alignHops map[string]int
}

// NewService constructs a Portfolio & Reports service with safe defaults for optional seams.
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
		db:        cfg.DB,
		prjSvc:    cfg.Project,
		authz:     cfg.Authz,
		collab:    cfg.Collab,
		events:    cfg.Events,
		audit:     al,
		nowFunc:   nf,
		calCache:  make(map[calCacheKey]*cpm.BitsetCalendar),
		alignHops: make(map[string]int),
	}
}

func (s *Service) nowMs() int64 {
	return s.nowFunc()
}

// currentEvalSlot converts nowMs() into the current Asia/Shanghai half-day slot (matching domain/project).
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

// currentDateISO returns today's YYYY-MM-DD in Asia/Shanghai.
func (s *Service) currentDateISO() string {
	iso, _ := cpm.SlotToISODate(s.currentEvalSlot())
	return iso
}

func slotToDateISO(slot int) string {
	if slot < 0 {
		slot = 0
	}
	if slot >= cpm.MaxSlots {
		slot = cpm.MaxSlots - 1
	}
	iso, _ := cpm.SlotToISODate(slot)
	return iso
}

// endSlotToInclusiveDateISO converts a right-open end_slot into the inclusive calendar date YYYY-MM-DD.
func endSlotToInclusiveDateISO(endSlot, startSlot int) string {
	if endSlot <= startSlot {
		return slotToDateISO(startSlot)
	}
	return slotToDateISO(endSlot - 1)
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func roleAllowsPortfolioScope(role, scope string) bool {
	switch scope {
	case "project:read", "task:read", "export:read":
		return role == "viewer" || role == "commenter" || role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "task:write":
		return role == "member" || role == "editor" || role == "manager" || role == "admin" || role == "owner"
	case "project:write":
		return role == "manager" || role == "admin" || role == "owner"
	case "workspace:admin":
		return role == "admin" || role == "owner"
	default:
		return false
	}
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
	if requiredScope != "" && !roleAllowsPortfolioScope(role, requiredScope) {
		return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前工作空间角色权限不足")
	}
	return role, nil
}

func (s *Service) authorizeProject(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (string, string, error) {
	if rc.TenantID == "" || (rc.ActorID == "" && rc.PrincipalType != reqctx.PrincipalSystem) {
		return "", "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return "", "", errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_PROJECT_ID", "缺少项目标识")
	}
	if !rc.IsProjectAllowed(pid) {
		return "", "", errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_OUT_OF_KEY_WHITELIST", "项目不存在或不在密钥允许范围内")
	}
	if s.authz != nil && rc.PrincipalType != reqctx.PrincipalSystem {
		return s.authz.AuthorizeProjectAccess(ctx, rc, pid, requiredScope)
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		var wsID string
		err := s.db.QueryRowContext(ctx, `SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`, rc.TenantID, pid).Scan(&wsID)
		if errors.Is(err, db.ErrNoRows) {
			return "", "", errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
		}
		if err != nil {
			return "", "", err
		}
		return wsID, "owner", nil
	}

	var wsID, visibility, wsRole, prjRole string
	err := s.db.QueryRowContext(ctx, `
		SELECT p.workspace_id, COALESCE(p.visibility, 'workspace'), wm.role, COALESCE(pm.role, '')
		FROM phg_projects p
		JOIN phg_workspace_members wm
		  ON wm.tenant_id = p.tenant_id AND wm.workspace_id = p.workspace_id AND wm.user_id = ?
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.id = ?`,
		rc.ActorID, rc.ActorID, rc.TenantID, pid).Scan(&wsID, &visibility, &wsRole, &prjRole)
	if errors.Is(err, db.ErrNoRows) {
		return "", "", errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
	}
	if err != nil {
		return "", "", err
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != wsID {
		return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间访问")
	}

	effectiveRole := wsRole
	if wsRole != "owner" && wsRole != "admin" {
		if prjRole != "" {
			effectiveRole = prjRole
		} else if visibility == "private" {
			return "", "", errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
		}
	}
	if requiredScope != "" {
		if !roleAllowsPortfolioScope(effectiveRole, requiredScope) || (rc.IsKeyOrAgent() && !rc.HasScope(requiredScope)) {
			return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前角色或密钥缺少所需权限: "+requiredScope)
		}
	}
	return wsID, effectiveRole, nil
}

// userInfo caches workspace user display metadata.
type userInfo struct {
	ID          string
	Name        string
	AvatarColor string
}

func (s *Service) loadTenantUsers(ctx context.Context, tenantID string) map[string]userInfo {
	out := make(map[string]userInfo)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, display_name, avatar_color
		FROM phg_users
		WHERE tenant_id = ?`, tenantID)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var u userInfo
		if rows.Scan(&u.ID, &u.Name, &u.AvatarColor) == nil {
			if u.AvatarColor == "" {
				u.AvatarColor = "#4F46E5"
			}
			out[u.ID] = u
		}
	}
	return out
}

func (s *Service) loadCompiledCalendar(ctx context.Context, tenantID, calendarID string) *cpm.BitsetCalendar {
	if calendarID == "" {
		return cpm.MustCompileDefaultChinaCalendar()
	}
	var code, name, tz, ovJSON string
	var mask int
	var ver int64
	err := s.db.QueryRowContext(ctx, `
		SELECT code, name, timezone_iana, workweek_mask, overrides_json, version
		FROM phg_calendars
		WHERE tenant_id = ? AND id = ?`, tenantID, calendarID).Scan(&code, &name, &tz, &mask, &ovJSON, &ver)
	if err != nil {
		return cpm.MustCompileDefaultChinaCalendar()
	}
	key := calCacheKey{id: calendarID, version: ver}
	s.calMu.RLock()
	cached := s.calCache[key]
	s.calMu.RUnlock()
	if cached != nil {
		return cached
	}
	var overrides []cpm.OverrideRule
	if ovJSON != "" && ovJSON != "[]" {
		_ = json.Unmarshal([]byte(ovJSON), &overrides)
	}
	cal, cErr := cpm.CompileCalendar(cpm.CalendarConfig{
		ID:           calendarID,
		Code:         code,
		Name:         name,
		TimezoneIANA: tz,
		Version:      ver,
		WorkweekMask: uint8(mask),
		Overrides:    overrides,
	})
	if cErr != nil {
		return cpm.MustCompileDefaultChinaCalendar()
	}
	s.calMu.Lock()
	if len(s.calCache) > 256 {
		clear(s.calCache)
	}
	s.calCache[key] = cal
	s.calMu.Unlock()
	return cal
}

// projectRow is the internal DB row representation of phg_projects used across portfolio queries.
type projectRow struct {
	ID                string
	WorkspaceID       string
	CalendarID        string
	Code              string
	Name              string
	Description       string
	Status            string
	HealthStatus      string
	HealthScore       int
	AnchorStartSlot   int
	CalcStartSlot     int
	CalcEndSlot       int
	ProgressPct       int
	TaskCount         int
	CriticalTaskCount int
	ActiveBaselineID  string
	FolderID          string
	OwnerID           string
	Rev               int64
	UpdatedAtMs       int64
}

func (s *Service) loadVisibleWorkspaceProjects(ctx context.Context, rc reqctx.RequestContext, workspaceID, portfolioID, statusFilter string) ([]projectRow, error) {
	// Enforce D09 §4.14 project-level private visibility in SQL, with the same outcome as
	// ProjectAuthorizer.AuthorizeProjectAccess(project:read) but without one round trip per project:
	// non-members see nothing, keys need project:read within their bound workspace, workspace owner/admin
	// and system see all, other members see workspace-visible projects plus private ones they belong to.
	// The key project whitelist is applied per row below.
	restrictPrivate := false
	if rc.PrincipalType != reqctx.PrincipalSystem {
		if rc.IsKeyOrAgent() && ((rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID) || !rc.HasScope("project:read")) {
			return nil, nil
		}
		var wsRole string
		err := s.db.QueryRowContext(ctx, `
			SELECT role FROM phg_workspace_members
			WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
			rc.TenantID, workspaceID, rc.ActorID).Scan(&wsRole)
		if errors.Is(err, db.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		restrictPrivate = wsRole != "owner" && wsRole != "admin"
	}

	query := `
		SELECT p.id, p.workspace_id, p.calendar_id, p.code, p.name, p.description, p.status,
		       p.health_status, p.health_score, p.anchor_start_slot, p.calc_start_slot, p.calc_end_slot,
		       p.progress_pct, p.task_count, p.critical_task_count, COALESCE(p.active_baseline_id, ''),
		       COALESCE(p.settings_json, '{}'), p.owner_id, p.rev, p.updated_at_ms
		FROM phg_projects p`
	args := make([]any, 0, 10)
	if portfolioID != "" {
		query += ` JOIN phg_portfolio_projects pp ON pp.project_id = p.id AND pp.tenant_id = p.tenant_id AND pp.portfolio_id = ?`
		args = append(args, portfolioID)
	}
	query += ` WHERE p.tenant_id = ? AND p.workspace_id = ?`
	args = append(args, rc.TenantID, workspaceID)
	if restrictPrivate {
		query += ` AND (COALESCE(p.visibility, 'workspace') <> 'private' OR EXISTS (SELECT 1 FROM phg_project_members pm WHERE pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?))`
		args = append(args, rc.ActorID)
	}
	if statusFilter != "" {
		query += ` AND p.status = ?`
		args = append(args, statusFilter)
	}
	if portfolioID != "" {
		query += ` ORDER BY pp.position ASC, p.updated_at_ms DESC`
	} else {
		query += ` ORDER BY p.updated_at_ms DESC, p.code ASC`
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var list []projectRow
	for rows.Next() {
		var p projectRow
		var settingsJSON string
		if err := rows.Scan(
			&p.ID, &p.WorkspaceID, &p.CalendarID, &p.Code, &p.Name, &p.Description, &p.Status,
			&p.HealthStatus, &p.HealthScore, &p.AnchorStartSlot, &p.CalcStartSlot, &p.CalcEndSlot,
			&p.ProgressPct, &p.TaskCount, &p.CriticalTaskCount, &p.ActiveBaselineID,
			&settingsJSON, &p.OwnerID, &p.Rev, &p.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		if rc.IsKeyOrAgent() && !rc.IsProjectAllowed(p.ID) {
			continue
		}
		if settingsJSON != "" && settingsJSON != "{}" {
			var meta struct {
				FolderID string `json:"folderId"`
			}
			if json.Unmarshal([]byte(settingsJSON), &meta) == nil {
				p.FolderID = strings.TrimSpace(meta.FolderID)
			}
		}
		list = append(list, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	return list, nil
}

func (s *Service) loadWorkspaceFolders(ctx context.Context, tenantID, workspaceID string) map[string]string {
	out := make(map[string]string)
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(settings_json, '{}') FROM phg_workspaces WHERE tenant_id = ? AND id = ?`, tenantID, workspaceID).Scan(&raw); err != nil {
		return out
	}
	if raw == "" || raw == "{}" {
		return out
	}
	var parsed struct {
		Folders []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"folders"`
	}
	if json.Unmarshal([]byte(raw), &parsed) == nil {
		for _, f := range parsed.Folders {
			if f.ID != "" {
				out[f.ID] = f.Name
			}
		}
	}
	return out
}

// ============================================================================
// Resilient Optional Cross-Module Queries (Timesheet v13 & RAID v15)
// ============================================================================

// tableExists checks whether an optional module table has been migrated into the current DB.
func (s *Service) tableExists(ctx context.Context, tableName string) bool {
	rows, err := s.db.QueryContext(ctx, `SELECT 1 FROM `+tableName+` LIMIT 0`)
	if err != nil {
		return false
	}
	_ = rows.Close()
	return true
}

// queryTimesheetMinutesByProject returns logged minutes per project_id; returns empty map if timesheet table is absent.
func (s *Service) queryTimesheetMinutesByProject(ctx context.Context, tenantID, workspaceID string) (map[string]int64, bool) {
	out := make(map[string]int64)
	if !s.tableExists(ctx, "phg_timesheet_entries") {
		return out, false
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT project_id, COALESCE(SUM(minutes), 0)
		FROM phg_timesheet_entries
		WHERE tenant_id = ? AND workspace_id = ? AND project_id IS NOT NULL AND project_id <> ''
		GROUP BY project_id`, tenantID, workspaceID)
	if err != nil {
		return out, false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pid string
		var mins int64
		if rows.Scan(&pid, &mins) == nil {
			out[pid] = mins
		}
	}
	return out, true
}

// queryProjectTimesheetBreakdown returns timesheet breakdowns for one or more projects; gracefully degrades when absent.
func (s *Service) queryProjectTimesheetBreakdown(ctx context.Context, tenantID string, projectIDs []string, users map[string]userInfo, plannedHours float64) TimesheetReportSummary {
	res := TimesheetReportSummary{
		Available:    false,
		PlannedHours: round2(plannedHours),
		ByCategory:   []TimesheetCategoryBucket{},
		ByStatus:     []TimesheetStatusBucket{},
		ByMember:     []TimesheetMemberBucket{},
	}
	if len(projectIDs) == 0 || !s.tableExists(ctx, "phg_timesheet_entries") {
		res.VarianceHours = round2(-plannedHours)
		return res
	}
	placeholders := make([]string, len(projectIDs))
	args := make([]any, 0, 1+len(projectIDs))
	args = append(args, tenantID)
	for i, pid := range projectIDs {
		placeholders[i] = "?"
		args = append(args, pid)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id, category, status, COALESCE(SUM(minutes), 0)
		FROM phg_timesheet_entries
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		GROUP BY user_id, category, status`, args...)
	if err != nil {
		res.VarianceHours = round2(-plannedHours)
		return res
	}
	defer func() { _ = rows.Close() }()

	res.Available = true
	catMins := make(map[string]int64)
	statMins := make(map[string]int64)
	userMins := make(map[string]int64)
	var totalMins int64

	for rows.Next() {
		var uid, cat, st string
		var mins int64
		if rows.Scan(&uid, &cat, &st, &mins) == nil {
			totalMins += mins
			catMins[cat] += mins
			statMins[st] += mins
			userMins[uid] += mins
		}
	}

	res.TotalLoggedHours = round2(float64(totalMins) / 60.0)
	res.VarianceHours = round2(res.TotalLoggedHours - plannedHours)

	catOrder := []struct{ k, l string }{
		{"project", "项目研发"},
		{"meeting", "会议沟通"},
		{"support", "支持协作"},
		{"other", "其他事务"},
	}
	for _, c := range catOrder {
		if m := catMins[c.k]; m > 0 {
			res.ByCategory = append(res.ByCategory, TimesheetCategoryBucket{
				Category: c.k,
				Label:    c.l,
				Hours:    round2(float64(m) / 60.0),
			})
		}
	}

	statOrder := []struct{ k, l string }{
		{"approved", "已通过"},
		{"submitted", "待审核"},
		{"draft", "草稿"},
		{"rejected", "已驳回"},
	}
	for _, st := range statOrder {
		if m := statMins[st.k]; m > 0 {
			res.ByStatus = append(res.ByStatus, TimesheetStatusBucket{
				Status: st.k,
				Label:  st.l,
				Hours:  round2(float64(m) / 60.0),
			})
		}
	}

	for uid, m := range userMins {
		uName := uid
		if u, ok := users[uid]; ok && u.Name != "" {
			uName = u.Name
		}
		res.ByMember = append(res.ByMember, TimesheetMemberBucket{
			UserID:   uid,
			UserName: uName,
			Hours:    round2(float64(m) / 60.0),
		})
	}
	sort.Slice(res.ByMember, func(i, j int) bool {
		if res.ByMember[i].Hours != res.ByMember[j].Hours {
			return res.ByMember[i].Hours > res.ByMember[j].Hours
		}
		return res.ByMember[i].UserID < res.ByMember[j].UserID
	})
	return res
}

// queryProjectTimesheetMinutesByMember returns user_id -> logged minutes for member reporting.
func (s *Service) queryProjectTimesheetMinutesByMember(ctx context.Context, tenantID string, projectIDs []string) map[string]int64 {
	out := make(map[string]int64)
	if len(projectIDs) == 0 || !s.tableExists(ctx, "phg_timesheet_entries") {
		return out
	}
	placeholders := make([]string, len(projectIDs))
	args := make([]any, 0, 1+len(projectIDs))
	args = append(args, tenantID)
	for i, pid := range projectIDs {
		placeholders[i] = "?"
		args = append(args, pid)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id, COALESCE(SUM(minutes), 0)
		FROM phg_timesheet_entries
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		GROUP BY user_id`, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid string
		var mins int64
		if rows.Scan(&uid, &mins) == nil {
			out[uid] = mins
		}
	}
	return out
}

// queryRaidSummary resiliently reads phg_raid_items (v15) using dynamic column detection so it degrades
// cleanly when v15 is not installed and tolerates schema column name variations.
func (s *Service) queryRaidSummary(ctx context.Context, tenantID string, projectIDs []string) (RaidReportSummary, map[string][]RaidBriefDTO) {
	summary := RaidReportSummary{
		Available: false,
		ByType:    map[string]int{"risk": 0, "issue": 0, "assumption": 0, "decision": 0},
		ByLevel:   map[string]int{"critical": 0, "high": 0, "medium": 0, "low": 0},
	}
	byProj := make(map[string][]RaidBriefDTO)
	if len(projectIDs) == 0 || !s.tableExists(ctx, "phg_raid_items") {
		return summary, byProj
	}
	placeholders := make([]string, len(projectIDs))
	args := make([]any, 0, 1+len(projectIDs))
	args = append(args, tenantID)
	for i, pid := range projectIDs {
		placeholders[i] = "?"
		args = append(args, pid)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT * FROM phg_raid_items WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)`,
		args...)
	if err != nil {
		return summary, byProj
	}
	defer func() { _ = rows.Close() }()

	cols, err := rows.Columns()
	if err != nil || len(cols) == 0 {
		return summary, byProj
	}
	summary.Available = true

	colIdx := make(map[string]int, len(cols))
	for i, c := range cols {
		colIdx[strings.ToLower(c)] = i
	}
	pickStr := func(vals []sql.NullString, names ...string) string {
		for _, n := range names {
			if idx, ok := colIdx[n]; ok && vals[idx].Valid && strings.TrimSpace(vals[idx].String) != "" {
				return strings.TrimSpace(vals[idx].String)
			}
		}
		return ""
	}

	rawVals := make([]sql.NullString, len(cols))
	scanPtrs := make([]any, len(cols))
	for i := range rawVals {
		scanPtrs[i] = &rawVals[i]
	}

	levelRank := func(lvl string) int {
		switch strings.ToLower(lvl) {
		case "critical", "urgent", "extreme", "p0":
			return 4
		case "high", "p1":
			return 3
		case "medium", "moderate", "p2":
			return 2
		default:
			return 1
		}
	}
	normLevel := func(lvl string) string {
		switch strings.ToLower(lvl) {
		case "critical", "urgent", "extreme", "p0":
			return "critical"
		case "high", "p1":
			return "high"
		case "medium", "moderate", "p2":
			return "medium"
		default:
			return "low"
		}
	}
	normType := func(t string) string {
		switch strings.ToLower(t) {
		case "risk", "issue", "assumption", "decision":
			return strings.ToLower(t)
		default:
			return "risk"
		}
	}
	isClosedStatus := func(st string) bool {
		l := strings.ToLower(st)
		return l == "closed" || l == "resolved" || l == "mitigated_closed" || l == "cancelled"
	}

	var openAll []RaidBriefDTO
	for rows.Next() {
		for i := range rawVals {
			rawVals[i] = sql.NullString{}
		}
		if err := rows.Scan(scanPtrs...); err != nil {
			continue
		}
		pid := pickStr(rawVals, "project_id")
		item := RaidBriefDTO{
			ID:     pickStr(rawVals, "id"),
			Type:   normType(pickStr(rawVals, "item_type", "kind", "raid_type", "type")),
			Title:  pickStr(rawVals, "title", "name"),
			Level:  normLevel(pickStr(rawVals, "level", "severity", "rating", "priority")),
			Status: pickStr(rawVals, "status"),
		}
		summary.Total++
		summary.ByType[item.Type]++
		summary.ByLevel[item.Level]++
		if isClosedStatus(item.Status) {
			summary.ClosedCount++
		} else {
			summary.OpenCount++
			openAll = append(openAll, item)
			if pid != "" {
				byProj[pid] = append(byProj[pid], item)
			}
		}
	}

	sort.Slice(openAll, func(i, j int) bool {
		if ri, rj := levelRank(openAll[i].Level), levelRank(openAll[j].Level); ri != rj {
			return ri > rj
		}
		return openAll[i].ID < openAll[j].ID
	})
	if len(openAll) > 8 {
		summary.TopItems = openAll[:8]
	} else {
		summary.TopItems = openAll
	}
	for pid, items := range byProj {
		sort.Slice(items, func(i, j int) bool {
			return levelRank(items[i].Level) > levelRank(items[j].Level)
		})
		byProj[pid] = items
	}
	return summary, byProj
}

// computeTaskPlannedHoursTenths calculates planned effort in tenths of an hour (D09 §2.1 & §7 #2):
// uses explicit override when present; otherwise 1 half-day = 4h (40 tenths) * allocationPct / 100.
func computeTaskPlannedHoursTenths(durationHalfDays, allocationPct int, overrideTenths *int) int64 {
	if overrideTenths != nil {
		if *overrideTenths < 0 {
			return 0
		}
		return int64(*overrideTenths)
	}
	if durationHalfDays <= 0 {
		return 0
	}
	alloc := allocationPct
	if alloc <= 0 {
		alloc = 100
	}
	return int64(math.Round(float64(durationHalfDays) * 40.0 * float64(alloc) / 100.0))
}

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
