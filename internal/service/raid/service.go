package raid

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// ProjectAuthorizer optionally delegates project RBAC to auth.Service (respecting project-level permissions).
type ProjectAuthorizer interface {
	AuthorizeProjectAccess(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (workspaceID string, role string, err error)
}

// RoomBroadcastNotifier notifies collaborative WebSocket rooms when a project rev changes.
type RoomBroadcastNotifier interface {
	BroadcastExternalMutation(tenantID, projectID, causeOp string, newRev int64)
}

// Config wires dependencies into the RAID service.
type Config struct {
	DB           *db.DBBundle
	ProjectSvc   project.Service
	Auth         ProjectAuthorizer
	RoomNotifier RoomBroadcastNotifier
	Events       *events.Bus
	Audit        ext.AuditLogger
	NowFunc      func() int64
}

// Service implements project-scoped RAID register CRUD, 5x5 matrix, and 1-click workflows (D09 §4.8).
type Service struct {
	db           *db.DBBundle
	prjSvc       project.Service
	auth         ProjectAuthorizer
	roomNotifier RoomBroadcastNotifier
	events       *events.Bus
	audit        ext.AuditLogger
	nowFunc      func() int64
}

// NewService constructs a RAID Service with safe defaults for optional seams.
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
		auth:         cfg.Auth,
		roomNotifier: cfg.RoomNotifier,
		events:       cfg.Events,
		audit:        al,
		nowFunc:      nf,
	}
}

func (s *Service) nowMs() int64 {
	return s.nowFunc()
}

func roleAllowsRAIDScope(role, scope string) bool {
	switch scope {
	case "project:read", "task:read":
		return role == "viewer" || role == "commenter" || role == "member" || role == "editor" || role == "admin" || role == "owner" || role == "manager"
	case "task:write", "project:write":
		return role == "member" || role == "editor" || role == "admin" || role == "owner" || role == "manager"
	default:
		return false
	}
}

// authorizeProject verifies tenant-scoped project access via injected auth.Service or direct DB fallback.
func (s *Service) authorizeProject(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string, requireWritable bool) (workspaceID string, projectStatus string, err error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return "", "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return "", "", errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_PROJECT_ID", "缺少项目标识")
	}

	if s.auth != nil {
		wsID, _, aErr := s.auth.AuthorizeProjectAccess(ctx, rc, pid, requiredScope)
		if aErr != nil {
			return "", "", aErr
		}
		workspaceID = wsID
	}

	var dbWSID, status string
	qErr := s.db.QueryRowContext(ctx, `
		SELECT workspace_id, status
		FROM phg_projects
		WHERE tenant_id = ? AND id = ?`,
		rc.TenantID, pid).Scan(&dbWSID, &status)
	if errors.Is(qErr, db.ErrNoRows) {
		return "", "", errs.New(project.CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
	}
	if qErr != nil {
		return "", "", qErr
	}
	if workspaceID == "" {
		workspaceID = dbWSID
	}

	if s.auth == nil {
		if rc.IsKeyOrAgent() {
			if rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
				return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间访问")
			}
			if !rc.IsProjectAllowed(pid) {
				return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_KEY_WHITELIST", "目标项目不在 API 密钥允许范围内")
			}
			if requiredScope != "" && !rc.HasScope(requiredScope) {
				return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: "+requiredScope)
			}
		}
		if rc.PrincipalType != reqctx.PrincipalSystem {
			var role string
			mErr := s.db.QueryRowContext(ctx, `
				SELECT role FROM phg_workspace_members
				WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
				rc.TenantID, workspaceID, rc.ActorID).Scan(&role)
			if errors.Is(mErr, db.ErrNoRows) {
				return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ACTOR_NOT_WORKSPACE_MEMBER", "无权访问该项目所属工作空间")
			}
			if mErr != nil {
				return "", "", mErr
			}
			if requiredScope != "" && !roleAllowsRAIDScope(role, requiredScope) {
				return "", "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前角色无权执行此操作")
			}
		}
	}

	if requireWritable && (status == project.ProjectArchived || status == project.ProjectCompleted) {
		if status == project.ProjectCompleted {
			return "", "", errs.New(project.CodeArchivedReadonly, http.StatusConflict, "PROJECT_COMPLETED", "已结项项目不可修改风险与问题台账")
		}
		return "", "", errs.New(project.CodeArchivedReadonly, http.StatusConflict, "PROJECT_ARCHIVED", "已归档项目不可修改风险与问题台账")
	}
	return workspaceID, status, nil
}

func validateDueDate(raw string) (string, error) {
	d := strings.TrimSpace(raw)
	if d == "" {
		return "", nil
	}
	if !isoDateRegex.MatchString(d) {
		return "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DUE_DATE", "到期日期须为 YYYY-MM-DD 格式")
	}
	if _, err := time.Parse("2006-01-02", d); err != nil {
		return "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DUE_DATE", "到期日期无效")
	}
	return d, nil
}

func validateTextLen(raw, fieldLabel string, minRunes, maxRunes int) (string, error) {
	clean := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(clean)
	if n < minRunes || n > maxRunes {
		return "", errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TEXT_LENGTH",
			fmt.Sprintf("%s长度须在 %d..%d 个字符之间", fieldLabel, minRunes, maxRunes))
	}
	return clean, nil
}

func (s *Service) validateRefsInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, projectID, ownerID, linkedTaskID, linkedMilestoneID string) error {
	if ownerID != "" {
		var cnt int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(1)
			FROM phg_workspace_members wm
			JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
			WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND wm.user_id = ? AND u.status = 'active'`,
			tenantID, workspaceID, ownerID).Scan(&cnt); err != nil {
			return err
		}
		if cnt == 0 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_OWNER", "指定的责任人不是当前工作空间的活跃成员")
		}
	}
	if linkedTaskID != "" {
		var cnt int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(1) FROM phg_tasks
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			tenantID, projectID, linkedTaskID).Scan(&cnt); err != nil {
			return err
		}
		if cnt == 0 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_LINKED_TASK", "关联任务不存在或不属于当前项目")
		}
	}
	if linkedMilestoneID != "" {
		var cnt int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(1) FROM phg_milestones
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			tenantID, projectID, linkedMilestoneID).Scan(&cnt); err != nil {
			return err
		}
		if cnt == 0 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_LINKED_MILESTONE", "关联里程碑不存在或不属于当前项目")
		}
	}
	return nil
}

const selectRAIDColumns = `
	SELECT r.id, r.tenant_id, r.workspace_id, r.project_id, r.item_type,
	       r.title, r.description, r.probability, r.impact, r.level,
	       r.owner_id, COALESCE(ou.display_name, ''), COALESCE(ou.avatar_color, ''),
	       r.mitigation, r.trigger_condition, r.status, r.due_date,
	       r.linked_task_id, COALESCE(t.title, ''),
	       r.linked_milestone_id, COALESCE(m.name, ''),
	       r.source_rule_code, r.created_by, COALESCE(cu.display_name, ''),
	       r.created_at_ms, r.updated_at_ms
	FROM phg_raid_items r
	LEFT JOIN phg_users ou ON ou.id = r.owner_id AND ou.tenant_id = r.tenant_id
	LEFT JOIN phg_users cu ON cu.id = r.created_by AND cu.tenant_id = r.tenant_id
	LEFT JOIN phg_tasks t ON t.id = r.linked_task_id AND t.tenant_id = r.tenant_id
	LEFT JOIN phg_milestones m ON m.id = r.linked_milestone_id AND m.tenant_id = r.tenant_id`

type rowScanner interface {
	Scan(dest ...any) error
}

const (
	escalatedPrefix = "escalated:"
	escalatedSrcSep = "|src:"
)

func encodeEscalatedSourceCode(riskID, origRuleCode string) string {
	base := escalatedPrefix + strings.TrimSpace(riskID)
	orig := strings.TrimSpace(origRuleCode)
	if orig == "" {
		if len(base) > 64 {
			return base[:64]
		}
		return base
	}
	full := base + escalatedSrcSep + orig
	if len(full) > 64 {
		return full[:64]
	}
	return full
}

func parseEscalatedFromRiskID(sourceRuleCode string) string {
	if !strings.HasPrefix(sourceRuleCode, escalatedPrefix) {
		return ""
	}
	rest := sourceRuleCode[len(escalatedPrefix):]
	if idx := strings.Index(rest, escalatedSrcSep); idx >= 0 {
		rest = rest[:idx]
	}
	return strings.TrimSpace(rest)
}

func scanRAIDItem(sc rowScanner) (ItemDTO, error) {
	var it ItemDTO
	err := sc.Scan(
		&it.ID, &it.TenantID, &it.WorkspaceID, &it.ProjectID, &it.ItemType,
		&it.Title, &it.Description, &it.Probability, &it.Impact, &it.Level,
		&it.OwnerID, &it.OwnerName, &it.OwnerAvatarColor,
		&it.Mitigation, &it.TriggerCondition, &it.Status, &it.DueDate,
		&it.LinkedTaskID, &it.LinkedTaskTitle,
		&it.LinkedMilestoneID, &it.LinkedMilestoneName,
		&it.SourceRuleCode, &it.CreatedBy, &it.CreatedByName,
		&it.CreatedAtMs, &it.UpdatedAtMs,
	)
	if err != nil {
		return ItemDTO{}, err
	}
	it.Score = it.Probability * it.Impact
	it.EscalatedFromRiskID = parseEscalatedFromRiskID(it.SourceRuleCode)
	return it, nil
}

// hydrateEscalatedIssueLinks populates EscalatedIssueID for any risks in items with a single
// project-scoped lookup (zero N+1, zero nested cursors).
func (s *Service) hydrateEscalatedIssueLinks(ctx context.Context, q db.Tx, tenantID, projectID string, items []ItemDTO) error {
	hasRisk := false
	for i := range items {
		if items[i].ItemType == TypeRisk {
			hasRisk = true
			break
		}
	}
	if !hasRisk {
		return nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT id, source_rule_code
		FROM phg_raid_items
		WHERE tenant_id = ? AND project_id = ? AND source_rule_code LIKE 'escalated:%'
		ORDER BY created_at_ms DESC, id DESC`,
		tenantID, projectID)
	if err != nil {
		return err
	}
	riskToIssue := make(map[string]string)
	for rows.Next() {
		var issueID, src string
		if err := rows.Scan(&issueID, &src); err != nil {
			_ = rows.Close()
			return err
		}
		if riskID := parseEscalatedFromRiskID(src); riskID != "" {
			if _, exists := riskToIssue[riskID]; !exists {
				riskToIssue[riskID] = issueID
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for i := range items {
		if items[i].ItemType == TypeRisk {
			if issueID, ok := riskToIssue[items[i].ID]; ok {
				items[i].EscalatedIssueID = issueID
			}
		}
	}
	return nil
}

func (s *Service) loadItemInTx(ctx context.Context, tx db.Tx, tenantID, projectID, raidID string) (ItemDTO, error) {
	row := tx.QueryRowContext(ctx, selectRAIDColumns+` WHERE r.tenant_id = ? AND r.project_id = ? AND r.id = ?`, tenantID, projectID, raidID)
	it, err := scanRAIDItem(row)
	if errors.Is(err, db.ErrNoRows) {
		return ItemDTO{}, errs.New(CodeNotFound, http.StatusNotFound, "RAID_ITEM_NOT_FOUND", "风险/问题条目不存在")
	}
	return it, err
}

func toEventPayload(it ItemDTO) events.RAIDEventPayload {
	return events.RAIDEventPayload{
		RAIDID:            it.ID,
		Kind:              it.ItemType,
		ItemType:          it.ItemType,
		Title:             it.Title,
		Level:             it.Level,
		Probability:       it.Probability,
		Impact:            it.Impact,
		Status:            it.Status,
		OwnerID:           it.OwnerID,
		LinkedTaskID:      it.LinkedTaskID,
		LinkedMilestoneID: it.LinkedMilestoneID,
		SourceRuleCode:    it.SourceRuleCode,
	}
}

// ============================================================================
// CRUD
// ============================================================================

// List returns project RAID items matching the optional filter, ordered by severity score DESC then updated_at_ms DESC.
func (s *Service) List(ctx context.Context, rc reqctx.RequestContext, projectID string, filter ListFilter) ([]ItemDTO, error) {
	if _, _, err := s.authorizeProject(ctx, rc, projectID, "project:read", false); err != nil {
		return nil, err
	}

	query := selectRAIDColumns + ` WHERE r.tenant_id = ? AND r.project_id = ?`
	args := []any{rc.TenantID, projectID}

	if t := strings.TrimSpace(filter.ItemType); t != "" {
		if !IsValidType(t) {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ITEM_TYPE", "条目类型仅支持 risk、issue、assumption 或 decision")
		}
		query += ` AND r.item_type = ?`
		args = append(args, t)
	}
	if st := strings.TrimSpace(filter.Status); st != "" {
		if !IsValidStatus(st) {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_STATUS", "无效的条目状态")
		}
		query += ` AND r.status = ?`
		args = append(args, st)
	}
	if lv := strings.TrimSpace(filter.Level); lv != "" {
		if !IsValidLevel(lv) {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_LEVEL", "无效的等级筛选")
		}
		query += ` AND r.level = ?`
		args = append(args, lv)
	}
	if oid := strings.TrimSpace(filter.OwnerID); oid != "" {
		query += ` AND r.owner_id = ?`
		args = append(args, oid)
	}
	query += ` ORDER BY (r.probability * r.impact) DESC, r.updated_at_ms DESC, r.id DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	search := strings.ToLower(strings.TrimSpace(filter.Query))
	items := make([]ItemDTO, 0)
	for rows.Next() {
		it, err := scanRAIDItem(rows)
		if err != nil {
			return nil, err
		}
		if search != "" {
			if !strings.Contains(strings.ToLower(it.Title), search) &&
				!strings.Contains(strings.ToLower(it.Description), search) &&
				!strings.Contains(strings.ToLower(it.Mitigation), search) {
				continue
			}
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	if err := s.hydrateEscalatedIssueLinks(ctx, s.db, rc.TenantID, projectID, items); err != nil {
		return nil, err
	}
	return items, nil
}

// Get retrieves a single RAID item by ID within the project.
func (s *Service) Get(ctx context.Context, rc reqctx.RequestContext, projectID, raidID string) (*ItemDTO, error) {
	if _, _, err := s.authorizeProject(ctx, rc, projectID, "project:read", false); err != nil {
		return nil, err
	}
	row := s.db.QueryRowContext(ctx, selectRAIDColumns+` WHERE r.tenant_id = ? AND r.project_id = ? AND r.id = ?`, rc.TenantID, projectID, strings.TrimSpace(raidID))
	it, err := scanRAIDItem(row)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "RAID_ITEM_NOT_FOUND", "风险/问题条目不存在")
	}
	if err != nil {
		return nil, err
	}
	slice := []ItemDTO{it}
	if err := s.hydrateEscalatedIssueLinks(ctx, s.db, rc.TenantID, projectID, slice); err != nil {
		return nil, err
	}
	return &slice[0], nil
}

// Create inserts a new RAID item, computes its level, writes audit log, and publishes raid.created.
func (s *Service) Create(ctx context.Context, rc reqctx.RequestContext, cmd CreateCmd) (*ItemDTO, error) {
	wsID, _, err := s.authorizeProject(ctx, rc, cmd.ProjectID, "task:write", true)
	if err != nil {
		return nil, err
	}

	itemType := strings.TrimSpace(cmd.ItemType)
	if itemType == "" {
		itemType = TypeRisk
	}
	if !IsValidType(itemType) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ITEM_TYPE", "条目类型仅支持 risk、issue、assumption 或 decision")
	}
	title, err := validateTextLen(cmd.Title, "标题", 1, MaxTitleRunes)
	if err != nil {
		return nil, err
	}
	desc, err := validateTextLen(cmd.Description, "详细描述", 0, MaxDescriptionRunes)
	if err != nil {
		return nil, err
	}
	mitigation, err := validateTextLen(cmd.Mitigation, "应对措施", 0, MaxMitigationRunes)
	if err != nil {
		return nil, err
	}
	trigger, err := validateTextLen(cmd.TriggerCondition, "触发条件", 0, MaxTriggerRunes)
	if err != nil {
		return nil, err
	}

	prob := cmd.Probability
	if prob == 0 {
		prob = 3
	}
	impact := cmd.Impact
	if impact == 0 {
		impact = 3
	}
	if prob < 1 || prob > 5 || impact < 1 || impact > 5 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MATRIX_SCORE", "概率与影响程度均须在 1..5 之间")
	}
	_, level := ComputeLevel(prob, impact)

	status := strings.TrimSpace(cmd.Status)
	if status == "" {
		status = StatusIdentified
	}
	if !IsValidStatus(status) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_STATUS", "条目状态无效")
	}
	if status == StatusEscalatedToIssue {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "USE_ESCALATE_ENDPOINT", "请使用「升级为问题」按钮执行升级流转")
	}
	dueDate, err := validateDueDate(cmd.DueDate)
	if err != nil {
		return nil, err
	}

	ownerID := strings.TrimSpace(cmd.OwnerID)
	linkedTaskID := strings.TrimSpace(cmd.LinkedTaskID)
	linkedMlsID := strings.TrimSpace(cmd.LinkedMilestoneID)
	sourceRuleCode := strings.TrimSpace(cmd.SourceRuleCode)
	if len(sourceRuleCode) > 64 {
		sourceRuleCode = sourceRuleCode[:64]
	}

	var created ItemDTO
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.validateRefsInTx(txCtx, tx, rc.TenantID, wsID, cmd.ProjectID, ownerID, linkedTaskID, linkedMlsID); err != nil {
			return err
		}
		raidID := newID(prefixRAID)
		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_raid_items (
				id, tenant_id, workspace_id, project_id, item_type,
				title, description, probability, impact, level,
				owner_id, mitigation, trigger_condition, status, due_date,
				linked_task_id, linked_milestone_id, source_rule_code,
				created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			raidID, rc.TenantID, wsID, cmd.ProjectID, itemType,
			title, desc, prob, impact, level,
			ownerID, mitigation, trigger, status, dueDate,
			linkedTaskID, linkedMlsID, sourceRuleCode,
			rc.ActorID, now, now,
		); err != nil {
			return err
		}

		loaded, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, raidID)
		if err != nil {
			return err
		}
		created = loaded

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "raid.create",
			RiskLevel:     "L1",
			TargetType:    events.TargetRAID,
			TargetID:      raidID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":      cmd.ProjectID,
				"itemType":       itemType,
				"title":          title,
				"level":          level,
				"probability":    prob,
				"impact":         impact,
				"sourceRuleCode": sourceRuleCode,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.RAIDCreated,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     cmd.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetRAID,
			TargetID:      raidID,
			Payload:       toEventPayload(created),
			AtMs:          now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// Update modifies fields on an existing RAID item, recomputes level when probability/impact changes,
// records audit trail, and publishes raid.updated with before/after Changes.
func (s *Service) Update(ctx context.Context, rc reqctx.RequestContext, cmd UpdateCmd) (*ItemDTO, error) {
	wsID, _, err := s.authorizeProject(ctx, rc, cmd.ProjectID, "task:write", true)
	if err != nil {
		return nil, err
	}
	raidID := strings.TrimSpace(cmd.RAIDID)
	if raidID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_RAID_ID", "缺少条目 ID")
	}

	var updated ItemDTO
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		cur, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, raidID)
		if err != nil {
			return err
		}
		next := cur
		changes := make(map[string]events.Change)

		if cmd.ItemType != nil {
			v := strings.TrimSpace(*cmd.ItemType)
			if !IsValidType(v) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ITEM_TYPE", "条目类型仅支持 risk、issue、assumption 或 decision")
			}
			if v != cur.ItemType {
				changes["itemType"] = events.Change{Before: cur.ItemType, After: v}
				next.ItemType = v
			}
		}
		if cmd.Title != nil {
			v, err := validateTextLen(*cmd.Title, "标题", 1, MaxTitleRunes)
			if err != nil {
				return err
			}
			if v != cur.Title {
				changes["title"] = events.Change{Before: cur.Title, After: v}
				next.Title = v
			}
		}
		if cmd.Description != nil {
			v, err := validateTextLen(*cmd.Description, "详细描述", 0, MaxDescriptionRunes)
			if err != nil {
				return err
			}
			if v != cur.Description {
				changes["description"] = events.Change{Before: cur.Description, After: v}
				next.Description = v
			}
		}
		if cmd.Probability != nil {
			if *cmd.Probability < 1 || *cmd.Probability > 5 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MATRIX_SCORE", "概率须在 1..5 之间")
			}
			if *cmd.Probability != cur.Probability {
				changes["probability"] = events.Change{Before: cur.Probability, After: *cmd.Probability}
				next.Probability = *cmd.Probability
			}
		}
		if cmd.Impact != nil {
			if *cmd.Impact < 1 || *cmd.Impact > 5 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MATRIX_SCORE", "影响程度须在 1..5 之间")
			}
			if *cmd.Impact != cur.Impact {
				changes["impact"] = events.Change{Before: cur.Impact, After: *cmd.Impact}
				next.Impact = *cmd.Impact
			}
		}
		if cmd.OwnerID != nil {
			v := strings.TrimSpace(*cmd.OwnerID)
			if v != cur.OwnerID {
				changes["ownerId"] = events.Change{Before: cur.OwnerID, After: v}
				next.OwnerID = v
			}
		}
		if cmd.Mitigation != nil {
			v, err := validateTextLen(*cmd.Mitigation, "应对措施", 0, MaxMitigationRunes)
			if err != nil {
				return err
			}
			if v != cur.Mitigation {
				changes["mitigation"] = events.Change{Before: cur.Mitigation, After: v}
				next.Mitigation = v
			}
		}
		if cmd.TriggerCondition != nil {
			v, err := validateTextLen(*cmd.TriggerCondition, "触发条件", 0, MaxTriggerRunes)
			if err != nil {
				return err
			}
			if v != cur.TriggerCondition {
				changes["triggerCondition"] = events.Change{Before: cur.TriggerCondition, After: v}
				next.TriggerCondition = v
			}
		}
		if cmd.Status != nil {
			v := strings.TrimSpace(*cmd.Status)
			if !IsValidStatus(v) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_STATUS", "条目状态无效")
			}
			if v == StatusEscalatedToIssue && cur.Status != StatusEscalatedToIssue {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "USE_ESCALATE_ENDPOINT", "请使用「升级为问题」按钮执行升级流转")
			}
			if v != cur.Status {
				changes["status"] = events.Change{Before: cur.Status, After: v}
				next.Status = v
			}
		}
		if cmd.DueDate != nil {
			v, err := validateDueDate(*cmd.DueDate)
			if err != nil {
				return err
			}
			if v != cur.DueDate {
				changes["dueDate"] = events.Change{Before: cur.DueDate, After: v}
				next.DueDate = v
			}
		}
		if cmd.LinkedTaskID != nil {
			v := strings.TrimSpace(*cmd.LinkedTaskID)
			if v != cur.LinkedTaskID {
				changes["linkedTaskId"] = events.Change{Before: cur.LinkedTaskID, After: v}
				next.LinkedTaskID = v
			}
		}
		if cmd.LinkedMilestoneID != nil {
			v := strings.TrimSpace(*cmd.LinkedMilestoneID)
			if v != cur.LinkedMilestoneID {
				changes["linkedMilestoneId"] = events.Change{Before: cur.LinkedMilestoneID, After: v}
				next.LinkedMilestoneID = v
			}
		}

		_, nextLevel := ComputeLevel(next.Probability, next.Impact)
		if nextLevel != cur.Level {
			changes["level"] = events.Change{Before: cur.Level, After: nextLevel}
			next.Level = nextLevel
		}

		if err := s.validateRefsInTx(txCtx, tx, rc.TenantID, wsID, cmd.ProjectID, next.OwnerID, next.LinkedTaskID, next.LinkedMilestoneID); err != nil {
			return err
		}

		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_raid_items
			SET item_type = ?, title = ?, description = ?, probability = ?, impact = ?, level = ?,
			    owner_id = ?, mitigation = ?, trigger_condition = ?, status = ?, due_date = ?,
			    linked_task_id = ?, linked_milestone_id = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			next.ItemType, next.Title, next.Description, next.Probability, next.Impact, next.Level,
			next.OwnerID, next.Mitigation, next.TriggerCondition, next.Status, next.DueDate,
			next.LinkedTaskID, next.LinkedMilestoneID, now,
			rc.TenantID, cmd.ProjectID, raidID,
		); err != nil {
			return err
		}

		loaded, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, raidID)
		if err != nil {
			return err
		}
		updated = loaded

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "raid.update",
			RiskLevel:     "L1",
			TargetType:    events.TargetRAID,
			TargetID:      raidID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId": cmd.ProjectID,
				"changes":   changes,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.RAIDUpdated,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     cmd.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetRAID,
			TargetID:      raidID,
			Changes:       changes,
			Payload:       toEventPayload(updated),
			AtMs:          now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// Delete removes a RAID item from the project and logs the deletion in phg_audit_logs.
func (s *Service) Delete(ctx context.Context, rc reqctx.RequestContext, projectID, raidID string) error {
	if _, _, err := s.authorizeProject(ctx, rc, projectID, "task:write", true); err != nil {
		return err
	}
	rid := strings.TrimSpace(raidID)
	if rid == "" {
		return errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_RAID_ID", "缺少条目 ID")
	}

	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		cur, err := s.loadItemInTx(txCtx, tx, rc.TenantID, projectID, rid)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_raid_items WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, projectID, rid); err != nil {
			return err
		}
		now := s.nowMs()
		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "raid.delete",
			RiskLevel:     "L1",
			TargetType:    events.TargetRAID,
			TargetID:      rid,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId": projectID,
				"itemType":  cur.ItemType,
				"title":     cur.Title,
			},
			CreatedAtMs: now,
		})
		return err
	})
}

// ============================================================================
// 5x5 Matrix & Top Risks
// ============================================================================

// MatrixSummary computes the 5x5 probability x impact grid, aggregate counters, and Top Risks.
func (s *Service) MatrixSummary(ctx context.Context, rc reqctx.RequestContext, projectID string, opts MatrixOpts) (*MatrixSummaryDTO, error) {
	if _, _, err := s.authorizeProject(ctx, rc, projectID, "project:read", false); err != nil {
		return nil, err
	}
	filterType := strings.TrimSpace(opts.ItemType)
	if filterType != "" && !IsValidType(filterType) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ITEM_TYPE", "条目类型仅支持 risk、issue、assumption 或 decision")
	}
	topLimit := opts.TopRiskLimit
	if topLimit <= 0 {
		topLimit = 5
	}

	rows, err := s.db.QueryContext(ctx, selectRAIDColumns+`
		WHERE r.tenant_id = ? AND r.project_id = ?
		ORDER BY (r.probability * r.impact) DESC, r.updated_at_ms DESC, r.id DESC`,
		rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	byType := map[string]int{TypeRisk: 0, TypeIssue: 0, TypeAssumption: 0, TypeDecision: 0}
	byLevel := map[string]int{LevelLow: 0, LevelMedium: 0, LevelHigh: 0, LevelCritical: 0}
	byStatus := map[string]int{StatusIdentified: 0, StatusMitigating: 0, StatusClosed: 0, StatusEscalatedToIssue: 0}

	cells := make([]MatrixCell, 0, 25)
	cellIdx := make(map[[2]int]int, 25)
	for p := 1; p <= 5; p++ {
		for im := 1; im <= 5; im++ {
			sc, lv := ComputeLevel(p, im)
			cellIdx[[2]int{p, im}] = len(cells)
			cells = append(cells, MatrixCell{
				Probability: p,
				Impact:      im,
				Score:       sc,
				Level:       lv,
				Count:       0,
				ItemIDs:     []string{},
			})
		}
	}

	var all []ItemDTO
	openCount := 0
	for rows.Next() {
		it, err := scanRAIDItem(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, it)
		byType[it.ItemType]++
		byLevel[it.Level]++
		byStatus[it.Status]++
		isOpen := it.Status != StatusClosed && it.Status != StatusEscalatedToIssue
		if isOpen {
			openCount++
		}
		if filterType != "" && it.ItemType != filterType {
			continue
		}
		if !opts.IncludeClosed && !isOpen {
			continue
		}
		if idx, ok := cellIdx[[2]int{it.Probability, it.Impact}]; ok {
			cells[idx].Count++
			cells[idx].ItemIDs = append(cells[idx].ItemIDs, it.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	topRisks := extractTopRisks(all, topLimit)
	return &MatrixSummaryDTO{
		ProjectID:  projectID,
		TotalCount: len(all),
		OpenCount:  openCount,
		ByType:     byType,
		ByLevel:    byLevel,
		ByStatus:   byStatus,
		Cells:      cells,
		TopRisks:   topRisks,
	}, nil
}

// TopRisks returns the highest-exposure open risks in a project (for weekly reports and portals).
func (s *Service) TopRisks(ctx context.Context, rc reqctx.RequestContext, projectID string, limit int) ([]ItemDTO, error) {
	if _, _, err := s.authorizeProject(ctx, rc, projectID, "project:read", false); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 5
	}
	items, err := s.List(ctx, rc, projectID, ListFilter{ItemType: TypeRisk})
	if err != nil {
		return nil, err
	}
	return extractTopRisks(items, limit), nil
}

func extractTopRisks(items []ItemDTO, limit int) []ItemDTO {
	out := make([]ItemDTO, 0, limit)
	for _, it := range items {
		if it.ItemType != TypeRisk {
			continue
		}
		if it.Status == StatusClosed || it.Status == StatusEscalatedToIssue {
			continue
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].UpdatedAtMs != out[j].UpdatedAtMs {
			return out[i].UpdatedAtMs > out[j].UpdatedAtMs
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ============================================================================
// 1-Click Workflows (D09 §4.8)
// ============================================================================

// EscalateRiskToIssue marks an active risk as `escalated_to_issue` and atomically creates a linked
// `issue` preserving description, owner, mitigation, trigger condition, due date, and linked entities.
func (s *Service) EscalateRiskToIssue(ctx context.Context, rc reqctx.RequestContext, projectID, riskID string) (*EscalateResult, error) {
	wsID, _, err := s.authorizeProject(ctx, rc, projectID, "task:write", true)
	if err != nil {
		return nil, err
	}
	rid := strings.TrimSpace(riskID)
	if rid == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_RAID_ID", "缺少风险条目 ID")
	}

	var result EscalateResult
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		risk, err := s.loadItemInTx(txCtx, tx, rc.TenantID, projectID, rid)
		if err != nil {
			return err
		}
		if risk.ItemType != TypeRisk {
			return errs.New(CodeConflict, http.StatusConflict, "ONLY_RISK_CAN_ESCALATE", "仅「风险」条目支持一键转为问题")
		}
		if risk.Status == StatusEscalatedToIssue {
			return errs.New(CodeConflict, http.StatusConflict, "RISK_ALREADY_ESCALATED", "该风险已转为问题，无需重复操作")
		}
		if risk.Status == StatusClosed {
			return errs.New(CodeConflict, http.StatusConflict, "RISK_ALREADY_CLOSED", "已关闭的风险不能直接转为问题")
		}

		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_raid_items
			SET status = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			StatusEscalatedToIssue, now, rc.TenantID, projectID, rid,
		); err != nil {
			return err
		}

		issueID := newID(prefixRAID)
		issueTitle := risk.Title
		if !strings.HasPrefix(issueTitle, "[问题]") && !strings.HasPrefix(issueTitle, "【问题】") {
			issueTitle = "【风险已发生】" + issueTitle
		}
		if utf8.RuneCountInString(issueTitle) > MaxTitleRunes {
			runes := []rune(issueTitle)
			issueTitle = string(runes[:MaxTitleRunes])
		}
		issueDesc := risk.Description
		originLine := fmt.Sprintf("由风险条目 %s 升级转化。", risk.ID)
		if issueDesc == "" {
			issueDesc = originLine
		} else {
			issueDesc = issueDesc + "\n\n" + originLine
		}
		if utf8.RuneCountInString(issueDesc) > MaxDescriptionRunes {
			runes := []rune(issueDesc)
			issueDesc = string(runes[:MaxDescriptionRunes])
		}

		// Once materialized as an issue, occurrence probability is 5 (certain) while preserving impact.
		issueProb := 5
		_, issueLevel := ComputeLevel(issueProb, risk.Impact)
		sourceCode := encodeEscalatedSourceCode(risk.ID, risk.SourceRuleCode)

		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_raid_items (
				id, tenant_id, workspace_id, project_id, item_type,
				title, description, probability, impact, level,
				owner_id, mitigation, trigger_condition, status, due_date,
				linked_task_id, linked_milestone_id, source_rule_code,
				created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			issueID, rc.TenantID, wsID, projectID, TypeIssue,
			issueTitle, issueDesc, issueProb, risk.Impact, issueLevel,
			risk.OwnerID, risk.Mitigation, risk.TriggerCondition, StatusMitigating, risk.DueDate,
			risk.LinkedTaskID, risk.LinkedMilestoneID, sourceCode,
			rc.ActorID, now, now,
		); err != nil {
			return err
		}

		updatedRisk, err := s.loadItemInTx(txCtx, tx, rc.TenantID, projectID, rid)
		if err != nil {
			return err
		}
		createdIssue, err := s.loadItemInTx(txCtx, tx, rc.TenantID, projectID, issueID)
		if err != nil {
			return err
		}
		updatedRisk.EscalatedIssueID = createdIssue.ID
		result = EscalateResult{Risk: updatedRisk, Issue: createdIssue}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "raid.escalate_to_issue",
			RiskLevel:     "L1",
			TargetType:    events.TargetRAID,
			TargetID:      rid,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId": projectID,
				"riskId":    rid,
				"issueId":   issueID,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.RAIDUpdated,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     projectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetRAID,
			TargetID:      rid,
			Changes: map[string]events.Change{
				"status": {Before: risk.Status, After: StatusEscalatedToIssue},
			},
			Payload: toEventPayload(updatedRisk),
			AtMs:    now,
		})
		s.events.Publish(txCtx, events.Event{
			Type:          events.RAIDCreated,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     projectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetRAID,
			TargetID:      issueID,
			Payload:       toEventPayload(createdIssue),
			AtMs:          now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// RevertEscalate reverts an escalated risk back to mitigating and either deletes or closes its linked issue.
func (s *Service) RevertEscalate(ctx context.Context, rc reqctx.RequestContext, cmd RevertEscalateCmd) (*RevertEscalateResult, error) {
	wsID, _, err := s.authorizeProject(ctx, rc, cmd.ProjectID, "task:write", true)
	if err != nil {
		return nil, err
	}
	rid := strings.TrimSpace(cmd.RAIDID)
	if rid == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_RAID_ID", "缺少风险条目 ID")
	}

	var result RevertEscalateResult
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		risk, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, rid)
		if err != nil {
			return err
		}
		if risk.ItemType != TypeRisk {
			return errs.New(CodeConflict, http.StatusConflict, "ONLY_RISK_CAN_REVERT_ESCALATE", "仅「风险」条目支持撤销升级")
		}
		if risk.Status != StatusEscalatedToIssue {
			return errs.New(CodeConflict, http.StatusConflict, "RISK_NOT_ESCALATED", "仅已升级为问题的风险支持撤销升级")
		}

		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_raid_items
			SET status = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			StatusMitigating, now, rc.TenantID, cmd.ProjectID, rid,
		); err != nil {
			return err
		}

		exactSrc := escalatedPrefix + risk.ID
		prefixedSrc := escalatedPrefix + risk.ID + escalatedSrcSep + "%"
		var linkedIssueID string
		qErr := tx.QueryRowContext(txCtx, `
			SELECT id FROM phg_raid_items
			WHERE tenant_id = ? AND project_id = ?
			  AND (source_rule_code = ? OR source_rule_code LIKE ?)
			ORDER BY created_at_ms DESC, id DESC
			LIMIT 1`,
			rc.TenantID, cmd.ProjectID, exactSrc, prefixedSrc,
		).Scan(&linkedIssueID)
		if qErr != nil && !errors.Is(qErr, db.ErrNoRows) {
			return qErr
		}

		var linkedIssue *ItemDTO
		if linkedIssueID != "" {
			issueBefore, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, linkedIssueID)
			if err != nil {
				return err
			}
			if cmd.DeleteIssue {
				if _, err := tx.ExecContext(txCtx, `
					DELETE FROM phg_raid_items
					WHERE tenant_id = ? AND project_id = ? AND id = ?`,
					rc.TenantID, cmd.ProjectID, linkedIssueID,
				); err != nil {
					return err
				}
				deletedCopy := issueBefore
				linkedIssue = &deletedCopy
			} else {
				note := "源风险已撤销升级，本问题自动关闭。"
				nextMit := strings.TrimSpace(issueBefore.Mitigation)
				if nextMit == "" {
					nextMit = note
				} else if !strings.Contains(nextMit, note) {
					nextMit = nextMit + "\n\n" + note
				}
				if runes := []rune(nextMit); len(runes) > MaxMitigationRunes {
					nextMit = string(runes[:MaxMitigationRunes])
				}
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_raid_items
					SET status = ?, mitigation = ?, updated_at_ms = ?
					WHERE tenant_id = ? AND project_id = ? AND id = ?`,
					StatusClosed, nextMit, now, rc.TenantID, cmd.ProjectID, linkedIssueID,
				); err != nil {
					return err
				}
				closedIssue, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, linkedIssueID)
				if err != nil {
					return err
				}
				linkedIssue = &closedIssue
				s.events.Publish(txCtx, events.Event{
					Type:          events.RAIDUpdated,
					TenantID:      rc.TenantID,
					WorkspaceID:   wsID,
					ProjectID:     cmd.ProjectID,
					ActorID:       rc.ActorID,
					PrincipalType: rc.PrincipalType,
					TargetType:    events.TargetRAID,
					TargetID:      linkedIssueID,
					Changes: map[string]events.Change{
						"status": {Before: issueBefore.Status, After: StatusClosed},
					},
					Payload: toEventPayload(closedIssue),
					AtMs:    now,
				})
			}
		}

		revertedRisk, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, rid)
		if err != nil {
			return err
		}
		if !cmd.DeleteIssue && linkedIssue != nil {
			revertedRisk.EscalatedIssueID = linkedIssue.ID
		}
		result = RevertEscalateResult{
			Risk:        revertedRisk,
			LinkedIssue: linkedIssue,
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "raid.revert_escalate",
			RiskLevel:     "L2",
			TargetType:    events.TargetRAID,
			TargetID:      rid,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":     cmd.ProjectID,
				"riskId":        rid,
				"linkedIssueId": linkedIssueID,
				"deleteIssue":   cmd.DeleteIssue,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.RAIDUpdated,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     cmd.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetRAID,
			TargetID:      rid,
			Changes: map[string]events.Change{
				"status": {Before: StatusEscalatedToIssue, After: StatusMitigating},
			},
			Payload: toEventPayload(revertedRisk),
			AtMs:    now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// CreateMitigationTask creates a real task in the project via project.Service.CreateTask,
// links linked_task_id back on the RAID item, advances status to mitigating if still identified,
// and notifies any active collaborative room via BroadcastExternalMutation.
func (s *Service) CreateMitigationTask(ctx context.Context, rc reqctx.RequestContext, cmd CreateMitigationTaskCmd) (*CreateMitigationTaskResult, error) {
	if s.prjSvc == nil {
		return nil, errs.New(CodeServiceUnavail, http.StatusServiceUnavailable, "PROJECT_SVC_UNAVAILABLE", "项目服务未就绪，无法创建应对任务")
	}
	wsID, _, err := s.authorizeProject(ctx, rc, cmd.ProjectID, "task:write", true)
	if err != nil {
		return nil, err
	}
	rid := strings.TrimSpace(cmd.RAIDID)
	if rid == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_RAID_ID", "缺少条目 ID")
	}

	item, err := s.Get(ctx, rc, cmd.ProjectID, rid)
	if err != nil {
		return nil, err
	}
	if item.LinkedTaskID != "" && !cmd.Replace {
		return nil, errs.New(CodeConflict, http.StatusConflict, "MITIGATION_TASK_ALREADY_LINKED", "该条目已关联应对任务，请直接查看或明确替换").
			WithDetail("linkedTaskId", item.LinkedTaskID)
	}

	taskTitle := strings.TrimSpace(cmd.Title)
	if taskTitle == "" {
		prefix := "【应对措施】"
		if item.ItemType == TypeIssue {
			prefix = "【问题处置】"
		}
		taskTitle = prefix + item.Title
	}
	if utf8.RuneCountInString(taskTitle) > 180 {
		runes := []rune(taskTitle)
		taskTitle = string(runes[:180])
	}

	dur := cmd.DurationHalfDays
	if dur <= 0 {
		dur = 4 // Default 2 working days
	}

	priority := strings.TrimSpace(cmd.Priority)
	if priority == "" {
		switch item.Level {
		case LevelCritical:
			priority = project.PriorityUrgent
		case LevelHigh:
			priority = project.PriorityHigh
		case LevelMedium:
			priority = project.PriorityMedium
		default:
			priority = project.PriorityLow
		}
	}

	var assigneePtr *string
	assigneeID := strings.TrimSpace(cmd.AssigneeID)
	if assigneeID == "" {
		assigneeID = item.OwnerID
	}
	if assigneeID != "" {
		assigneePtr = &assigneeID
	}

	var milestonePtr *string
	milestoneID := strings.TrimSpace(cmd.MilestoneID)
	if milestoneID == "" {
		milestoneID = item.LinkedMilestoneID
	}
	if milestoneID != "" {
		milestonePtr = &milestoneID
	}

	var descParts []string
	if item.Mitigation != "" {
		descParts = append(descParts, "应对方案："+item.Mitigation)
	}
	if item.Description != "" {
		descParts = append(descParts, "背景说明："+item.Description)
	}
	descParts = append(descParts, fmt.Sprintf("来源 RAID 条目：%s", item.ID))
	taskDesc := strings.Join(descParts, "\n\n")
	if utf8.RuneCountInString(taskDesc) > 1800 {
		runes := []rune(taskDesc)
		taskDesc = string(runes[:1800])
	}

	// Create the real WBS task first; project.Service handles quota, CPM recompute, rev bump, and task.created event.
	delta, err := s.prjSvc.CreateTask(ctx, rc, project.CreateTaskCmd{
		ProjectID:        cmd.ProjectID,
		MilestoneID:      milestonePtr,
		Title:            taskTitle,
		Description:      taskDesc,
		Status:           project.StatusTodo,
		Priority:         priority,
		AssigneeID:       assigneePtr,
		AllocationPct:    100,
		DurationHalfDays: &dur,
		ItemType:         project.ItemTypeTask,
	})
	if err != nil {
		return nil, err
	}
	createdTaskID := delta.CreatedID

	var updated ItemDTO
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		cur, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, rid)
		if err != nil {
			return err
		}
		nextStatus := cur.Status
		if nextStatus == StatusIdentified {
			nextStatus = StatusMitigating
		}
		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_raid_items
			SET linked_task_id = ?, status = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			createdTaskID, nextStatus, now, rc.TenantID, cmd.ProjectID, rid,
		); err != nil {
			return err
		}
		loaded, err := s.loadItemInTx(txCtx, tx, rc.TenantID, cmd.ProjectID, rid)
		if err != nil {
			return err
		}
		updated = loaded

		changes := map[string]events.Change{
			"linkedTaskId": {Before: cur.LinkedTaskID, After: createdTaskID},
		}
		if nextStatus != cur.Status {
			changes["status"] = events.Change{Before: cur.Status, After: nextStatus}
		}

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "raid.create_mitigation_task",
			RiskLevel:     "L1",
			TargetType:    events.TargetRAID,
			TargetID:      rid,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId": cmd.ProjectID,
				"raidId":    rid,
				"taskId":    createdTaskID,
				"newRev":    delta.NewRev,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.RAIDUpdated,
			TenantID:      rc.TenantID,
			WorkspaceID:   wsID,
			ProjectID:     cmd.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			TargetType:    events.TargetRAID,
			TargetID:      rid,
			Changes:       changes,
			Payload:       toEventPayload(updated),
			AtMs:          now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	if s.roomNotifier != nil {
		s.roomNotifier.BroadcastExternalMutation(rc.TenantID, cmd.ProjectID, "raid.create_task", delta.NewRev)
	}

	return &CreateMitigationTaskResult{
		Item:   updated,
		TaskID: createdTaskID,
		NewRev: delta.NewRev,
	}, nil
}

// RegisterFromAuditFinding fetches live findings from project.Service.AuditProjectRisks,
// maps severity to 5x5 probability/impact, and registers matching finding(s) as RAID risk items.
func (s *Service) RegisterFromAuditFinding(ctx context.Context, rc reqctx.RequestContext, cmd FromAuditCmd) (*FromAuditResult, error) {
	if s.prjSvc == nil {
		return nil, errs.New(CodeServiceUnavail, http.StatusServiceUnavailable, "PROJECT_SVC_UNAVAILABLE", "项目服务未就绪，无法读取系统风险体检结果")
	}
	if _, _, err := s.authorizeProject(ctx, rc, cmd.ProjectID, "task:write", true); err != nil {
		return nil, err
	}

	ruleCode := strings.TrimSpace(cmd.RuleCode)
	targetID := strings.TrimSpace(cmd.TargetID)
	if !cmd.ImportAll && ruleCode == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "MISSING_RULE_CODE", "请指定要导入的系统体检规则码 ruleCode 或开启批量导入")
	}

	report, err := s.prjSvc.AuditProjectRisks(ctx, rc, cmd.ProjectID, 0)
	if err != nil {
		return nil, err
	}

	matched := make([]cpm.RiskFinding, 0)
	for _, f := range report.Risks {
		if ruleCode != "" && f.RuleCode != ruleCode {
			continue
		}
		if targetID != "" && !slices.Contains(f.TargetIDs, targetID) {
			continue
		}
		matched = append(matched, f)
		if !cmd.ImportAll && ruleCode != "" {
			// Single-finding import takes the first matching finding unless ImportAll is true.
			break
		}
	}
	if len(matched) == 0 {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "AUDIT_FINDING_NOT_FOUND", "当前项目体检结果中未找到匹配的风险发现")
	}

	// Avoid creating duplicate active risk items when importing repeatedly from audit findings.
	existing, err := s.List(ctx, rc, cmd.ProjectID, ListFilter{ItemType: TypeRisk})
	if err != nil {
		return nil, err
	}
	existingKeys := make(map[string]struct{}, len(existing))
	for _, it := range existing {
		if it.Status == StatusClosed || it.Status == StatusEscalatedToIssue {
			continue
		}
		if it.SourceRuleCode != "" {
			existingKeys[it.SourceRuleCode+"|"+it.Title] = struct{}{}
		}
	}

	created := make([]ItemDTO, 0, len(matched))
	skipped := 0
	for _, f := range matched {
		dedupKey := f.RuleCode + "|" + strings.TrimSpace(f.Title)
		if cmd.ImportAll {
			if _, dup := existingKeys[dedupKey]; dup {
				skipped++
				continue
			}
		}

		prob, impact := SeverityToProbImpact(f.Severity)
		var linkedTaskID, linkedMlsID string
		for _, tid := range f.TargetIDs {
			if linkedTaskID == "" && strings.HasPrefix(tid, "tsk_") {
				linkedTaskID = tid
			}
			if linkedMlsID == "" && strings.HasPrefix(tid, "mls_") {
				linkedMlsID = tid
			}
		}
		desc := fmt.Sprintf("系统排期体检（维度 D%d · %s）自动检出，原始严重度：%s。", f.Dimension, f.RuleCode, f.Severity)
		if len(f.TargetIDs) > 0 {
			desc += fmt.Sprintf(" 涉及对象：%s。", strings.Join(f.TargetIDs, ", "))
		}

		ownerID := strings.TrimSpace(cmd.OwnerID)
		it, err := s.Create(ctx, rc, CreateCmd{
			ProjectID:         cmd.ProjectID,
			ItemType:          TypeRisk,
			Title:             f.Title,
			Description:       desc,
			Probability:       prob,
			Impact:            impact,
			OwnerID:           ownerID,
			Mitigation:        f.Recommendation,
			TriggerCondition:  fmt.Sprintf("系统体检规则 %s 持续触发", f.RuleCode),
			Status:            StatusIdentified,
			LinkedTaskID:      linkedTaskID,
			LinkedMilestoneID: linkedMlsID,
			SourceRuleCode:    f.RuleCode,
		})
		if err != nil {
			return nil, err
		}
		existingKeys[dedupKey] = struct{}{}
		created = append(created, *it)
	}

	res := &FromAuditResult{
		Items:        created,
		SkippedCount: skipped,
	}
	if len(created) > 0 {
		first := created[0]
		res.Item = &first
	}
	return res, nil
}
