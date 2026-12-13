package project

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

var (
	projectCodeRegex   = regexp.MustCompile(`^[A-Z0-9][A-Z0-9_-]{1,15}$`)
	customColIDRegex   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{2,39}$`)
	safeHexColorRegex  = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	isoDateSimpleRegex = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// Service defines the authoritative project & WBS domain operations (D02 §5.3).
type Service interface {
	// Templates & Calendars
	ListTemplates(ctx context.Context, category string) ([]TemplateSummary, error)
	GetTemplate(ctx context.Context, idOrSlug string) (*TemplateBlueprint, error)
	EnsureTenantCalendars(ctx context.Context, tenantID string) (string, error)
	ListCalendars(ctx context.Context, rc reqctx.RequestContext) ([]CalendarDTO, error)
	ListWorkspaceCalendars(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]CalendarDTO, error)
	CreateCalendar(ctx context.Context, rc reqctx.RequestContext, workspaceID string, cmd CreateCalendarCmd) (*CalendarDTO, error)
	UpdateCalendar(ctx context.Context, rc reqctx.RequestContext, workspaceID string, cmd UpdateCalendarCmd) (*CalendarUpdateResult, error)
	DeleteCalendar(ctx context.Context, rc reqctx.RequestContext, workspaceID, calendarID string) error
	// Project-scoped calendar operations; each recomputes the project's schedule when its working time changes.
	SetProjectCalendar(ctx context.Context, rc reqctx.RequestContext, projectID, calendarID string) (*ProjectCalendarResult, error)
	CloneProjectCalendar(ctx context.Context, rc reqctx.RequestContext, projectID string) (*ProjectCalendarResult, error)
	UpsertProjectCalendarOverride(ctx context.Context, rc reqctx.RequestContext, projectID string, ov cpm.OverrideRule) (*ProjectCalendarResult, error)
	RemoveProjectCalendarOverride(ctx context.Context, rc reqctx.RequestContext, projectID, date string) (*ProjectCalendarResult, error)

	// Project Lifecycle & Compact Snapshot
	ListProjects(ctx context.Context, rc reqctx.RequestContext, workspaceID, statusFilter string) ([]ProjectDTO, error)
	CreateProject(ctx context.Context, rc reqctx.RequestContext, cmd CreateProjectCmd) (*ProjectDTO, error)
	GetProject(ctx context.Context, rc reqctx.RequestContext, projectID string) (*ProjectDTO, error)
	UpdateProject(ctx context.Context, rc reqctx.RequestContext, cmd UpdateProjectCmd) (*ProjectDTO, error)
	TransitionProjectStatus(ctx context.Context, rc reqctx.RequestContext, cmd TransitionProjectCmd) (*ProjectDTO, error)
	DeleteProject(ctx context.Context, rc reqctx.RequestContext, projectID, confirmToken string) error
	MoveProjectWorkspace(ctx context.Context, rc reqctx.RequestContext, projectID, targetWorkspaceID string) (*ProjectDTO, error)
	DuplicateProject(ctx context.Context, rc reqctx.RequestContext, projectID, newName, targetWorkspaceID string) (*ProjectDTO, error)
	GetCompactSnapshot(ctx context.Context, rc reqctx.RequestContext, projectID string, opts SnapshotOpts) (*CompactSnapshot, bool, error)

	// Milestones
	CreateMilestone(ctx context.Context, rc reqctx.RequestContext, cmd CreateMilestoneCmd) (*Milestone, error)
	UpdateMilestone(ctx context.Context, rc reqctx.RequestContext, cmd UpdateMilestoneCmd) (*Milestone, error)
	DeleteMilestone(ctx context.Context, rc reqctx.RequestContext, projectID, milestoneID string) error

	// WBS Tasks, Fractional Move, Status, Reschedule, Delete & Dependencies
	CreateTask(ctx context.Context, rc reqctx.RequestContext, cmd CreateTaskCmd) (*MutationDelta, error)
	GetTask(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) (*Task, error)
	UpdateTask(ctx context.Context, rc reqctx.RequestContext, cmd UpdateTaskCmd) (*MutationDelta, error)
	MoveTask(ctx context.Context, rc reqctx.RequestContext, cmd MoveTaskCmd) (*MutationDelta, error)
	TransitionTaskStatus(ctx context.Context, rc reqctx.RequestContext, cmd TransitionTaskCmd) (*MutationDelta, error)
	RescheduleTask(ctx context.Context, rc reqctx.RequestContext, cmd RescheduleTaskCmd) (*MutationDelta, error)
	DeleteTasks(ctx context.Context, rc reqctx.RequestContext, cmd DeleteTasksCmd) (*MutationDelta, error)
	LinkDependency(ctx context.Context, rc reqctx.RequestContext, cmd LinkDependencyCmd) (*MutationDelta, error)
	UpdateDependency(ctx context.Context, rc reqctx.RequestContext, cmd UpdateDependencyCmd) (*MutationDelta, error)
	UnlinkDependency(ctx context.Context, rc reqctx.RequestContext, projectID, depID string, baseRev *int64) (*MutationDelta, error)
	AuditProjectRisks(ctx context.Context, rc reqctx.RequestContext, projectID string, evalSlot int) (*cpm.RiskAuditReport, error)

	// Baselines, Workload Heatmap & Streaming CSV
	ListBaselines(ctx context.Context, rc reqctx.RequestContext, projectID string) ([]BaselineDTO, error)
	CaptureBaseline(ctx context.Context, rc reqctx.RequestContext, cmd CaptureBaselineCmd) (*BaselineDTO, error)
	ComputeBaselineDiff(ctx context.Context, rc reqctx.RequestContext, projectID, baselineID string) (*BaselineDiffReport, error)
	DeleteBaseline(ctx context.Context, rc reqctx.RequestContext, projectID, baselineID string) error
	ComputeWorkloadHeatmap(ctx context.Context, rc reqctx.RequestContext, projectID string, fromSlot, toSlot int) (*WorkloadReport, error)
	ImportCSVStream(ctx context.Context, rc reqctx.RequestContext, projectID string, r io.Reader, dryRun bool, confirmToken string) (*ImportResult, error)
	// ApplyImportBatch commits a previewed Excel / MS Project import plan with a single CPM recompute.
	ApplyImportBatch(ctx context.Context, rc reqctx.RequestContext, cmd ImportBatchCmd) (*ImportBatchResult, error)
	ExportCSVStream(ctx context.Context, rc reqctx.RequestContext, projectID string, includeInternalNote bool, w io.Writer) error

	// Collab Room Write-Behind & Public Sanitized Portal Projection
	LoadRoomAggregate(ctx context.Context, tenantID, projectID string) (*RoomAggregateState, error)
	CommitRoomBatch(ctx context.Context, batch RoomPersistenceBatch) error
	QueryPortalSanitizedProjection(ctx context.Context, tenantID, projectID string, hideAssignees bool) (*PortalRawProjection, error)

	// Cross-Project Actionable Tasks & Lightweight Task Activity/Comments
	ListWorkspaceMyTasks(ctx context.Context, rc reqctx.RequestContext, workspaceID, scope string) ([]MyActionableTaskDTO, error)
	ListTaskActivity(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) ([]TaskActivityDTO, error)
	AddTaskComment(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, text string) (*TaskActivityDTO, error)

	// Task Collaborators & Watchers (phg_task_members; D09 §4.4). Collaborators are part of the snapshot and
	// bump the project rev; watchers are notification-only and never bump the rev.
	SetTaskCollaborator(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string, allocationPct int) (*TaskCollaboratorsResult, error)
	RemoveTaskCollaborator(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string) (*TaskCollaboratorsResult, error)
	AddTaskWatcher(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string) ([]string, error)
	RemoveTaskWatcher(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string) ([]string, error)
	ListTaskWatchers(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) ([]string, error)

	// Feishu-style WBS Multi-Dimensional Table Schema & Custom Cell Values (stored inside settings_json)
	UpdateWBSTableConfig(ctx context.Context, rc reqctx.RequestContext, projectID string, cfg WBSTableConfig) (*WBSTableConfig, int64, error)
	UpdateTaskCustomFields(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string, values map[string]string) (map[string]string, int64, error)
}

// ServiceDeps wires optional platform extension seams into DomainService.
type ServiceDeps struct {
	DB              *db.DBBundle
	IDGen           *id.Generator
	QuotaGuard      ext.QuotaPolicyGuard
	AuditLogger     ext.AuditLogger
	ConfirmVerifier ext.ConfirmTokenVerifier
	// Events receives one domain event per committed mutation; nil disables publishing.
	Events  *events.Bus
	NowFunc func() int64
}

type idemEntry struct {
	payloadHash string
	response    any
	expiresAtMs int64
}

type calCacheKey struct {
	id      string
	version int64
}

// DomainService is the production implementation of Service.
type DomainService struct {
	db              *db.DBBundle
	idGen           *id.Generator
	quotaGuard      ext.QuotaPolicyGuard
	auditLogger     ext.AuditLogger
	confirmVerifier ext.ConfirmTokenVerifier
	nowFunc         func() int64
	events          *events.Bus
	// approvalGate defers governed actions (complete, delete, milestone sign-off, re-baseline) to workspace
	// approval policies; nil when the approval module is not wired.
	approvalGate ext.ApprovalGate
	// crossDepChecker rejects new dependency edges that close a cycle through cross-project dependencies;
	// nil when the portfolio module is not wired.
	crossDepChecker CrossDepCycleChecker

	calMu    sync.RWMutex
	calCache map[calCacheKey]*cpm.BitsetCalendar

	idemMu    sync.Mutex
	idemCache map[string]idemEntry
}

// NewService constructs a DomainService with safe defaults for optional seams.
func NewService(deps ServiceDeps) *DomainService {
	idg := deps.IDGen
	if idg == nil {
		idg = id.DefaultGenerator
	}
	qg := deps.QuotaGuard
	if qg == nil {
		qg = ext.PermissiveQuotaGuard{}
	}
	al := deps.AuditLogger
	if al == nil {
		al = ext.NoopAuditLogger{}
	}
	nf := deps.NowFunc
	if nf == nil {
		nf = func() int64 { return time.Now().UTC().UnixMilli() }
	}
	return &DomainService{
		db:              deps.DB,
		idGen:           idg,
		quotaGuard:      qg,
		auditLogger:     al,
		confirmVerifier: deps.ConfirmVerifier,
		nowFunc:         nf,
		events:          deps.Events,
		calCache:        make(map[calCacheKey]*cpm.BitsetCalendar),
		idemCache:       make(map[string]idemEntry),
	}
}

func (s *DomainService) nowMs() int64 {
	return s.nowFunc()
}

// SetApprovalGate wires the approval workflow after construction (it depends on this service itself).
func (s *DomainService) SetApprovalGate(g ext.ApprovalGate) {
	s.approvalGate = g
}

// requireApproval runs the approval gate inside the caller's transaction; see ext.ApprovalGate.
func (s *DomainService) requireApproval(ctx context.Context, rc reqctx.RequestContext, t ext.ApprovalTarget) (bool, error) {
	if s.approvalGate == nil {
		return false, nil
	}
	return s.approvalGate.RequireApproval(ctx, rc, t)
}

// CrossDepCycleChecker rejects intra-project dependency edges that would close a cycle through cross-project
// dependencies. Implemented by the portfolio service, which owns phg_cross_dependencies; called inside the
// transaction that wrote the edges, after the project's CPM pass has ruled out intra-project cycles.
type CrossDepCycleChecker interface {
	CheckIntraDepsInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, projectID string, edges []cpm.DependencyEdge) error
}

// SetCrossDepCycleChecker wires the portfolio cycle check after construction (portfolio depends on this service).
func (s *DomainService) SetCrossDepCycleChecker(c CrossDepCycleChecker) {
	s.crossDepChecker = c
}

// checkCrossDepCyclesInTx runs the cross-project cycle check for edges newly added to prj.
func (s *DomainService) checkCrossDepCyclesInTx(ctx context.Context, tx db.Tx, tenantID string, prj ProjectDTO, edges []cpm.DependencyEdge) error {
	if s.crossDepChecker == nil || len(edges) == 0 {
		return nil
	}
	return s.crossDepChecker.CheckIntraDepsInTx(ctx, tx, tenantID, prj.WorkspaceID, prj.ID, edges)
}

func (s *DomainService) currentEvalSlot() int {
	return evalSlotAtMs(s.nowMs())
}

// evalSlotAtMs converts a UTC millisecond timestamp to the Asia/Shanghai (UTC+8) epoch half-day slot,
// matching taskcollab.currentCSTSlot (R3).
func evalSlotAtMs(nowMs int64) int {
	cstSec := nowMs/1000 + 8*3600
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

// ============================================================================
// Templates & Calendars
// ============================================================================

func (s *DomainService) ListTemplates(_ context.Context, category string) ([]TemplateSummary, error) {
	return ListBuiltinTemplates(strings.TrimSpace(category)), nil
}

func (s *DomainService) GetTemplate(_ context.Context, idOrSlug string) (*TemplateBlueprint, error) {
	tb, ok := GetBuiltinTemplate(strings.TrimSpace(idOrSlug))
	if !ok {
		return nil, errs.New(CodeTemplateNotFound, http.StatusNotFound, "BUILTIN_TEMPLATE_UNKNOWN", "未找到指定的行业项目样板")
	}
	return tb, nil
}

// EnsureTenantCalendars idempotently seeds the 3 built-in working calendars for tenantID and returns the default calendar ID.
func (s *DomainService) EnsureTenantCalendars(ctx context.Context, tenantID string) (string, error) {
	if strings.TrimSpace(tenantID) == "" {
		return "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_TENANT_SCOPE", "缺少租户上下文")
	}
	var defaultID string
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		err := tx.QueryRowContext(txCtx,
			`SELECT id FROM phg_calendars WHERE tenant_id = ? ORDER BY is_default DESC, created_at_ms ASC LIMIT 1`,
			tenantID).Scan(&defaultID)
		if err == nil && defaultID != "" {
			return nil
		}
		if err != nil && !errors.Is(err, db.ErrNoRows) {
			return err
		}
		now := s.nowMs()
		for _, cfg := range cpm.BuiltinCalendarConfigs() {
			calID, err := s.idGen.New(id.PrefixCalendar)
			if err != nil {
				return err
			}
			ovBytes, err := json.Marshal(cfg.Overrides)
			if err != nil {
				return err
			}
			isBuiltin := 0
			if cfg.IsBuiltin {
				isBuiltin = 1
			}
			isDef := 0
			if cfg.IsDefault {
				isDef = 1
				defaultID = calID
			}
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_calendars (
					id, tenant_id, code, name, timezone_iana, workweek_mask,
					overrides_json, is_builtin, is_default, version, created_at_ms, updated_at_ms
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
				calID, tenantID, cfg.Code, cfg.Name, cfg.TimezoneIANA, int(cfg.WorkweekMask),
				string(ovBytes), isBuiltin, isDef, now, now,
			); err != nil {
				return err
			}
		}
		return nil
	})
	return defaultID, err
}

// ============================================================================
// Project Lifecycle & Compact Snapshot
// ============================================================================

func (s *DomainService) ListProjects(ctx context.Context, rc reqctx.RequestContext, workspaceID, statusFilter string) ([]ProjectDTO, error) {
	wsRole, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read", "")
	if err != nil {
		return nil, err
	}
	visibleIDs, restricted, err := s.loadVisibleProjectIDs(ctx, rc, workspaceID, wsRole)
	if err != nil {
		return nil, err
	}
	if restricted && len(visibleIDs) == 0 {
		return []ProjectDTO{}, nil
	}
	query := `
		SELECT id, workspace_id, calendar_id, code, name, description, status, health_status, health_score,
		       anchor_start_slot, calc_start_slot, calc_end_slot, progress_pct, task_count, critical_task_count,
		       active_baseline_id, template_slug, settings_json, owner_id, rev, completed_at_ms, archived_at_ms,
		       created_at_ms, updated_at_ms
		FROM phg_projects
		WHERE tenant_id = ? AND workspace_id = ?`
	args := []any{rc.TenantID, workspaceID}

	if statusFilter != "" {
		query += ` AND status = ?`
		args = append(args, statusFilter)
	}
	// Enforce API Key / MCP AllowedProjects whitelist on workspace-level list queries (PHG-DOC-03 §4.3 & D01 X-01)!
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		placeholders := make([]string, len(rc.AllowedProjects))
		for i, pid := range rc.AllowedProjects {
			placeholders[i] = "?"
			args = append(args, pid)
		}
		query += ` AND id IN (` + strings.Join(placeholders, ",") + `)`
	}
	query += ` ORDER BY updated_at_ms DESC, id DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	list := make([]ProjectDTO, 0)
	for rows.Next() {
		p, err := scanProjectRow(rows, rc.TenantID)
		if err != nil {
			return nil, err
		}
		if restricted {
			if _, ok := visibleIDs[p.ID]; !ok {
				continue
			}
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *DomainService) CreateProject(ctx context.Context, rc reqctx.RequestContext, cmd CreateProjectCmd) (*ProjectDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, cmd.WorkspaceID, "project:write", ""); err != nil {
		return nil, err
	}

	payloadFingerprint := hashJSON(cmd)
	if cached, hit, err := s.checkIdempotency(rc, "project.create", cmd.IdempotencyKey, payloadFingerprint); err != nil {
		return nil, err
	} else if hit {
		cp := *(cached.(*ProjectDTO))
		return &cp, nil
	}

	code := strings.ToUpper(strings.TrimSpace(cmd.Code))
	if !projectCodeRegex.MatchString(code) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PROJECT_CODE", "项目短代号须匹配 ^[A-Z0-9][A-Z0-9_-]{1,15}$")
	}
	name := strings.TrimSpace(cmd.Name)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 120 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PROJECT_NAME", "项目名称长度须在 1..120 字符之间")
	}

	var tpl *TemplateBlueprint
	if strings.TrimSpace(cmd.TemplateID) != "" {
		found, ok := GetBuiltinTemplate(strings.TrimSpace(cmd.TemplateID))
		if !ok {
			return nil, errs.New(CodeTemplateNotFound, http.StatusNotFound, "BUILTIN_TEMPLATE_UNKNOWN", "指定的行业项目样板不存在")
		}
		tpl = found
	}

	var anchorSlot int
	if strings.TrimSpace(cmd.AnchorStartDate) != "" {
		sVal, err := cpm.ISODateToSlot(strings.TrimSpace(cmd.AnchorStartDate), strings.TrimSpace(cmd.AnchorStartHalf))
		if err != nil {
			return nil, mapCPMErr(err)
		}
		anchorSlot = sVal
	} else if cmd.AnchorStartSlot > 0 {
		anchorSlot = cmd.AnchorStartSlot
	} else {
		// No start given: a new plan starts today. Falling back to slot 0 would anchor every
		// template-created project at 2020-01-01, leaving 回到今天 on an empty stretch of chart.
		todaySlot, tErr := cpm.ISODateToSlot(time.Now().In(projectTimezone()).Format("2006-01-02"), "")
		if tErr != nil {
			return nil, mapCPMErr(tErr)
		}
		anchorSlot = todaySlot
	}
	if anchorSlot < 0 || anchorSlot >= cpm.MaxSlots {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "立项起始槽位越界")
	}

	defaultCalID, err := s.EnsureTenantCalendars(ctx, rc.TenantID)
	if err != nil {
		return nil, err
	}

	var created ProjectDTO
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		// 1. Check active project quota inside write tx!
		if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     cmd.WorkspaceID,
			Item:            ext.QuotaActiveProjects,
			Delta:           1,
			CurrentOverride: -1,
		}); err != nil {
			return err
		}

		// 2. Resolve CalendarID (explicit -> template preferred calendar -> tenant default).
		calID := strings.TrimSpace(cmd.CalendarID)
		if calID == "" && tpl != nil && tpl.CalendarCode != "" {
			_ = tx.QueryRowContext(txCtx, `SELECT id FROM phg_calendars WHERE tenant_id = ? AND code = ? LIMIT 1`, rc.TenantID, tpl.CalendarCode).Scan(&calID)
		}
		if calID == "" {
			calID = defaultCalID
		}
		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, calID)
		if err != nil {
			return err
		}
		normAnchor, cpmErr := cal.NextWorkingSlot(anchorSlot)
		if cpmErr != nil {
			return mapCPMErr(cpmErr)
		}

		prjID, err := s.idGen.New(id.PrefixProject)
		if err != nil {
			return err
		}
		initStatus := ProjectPlanning
		if cmd.StartImmediately {
			initStatus = ProjectActive
		}
		tplSlug := ""
		if tpl != nil {
			tplSlug = tpl.Slug
		}
		cleanDesc := strings.TrimSpace(cmd.Description)
		if utf8.RuneCountInString(cleanDesc) > 1000 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PROJECT_DESCRIPTION", "项目简介最长 1000 字符")
		}
		if containsUnsafeMultilineChars(cleanDesc) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "UNSAFE_CONTROL_OR_BIDI_CHAR", "项目简介包含非法控制字符或双向覆盖字符")
		}
		now := s.nowMs()
		initSettings := map[string]any{
			"defaultView":     "gantt",
			"warnOverloadPct": 100,
		}
		if fid := strings.TrimSpace(cmd.FolderID); fid != "" && len(fid) <= 48 && !containsControlOrBidi(fid) {
			initSettings["folderId"] = fid
		}
		initSettingsBytes, _ := json.Marshal(initSettings)

		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_projects (
				id, tenant_id, workspace_id, calendar_id, code, name, description,
				status, health_status, health_score, anchor_start_slot, calc_start_slot, calc_end_slot,
				progress_pct, task_count, critical_task_count, template_slug, settings_json,
				owner_id, rev, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'on_track', 100, ?, ?, ?, 0, 0, 0, ?, ?, ?, 1, ?, ?)`,
			prjID, rc.TenantID, cmd.WorkspaceID, calID, code, name, cleanDesc,
			initStatus, anchorSlot, normAnchor, normAnchor, tplSlug, string(initSettingsBytes), rc.ActorID, now, now,
		); err != nil {
			if db.IsUniqueConflict(err) {
				return errs.New(CodeDuplicateCode, http.StatusConflict, "WORKSPACE_PROJECT_CODE_EXISTS", "当前工作空间下已存在相同项目代号")
			}
			return err
		}

		if tpl != nil {
			if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
				TenantID:        rc.TenantID,
				WorkspaceID:     cmd.WorkspaceID,
				ProjectID:       prjID,
				Item:            ext.QuotaTasksPerProject,
				Delta:           len(tpl.Tasks),
				CurrentOverride: 0,
			}); err != nil {
				return err
			}
			if err := s.instantiateTemplateInTx(txCtx, tx, rc, prjID, anchorSlot, normAnchor, cal, tpl, now); err != nil {
				return err
			}
		}

		if cmd.CaptureInitialBaseline {
			bslDTO, err := s.captureBaselineInTx(txCtx, tx, rc, prjID, "立项初始基线", "", true, now)
			if err != nil {
				return err
			}
			_ = bslDTO
		}

		// Keep initial rev strictly == 1 upon creation (D02 T-01).
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_projects SET rev = 1 WHERE tenant_id = ? AND id = ?`, rc.TenantID, prjID); err != nil {
			return err
		}

		pRow := tx.QueryRowContext(txCtx, `
			SELECT id, workspace_id, calendar_id, code, name, description, status, health_status, health_score,
			       anchor_start_slot, calc_start_slot, calc_end_slot, progress_pct, task_count, critical_task_count,
			       active_baseline_id, template_slug, settings_json, owner_id, rev, completed_at_ms, archived_at_ms,
			       created_at_ms, updated_at_ms
			FROM phg_projects WHERE tenant_id = ? AND id = ?`, rc.TenantID, prjID)
		created, err = scanProjectSingleRow(pRow, rc.TenantID)
		if err != nil {
			return err
		}

		_, err = s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "project.create",
			RiskLevel:     "L1",
			TargetType:    "project",
			TargetID:      prjID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":    prjID,
				"projectName":  created.Name,
				"templateSlug": created.TemplateSlug,
			},
			CreatedAtMs: now,
		})
		if err != nil {
			return err
		}
		s.publish(txCtx, rc, created.WorkspaceID, created.ID, events.Event{
			Type: events.ProjectCreated, TargetType: events.TargetProject, TargetID: created.ID, Payload: projectPayload(created),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	s.storeIdempotency(rc, "project.create", cmd.IdempotencyKey, payloadFingerprint, &created)
	return &created, nil
}

func (s *DomainService) GetProject(ctx context.Context, rc reqctx.RequestContext, projectID string) (*ProjectDTO, error) {
	prj, err := s.requireProjectPerm(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, err
	}
	return &prj, nil
}

func (s *DomainService) UpdateProject(ctx context.Context, rc reqctx.RequestContext, cmd UpdateProjectCmd) (*ProjectDTO, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "project:write"); err != nil {
		return nil, err
	}

	var out ProjectDTO
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		prjBefore := prj
		if err := requireProjectWritable(prj, "编辑项目信息"); err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "项目版本已变更，请刷新重试").
				WithDetail("currentRev", prj.Rev)
		}

		if cmd.Code != nil {
			code := strings.ToUpper(strings.TrimSpace(*cmd.Code))
			if !projectCodeRegex.MatchString(code) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PROJECT_CODE", "项目代号格式非法")
			}
			prj.Code = code
		}
		if cmd.Name != nil {
			nm := strings.TrimSpace(*cmd.Name)
			if utf8.RuneCountInString(nm) < 1 || utf8.RuneCountInString(nm) > 120 || containsControlOrBidi(nm) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PROJECT_NAME", "项目名称长度须在 1..120 之间且不含非法控制字符")
			}
			prj.Name = nm
		}
		if cmd.Description != nil {
			desc := strings.TrimSpace(*cmd.Description)
			if utf8.RuneCountInString(desc) > 1000 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PROJECT_DESCRIPTION", "项目简介最长 1000 字符")
			}
			if containsUnsafeMultilineChars(desc) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "UNSAFE_CONTROL_OR_BIDI_CHAR", "项目简介包含非法控制字符或双向覆盖字符")
			}
			prj.Description = desc
		}
		if cmd.DefaultView != nil || cmd.WarnOverloadPct != nil || cmd.FolderID != nil {
			var rawMap map[string]any
			_ = json.Unmarshal([]byte(prj.SettingsJSON), &rawMap)
			if rawMap == nil {
				rawMap = make(map[string]any)
			}
			if cmd.FolderID != nil {
				fid := strings.TrimSpace(*cmd.FolderID)
				if fid == "" {
					delete(rawMap, "folderId")
				} else {
					if len(fid) > 48 || containsControlOrBidi(fid) {
						return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FOLDER_ID", "分组标识格式不合法")
					}
					rawMap["folderId"] = fid
				}
			}
			if cmd.DefaultView != nil {
				dv := strings.TrimSpace(*cmd.DefaultView)
				switch dv {
				case "gantt", "table", "wbs", "kanban", "roadmap":
					rawMap["defaultView"] = dv
				default:
					return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DEFAULT_VIEW", "默认视图仅支持 gantt|wbs|table|kanban|roadmap")
				}
			}
			if cmd.WarnOverloadPct != nil {
				if *cmd.WarnOverloadPct < 10 || *cmd.WarnOverloadPct > 400 {
					return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "过载告警阈值须在 10..400% 之间")
				}
				rawMap["warnOverloadPct"] = *cmd.WarnOverloadPct
			}
			b, _ := json.Marshal(rawMap)
			prj.SettingsJSON = string(b)
		}

		calendarSwitched := false
		var switchedCal *cpm.BitsetCalendar
		if cmd.CalendarID != nil && *cmd.CalendarID != "" && *cmd.CalendarID != prj.CalendarID {
			// Verify tenant calendar ownership BEFORE executing UPDATE phg_projects (prevents cross-tenant FK oracle P2-4).
			cal, _, cErr := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, *cmd.CalendarID)
			if cErr != nil {
				return cErr
			}
			switchedCal = cal
			prj.CalendarID = *cmd.CalendarID
			calendarSwitched = true
		}

		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_projects
			SET code = ?, name = ?, description = ?, calendar_id = ?, settings_json = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			prj.Code, prj.Name, prj.Description, prj.CalendarID, prj.SettingsJSON, now, rc.TenantID, prj.ID,
		); err != nil {
			if db.IsUniqueConflict(err) {
				return errs.New(CodeDuplicateCode, http.StatusConflict, "WORKSPACE_PROJECT_CODE_EXISTS", "同空间项目代号重复")
			}
			return err
		}

		if calendarSwitched {
			if _, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, switchedCal, cmd.BaseRev); err != nil {
				return err
			}
		} else {
			if err := s.bumpProjectRevInTx(txCtx, tx, rc.TenantID, prj.ID, prj.Rev, now); err != nil {
				return err
			}
		}

		out, err = s.loadProjectInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		if changes := diffProjectFields(prjBefore, out); changes != nil {
			s.publish(txCtx, rc, out.WorkspaceID, out.ID, events.Event{
				Type: events.ProjectUpdated, TargetType: events.TargetProject, TargetID: out.ID, Changes: changes, Payload: projectPayload(out),
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateWBSTableConfig persists WBS table column widths, ordering, visibility and custom column schema inside phg_projects.settings_json.
func (s *DomainService) UpdateWBSTableConfig(ctx context.Context, rc reqctx.RequestContext, projectID string, cfg WBSTableConfig) (*WBSTableConfig, int64, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "task:write"); err != nil {
		return nil, 0, err
	}

	if len(cfg.CustomColumns) > 20 {
		return nil, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TOO_MANY_CUSTOM_COLUMNS", "单个项目最多支持 20 个自定义列")
	}
	cleanCols := make([]WBSCustomColumnDef, 0, len(cfg.CustomColumns))
	seenColIDs := make(map[string]bool, len(cfg.CustomColumns))
	for _, col := range cfg.CustomColumns {
		cid := strings.TrimSpace(col.ID)
		if !customColIDRegex.MatchString(cid) || seenColIDs[cid] {
			return nil, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_CUSTOM_COLUMN_ID", "自定义列标识不合法或重复")
		}
		seenColIDs[cid] = true
		title := strings.TrimSpace(col.Title)
		if utf8.RuneCountInString(title) < 1 || utf8.RuneCountInString(title) > 40 || containsControlOrBidi(title) {
			return nil, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_CUSTOM_COLUMN_TITLE", "自定义列名称须为 1..40 字符且不含非法字符")
		}
		ctype := strings.TrimSpace(strings.ToLower(col.Type))
		switch ctype {
		case "text", "select", "number", "date", "url":
		default:
			return nil, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_CUSTOM_COLUMN_TYPE", "仅支持 text|select|number|date|url 列类型")
		}
		width := col.Width
		if width <= 0 {
			width = 140
		}
		if width < 64 {
			width = 64
		}
		if width > 560 {
			width = 560
		}
		var cleanOpts []WBSCustomColumnOption
		if ctype == "select" {
			if len(col.Options) > 20 {
				return nil, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TOO_MANY_SELECT_OPTIONS", "单选列最多配置 20 个标签选项")
			}
			seenOpt := make(map[string]bool, len(col.Options))
			for _, opt := range col.Options {
				optID := strings.TrimSpace(opt.ID)
				val := strings.TrimSpace(opt.Value)
				lbl := strings.TrimSpace(opt.Label)
				if optID == "" {
					optID = val
				}
				if lbl == "" {
					lbl = optID
				}
				if optID == "" {
					optID = lbl
				}
				if val == "" {
					val = optID
				}
				if utf8.RuneCountInString(optID) < 1 || utf8.RuneCountInString(optID) > 48 || utf8.RuneCountInString(lbl) < 1 || utf8.RuneCountInString(lbl) > 40 || containsControlOrBidi(optID) || containsControlOrBidi(lbl) {
					return nil, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_SELECT_OPTION", "单选标签须为 1..40 字符且不含非法字符")
				}
				if seenOpt[optID] {
					continue
				}
				seenOpt[optID] = true
				clr := strings.TrimSpace(opt.Color)
				if clr != "" && !safeHexColorRegex.MatchString(clr) {
					clr = ""
				}
				bg := strings.TrimSpace(opt.Bg)
				if bg != "" && !safeHexColorRegex.MatchString(bg) {
					bg = ""
				}
				cleanOpts = append(cleanOpts, WBSCustomColumnOption{ID: optID, Value: val, Label: lbl, Color: clr, Bg: bg})
			}
		}
		cleanCols = append(cleanCols, WBSCustomColumnDef{
			ID:      cid,
			Title:   title,
			Type:    ctype,
			Width:   width,
			Options: cleanOpts,
		})
	}

	cleanOrder := make([]string, 0, len(cfg.ColumnOrder))
	seenOrd := make(map[string]bool)
	for _, k := range cfg.ColumnOrder {
		if len(cleanOrder) >= 40 {
			break
		}
		k = strings.TrimSpace(k)
		if k != "" && !seenOrd[k] && !containsControlOrBidi(k) && len(k) <= 48 {
			seenOrd[k] = true
			cleanOrder = append(cleanOrder, k)
		}
	}

	var cleanHiddenPtr *[]string
	if cfg.HiddenColumns != nil {
		cleanHidden := make([]string, 0, len(*cfg.HiddenColumns))
		seenHid := make(map[string]bool)
		for _, k := range *cfg.HiddenColumns {
			if len(cleanHidden) >= 40 {
				break
			}
			k = strings.TrimSpace(k)
			if k != "" && k != "wbs" && k != "title" && !seenHid[k] && !containsControlOrBidi(k) && len(k) <= 48 {
				seenHid[k] = true
				cleanHidden = append(cleanHidden, k)
			}
		}
		cleanHiddenPtr = &cleanHidden
	}

	cleanWidths := make(map[string]int, len(cfg.ColumnWidths))
	for k, w := range cfg.ColumnWidths {
		if len(cleanWidths) >= 40 {
			break
		}
		k = strings.TrimSpace(k)
		if k == "" || containsControlOrBidi(k) || len(k) > 48 {
			continue
		}
		if w < 56 {
			w = 56
		}
		if w > 640 {
			w = 640
		}
		cleanWidths[k] = w
	}

	sanitized := WBSTableConfig{
		CustomColumns: cleanCols,
		ColumnOrder:   cleanOrder,
		HiddenColumns: cleanHiddenPtr,
		ColumnWidths:  cleanWidths,
	}

	var nextRev int64
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		prjSettingsBefore := prj.SettingsJSON
		if err := requireProjectWritable(prj, "编辑 WBS 列配置"); err != nil {
			return err
		}
		var rawMap map[string]any
		_ = json.Unmarshal([]byte(prj.SettingsJSON), &rawMap)
		if rawMap == nil {
			rawMap = make(map[string]any)
		}
		rawMap["wbsTable"] = sanitized

		// Prune orphaned custom values for deleted custom columns so settings_json stays compact.
		if cvRaw, ok := rawMap["wbsCustomValues"].(map[string]any); ok {
			cleanedVals := make(map[string]map[string]string)
			for tid, rowAny := range cvRaw {
				rowMap, ok := rowAny.(map[string]any)
				if !ok {
					continue
				}
				nextRow := make(map[string]string)
				for cid, valAny := range rowMap {
					if !seenColIDs[cid] {
						continue
					}
					if sv, ok := valAny.(string); ok && sv != "" {
						nextRow[cid] = sv
					}
				}
				if len(nextRow) > 0 {
					cleanedVals[tid] = nextRow
				}
			}
			if len(cleanedVals) > 0 {
				rawMap["wbsCustomValues"] = cleanedVals
			} else {
				delete(rawMap, "wbsCustomValues")
			}
		}

		b, err := json.Marshal(rawMap)
		if err != nil {
			return err
		}
		if len(b) > 256*1024 {
			return errs.New(CodeInvalidInput, http.StatusRequestEntityTooLarge, "WBS_SETTINGS_TOO_LARGE", "项目 WBS 自定义字段数据超过安全容量上限")
		}

		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx,
			`UPDATE phg_projects SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(b), now, rc.TenantID, prj.ID,
		); err != nil {
			return err
		}
		if err := s.bumpProjectRevInTx(txCtx, tx, rc.TenantID, prj.ID, prj.Rev, now); err != nil {
			return err
		}
		nextRev = prj.Rev + 1
		prj.Rev = nextRev
		s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type: events.ProjectUpdated, TargetType: events.TargetProject, TargetID: prj.ID,
			Changes: map[string]events.Change{"wbsTableConfig": {Before: ProjectSettingsWhitelist(prjSettingsBefore).WBSTable, After: sanitized}},
			Payload: projectPayload(prj),
		})
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return &sanitized, nextRev, nil
}

// UpdateTaskCustomFields updates custom WBS table cell values for a single task inside phg_projects.settings_json.
func (s *DomainService) UpdateTaskCustomFields(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string, values map[string]string) (map[string]string, int64, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "task:write"); err != nil {
		return nil, 0, err
	}
	if len(values) == 0 || len(values) > 20 {
		return nil, 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_CUSTOM_FIELD_BATCH", "单次须更新 1..20 个自定义字段")
	}

	var updatedRow map[string]string
	var nextRev int64
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "编辑自定义列单元格"); err != nil {
			return err
		}
		var exists int
		if err := tx.QueryRowContext(txCtx,
			`SELECT 1 FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, prj.ID, taskID,
		).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "目标任务不存在")
			}
			return err
		}

		wl := ProjectSettingsWhitelist(prj.SettingsJSON)
		colTypes := make(map[string]WBSCustomColumnDef)
		if wl.WBSTable != nil {
			for _, col := range wl.WBSTable.CustomColumns {
				colTypes[col.ID] = col
			}
		}

		var rawMap map[string]any
		_ = json.Unmarshal([]byte(prj.SettingsJSON), &rawMap)
		if rawMap == nil {
			rawMap = make(map[string]any)
		}

		allVals := make(map[string]map[string]string)
		if existing := wl.WBSCustomValues; existing != nil {
			for tid, m := range existing {
				cp := make(map[string]string, len(m))
				for k, v := range m {
					cp[k] = v
				}
				allVals[tid] = cp
			}
		}
		row := allVals[taskID]
		if row == nil {
			row = make(map[string]string)
		}

		for cid, rawVal := range values {
			colDef, ok := colTypes[cid]
			if !ok {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "UNKNOWN_CUSTOM_COLUMN", "自定义列不存在: "+cid)
			}
			val := strings.TrimSpace(rawVal)
			if val == "" {
				delete(row, cid)
				continue
			}
			if err := ValidateWBSCustomValue(colDef, val); err != nil {
				return err
			}
			row[cid] = val
		}

		if len(row) == 0 {
			delete(allVals, taskID)
		} else {
			allVals[taskID] = row
		}
		if len(allVals) == 0 {
			delete(rawMap, "wbsCustomValues")
		} else {
			rawMap["wbsCustomValues"] = allVals
		}

		b, err := json.Marshal(rawMap)
		if err != nil {
			return err
		}
		if len(b) > 256*1024 {
			return errs.New(CodeInvalidInput, http.StatusRequestEntityTooLarge, "WBS_SETTINGS_TOO_LARGE", "项目 WBS 自定义字段数据超过安全容量上限")
		}

		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx,
			`UPDATE phg_projects SET settings_json = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			string(b), now, rc.TenantID, prj.ID,
		); err != nil {
			return err
		}
		if err := s.bumpProjectRevInTx(txCtx, tx, rc.TenantID, prj.ID, prj.Rev, now); err != nil {
			return err
		}
		nextRev = prj.Rev + 1
		updatedRow = row
		if s.events != nil {
			t, err := s.loadTaskInTx(txCtx, tx, rc.TenantID, prj.ID, taskID)
			if err != nil {
				return err
			}
			s.emitTaskEvent(txCtx, rc, prj, events.TaskUpdated, t, *t, &MutationDelta{NewRev: nextRev}, map[string]events.Change{
				events.TaskFieldCustomFields: {Before: wl.WBSCustomValues[taskID], After: row},
			})
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return updatedRow, nextRev, nil
}

func (s *DomainService) TransitionProjectStatus(ctx context.Context, rc reqctx.RequestContext, cmd TransitionProjectCmd) (*ProjectDTO, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "project:write"); err != nil {
		return nil, err
	}
	target := strings.TrimSpace(cmd.TargetStatus)

	var out ProjectDTO
	var pending error
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "项目版本已变更，请刷新重试").
				WithDetail("currentRev", prj.Rev)
		}
		curr := prj.Status
		if curr == target {
			out = prj
			return nil
		}

		// Validate symmetric 5-state project transition matrix (D02 §3.3).
		allowed := false
		switch curr {
		case ProjectPlanning:
			if target == ProjectCompleted {
				return errs.New(CodeInvalidStatusTransition, http.StatusConflict, "PROJECT_NOT_STARTED", "规划中项目不可跳过启动直接结项")
			}
			allowed = (target == ProjectActive || target == ProjectOnHold || target == ProjectArchived)
		case ProjectActive:
			allowed = (target == ProjectPlanning || target == ProjectOnHold || target == ProjectCompleted || target == ProjectArchived)
		case ProjectOnHold:
			allowed = (target == ProjectPlanning || target == ProjectActive || target == ProjectArchived)
		case ProjectCompleted:
			allowed = (target == ProjectActive || target == ProjectArchived)
		case ProjectArchived:
			allowed = (target == ProjectPlanning || target == ProjectActive || target == ProjectOnHold)
		}
		if !allowed {
			return errs.New(CodeInvalidStatusTransition, http.StatusConflict, "DISALLOWED_PROJECT_TRANSITION", "非法的项目状态流转")
		}

		if curr == ProjectActive && target == ProjectCompleted && !cmd.ForceCompleteUnfinished {
			var openLeafCnt int
			if err := tx.QueryRowContext(txCtx,
				`SELECT COUNT(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND is_summary = 0 AND status NOT IN ('done', 'cancelled')`,
				rc.TenantID, prj.ID).Scan(&openLeafCnt); err != nil {
				return err
			}
			if openLeafCnt > 0 {
				return errs.New(CodeUnfinishedTasksRemain, http.StatusConflict, "OPEN_LEAF_TASKS_EXIST", "仍存在未完成叶任务，请确认强制结项").
					WithDetail("openLeafTaskCount", openLeafCnt)
			}
		}

		// Unarchiving into any non-archived state consumes an active project quota slot!
		if curr == ProjectArchived && target != ProjectArchived {
			if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
				TenantID:        rc.TenantID,
				WorkspaceID:     prj.WorkspaceID,
				Item:            ext.QuotaActiveProjects,
				Delta:           1,
				CurrentOverride: -1,
			}); err != nil {
				return err
			}
		}

		if target == ProjectCompleted {
			if _, gErr := s.requireApproval(txCtx, rc, ext.ApprovalTarget{
				WorkspaceID: prj.WorkspaceID,
				ProjectID:   prj.ID,
				Action:      ext.ApprovalActionProjectComplete,
				TargetType:  "project",
				TargetID:    prj.ID,
				Title:       "项目结项：" + prj.Name,
				Payload:     map[string]any{"forceCompleteUnfinished": cmd.ForceCompleteUnfinished},
			}); gErr != nil {
				if _, ok := ext.AsApprovalPending(gErr); ok {
					// Commit only the approval request; the transition runs when it is approved.
					pending = gErr
					return nil
				}
				return gErr
			}
		}

		now := s.nowMs()
		completedAt := prj.CompletedAtMs
		archivedAt := prj.ArchivedAtMs
		switch target {
		case ProjectCompleted:
			if curr != ProjectArchived || completedAt == nil {
				tCopy := now
				completedAt = &tCopy
			}
			archivedAt = nil
		case ProjectActive, ProjectPlanning, ProjectOnHold:
			completedAt = nil
			archivedAt = nil
		case ProjectArchived:
			tCopy := now
			archivedAt = &tCopy
		}

		res, err := tx.ExecContext(txCtx, `
			UPDATE phg_projects
			SET status = ?, completed_at_ms = ?, archived_at_ms = ?, rev = rev + 1, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND rev = ?`,
			target, nullableInt64(completedAt), nullableInt64(archivedAt), now, rc.TenantID, prj.ID, prj.Rev,
		)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "项目版本并发冲突，请刷新重试")
		}

		if curr == ProjectArchived || target == ProjectArchived {
			if _, err := s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
				TenantID:      rc.TenantID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				KeyID:         rc.KeyID,
				Action:        "project.transition_status",
				RiskLevel:     "L2",
				TargetType:    "project",
				TargetID:      prj.ID,
				RequestID:     rc.RequestID,
				ClientIP:      rc.ClientIP,
				Payload: map[string]any{
					"projectId": prj.ID,
					"oldStatus": curr,
					"newStatus": target,
				},
				CreatedAtMs: now,
			}); err != nil {
				return err
			}
		}

		out, err = s.loadProjectInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		s.publish(txCtx, rc, out.WorkspaceID, out.ID, events.Event{
			Type: events.ProjectStatusChanged, TargetType: events.TargetProject, TargetID: out.ID,
			Changes: map[string]events.Change{"status": {Before: curr, After: target}}, Payload: projectPayload(out),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if pending != nil {
		return nil, pending
	}
	return &out, nil
}

func (s *DomainService) DeleteProject(ctx context.Context, rc reqctx.RequestContext, projectID, confirmToken string) error {
	// The system principal only reaches here when executing an approved project.delete request.
	if rc.PrincipalType != reqctx.PrincipalUserJWT && rc.PrincipalType != reqctx.PrincipalSystem {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "L3_REQUIRES_HUMAN_JWT", "删除项目高危操作仅允许人类登录会话执行")
	}
	prj, err := s.requireProjectPerm(ctx, rc, projectID, "project:write")
	if err != nil {
		return err
	}

	var pending error
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		approved, gErr := s.requireApproval(txCtx, rc, ext.ApprovalTarget{
			WorkspaceID: prj.WorkspaceID,
			ProjectID:   prj.ID,
			Action:      ext.ApprovalActionProjectDelete,
			TargetType:  "project",
			TargetID:    prj.ID,
			Title:       "删除项目：" + prj.Name,
		})
		if gErr != nil {
			if _, ok := ext.AsApprovalPending(gErr); ok {
				// Commit only the approval request; the deletion runs when it is approved.
				pending = gErr
				return nil
			}
			return gErr
		}
		// The finished approval replaces the interactive L3 confirmation; otherwise a human must hold a confirm token.
		if !approved {
			if rc.PrincipalType != reqctx.PrincipalUserJWT {
				return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "L3_REQUIRES_HUMAN_JWT", "删除项目高危操作仅允许人类登录会话执行")
			}
			if strings.TrimSpace(confirmToken) == "" {
				return errs.NewRetryable("PHG_AUTH_CONFIRM_REQUIRED", http.StatusPreconditionRequired, "MISSING_CONFIRM_TOKEN", "删除项目必须携带二次确认令牌")
			}
			if s.confirmVerifier != nil {
				if err := s.confirmVerifier.VerifyAndConsume(txCtx, rc, ext.ConfirmVerifyInput{
					Action:   "project.delete",
					TargetID: projectID,
					RawToken: confirmToken,
				}); err != nil {
					return err
				}
			}
		}
		res, err := tx.ExecContext(txCtx, `DELETE FROM phg_projects WHERE tenant_id = ? AND id = ?`, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
		}
		_, err = s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			Action:        "project.delete",
			RiskLevel:     "L3",
			TargetType:    "project",
			TargetID:      projectID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":   projectID,
				"projectName": prj.Name,
			},
			CreatedAtMs: s.nowMs(),
		})
		if err != nil {
			return err
		}
		s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type: events.ProjectDeleted, TargetType: events.TargetProject, TargetID: prj.ID, Payload: projectPayload(prj),
		})
		return nil
	})
	if err != nil {
		return err
	}
	return pending
}

func (s *DomainService) GetCompactSnapshot(ctx context.Context, rc reqctx.RequestContext, projectID string, opts SnapshotOpts) (*CompactSnapshot, bool, error) {
	prj, err := s.requireProjectPerm(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, false, err
	}
	bslTag := strings.TrimSpace(opts.IncludeBaseline)
	if bslTag == "" {
		bslTag = "none"
	}
	etag := `"` + prj.ID + `:rev:` + itoa64(prj.Rev) + `:bsl:` + bslTag + `"`
	legacyEtag := `"` + prj.ID + `:rev:` + itoa64(prj.Rev) + `"`
	inm := strings.TrimSpace(opts.IfNoneMatch)
	if inm != "" && (inm == etag || (bslTag == "none" && inm == legacyEtag)) {
		return nil, true, nil
	}

	_, calCfg, err := s.loadCompiledCalendar(ctx, rc.TenantID, prj.CalendarID)
	if err != nil {
		return nil, false, err
	}
	milestones, err := s.loadMilestonesRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, false, err
	}
	rawTasks, err := s.loadTasksRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, false, err
	}
	orderedTasks := SortTasksPreOrderWBS(rawTasks)
	deps, err := s.loadDepsRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, false, err
	}
	collabsByTask, err := loadProjectCollaborators(ctx, s.db, rc.TenantID, projectID)
	if err != nil {
		return nil, false, err
	}

	// Build interned user dictionary.
	userIdxByID := make(map[string]int)
	var userIDs []string
	addUserRef := func(uid *string) {
		if uid == nil || *uid == "" {
			return
		}
		if _, ok := userIdxByID[*uid]; !ok {
			userIdxByID[*uid] = len(userIDs)
			userIDs = append(userIDs, *uid)
		}
	}
	for _, m := range milestones {
		addUserRef(m.OwnerID)
	}
	for _, t := range orderedTasks {
		addUserRef(t.AssigneeID)
		for i := range collabsByTask[t.ID] {
			addUserRef(&collabsByTask[t.ID][i].UserID)
		}
	}
	userEntries := s.loadWorkspaceUserDictEntries(ctx, rc.TenantID, prj.WorkspaceID, userIDs)

	mlsIdxByID := make(map[string]int, len(milestones))
	compactMls := make([]CompactMilestoneItem, len(milestones))
	for i, m := range milestones {
		mlsIdxByID[m.ID] = i
		oIdx := -1
		if m.OwnerID != nil && *m.OwnerID != "" {
			if idx, ok := userIdxByID[*m.OwnerID]; ok {
				oIdx = idx
			}
		}
		compactMls[i] = CompactMilestoneItem{
			ID:              m.ID,
			Name:            m.Name,
			Description:     m.Description,
			TargetSlot:      m.TargetSlot,
			PredictedSlot:   m.PredictedSlot,
			Status:          m.Status,
			SortKey:         m.SortKey,
			OwnerIdx:        oIdx,
			DeliverableURLs: m.DeliverableURLs,
		}
	}

	taskIdxByID := make(map[string]int, len(orderedTasks))
	for i, t := range orderedTasks {
		taskIdxByID[t.ID] = i
	}

	anchor := prj.AnchorStartSlot
	taskRows := make([][]any, len(orderedTasks))
	var blockedReasons map[string]string
	for i, t := range orderedTasks {
		if t.Status == StatusBlocked && strings.TrimSpace(t.BlockedReason) != "" {
			if blockedReasons == nil {
				blockedReasons = make(map[string]string)
			}
			blockedReasons[t.ID] = t.BlockedReason
		}
		pIdx := -1
		if t.ParentTaskID != nil && *t.ParentTaskID != "" {
			if idx, ok := taskIdxByID[*t.ParentTaskID]; ok {
				pIdx = idx
			}
		}
		mIdx := -1
		if t.MilestoneID != nil && *t.MilestoneID != "" {
			if idx, ok := mlsIdxByID[*t.MilestoneID]; ok {
				mIdx = idx
			}
		}
		aIdx := -1
		if t.AssigneeID != nil && *t.AssigneeID != "" {
			if idx, ok := userIdxByID[*t.AssigneeID]; ok {
				aIdx = idx
			}
		}
		var cStartOff any
		if t.ConstraintStartSlot >= 0 {
			cStartOff = t.ConstraintStartSlot - anchor
		}
		hasNote := 0
		if t.InternalNote != "" {
			hasNote = 1
		}
		urls := t.DeliverableURLs
		if urls == nil {
			urls = []DeliverableLink{}
		}
		// Capacity covers the optional v10 columns so appending them never reallocates.
		row := append(make([]any, 0, len(SnapshotTaskColumns)),
			t.ID, pIdx, mIdx, t.WBSDepth, t.SortKey, t.KanbanSortKey, t.IsSummary,
			t.Title, StatusToCode(t.Status), PriorityToCode(t.Priority), aIdx, t.AllocationPct, t.DurationHalfDays,
			cStartOff, t.StartSlot-anchor, t.EndSlot-anchor, t.LSSlot-anchor, t.LFSlot-anchor,
			t.TotalFloatHalfDays, t.FreeFloatHalfDays, t.IsCritical, t.ProgressPct, hasNote, urls,
		)
		taskRows[i] = appendSnapshotV10Cols(row, t, anchor, collabsByTask[t.ID], userIdxByID)
	}

	depRows := make([][]any, 0, len(deps))
	for _, d := range deps {
		uIdx, okU := taskIdxByID[d.PredTaskID]
		vIdx, okV := taskIdxByID[d.SuccTaskID]
		if !okU || !okV {
			continue
		}
		depRows = append(depRows, []any{
			d.ID, uIdx, vIdx, DepTypeToCode(d.Type), d.LagHalfDays,
		})
	}

	var activeBsl *CompactActiveBaseline
	wantBslID := ""
	switch opts.IncludeBaseline {
	case "", "active":
		if prj.ActiveBaselineID != nil {
			wantBslID = *prj.ActiveBaselineID
		}
	case "none":
		wantBslID = ""
	default:
		wantBslID = opts.IncludeBaseline
	}
	if wantBslID != "" {
		bslDTO, blob, bErr := s.loadBaselineAndBlob(ctx, rc.TenantID, projectID, wantBslID)
		if bErr == nil {
			offsets := make([][3]int, 0, len(blob.Tasks))
			for _, bt := range blob.Tasks {
				if rowIdx, ok := taskIdxByID[bt.ID]; ok {
					offsets = append(offsets, [3]int{rowIdx, bt.StartSlot - anchor, bt.EndSlot - anchor})
				}
			}
			activeBsl = &CompactActiveBaseline{
				ID:          bslDTO.ID,
				Name:        bslDTO.Name,
				CapturedRev: bslDTO.CapturedRev,
				TaskOffsets: offsets,
			}
		} else if opts.IncludeBaseline != "" && opts.IncludeBaseline != "active" {
			return nil, false, bErr
		}
	}

	actBslIDStr := ""
	if prj.ActiveBaselineID != nil {
		actBslIDStr = *prj.ActiveBaselineID
	}

	snap := &CompactSnapshot{
		SchemaVersion: 1,
		Project: CompactProjectHeader{
			ID:               prj.ID,
			WorkspaceID:      prj.WorkspaceID,
			Code:             prj.Code,
			Name:             prj.Name,
			Description:      prj.Description,
			Status:           prj.Status,
			HealthStatus:     prj.HealthStatus,
			HealthScore:      prj.HealthScore,
			AnchorStartSlot:  prj.AnchorStartSlot,
			CalcStartSlot:    prj.CalcStartSlot,
			CalcEndSlot:      prj.CalcEndSlot,
			ProgressPct:      prj.ProgressPct,
			ActiveBaselineID: actBslIDStr,
			Rev:              prj.Rev,
			Settings:         ProjectSettingsWhitelist(prj.SettingsJSON), // Physically strips webhooks!
		},
		Calendar: CompactCalendarHeader{
			ID:           calCfg.ID,
			Name:         calCfg.Name,
			WorkweekMask: calCfg.WorkweekMask,
			Timezone:     calCfg.TimezoneIANA,
			Overrides:    calCfg.Overrides,
		},
		Dicts: CompactDicts{
			Users:        userEntries,
			StatusEnum:   SnapshotStatusEnum,
			PriorityEnum: SnapshotPriorityEnum,
			DepTypeEnum:  SnapshotDepTypeEnum,
			ItemTypeEnum: SnapshotItemTypeEnum,
		},
		Milestones: compactMls,
		Tasks: CompactTable{
			Cols: SnapshotTaskColumns,
			Rows: taskRows,
		},
		Deps: CompactTable{
			Cols: SnapshotDepColumns,
			Rows: depRows,
		},
		ActiveBaseline: activeBsl,
		BlockedReasons: blockedReasons,
	}
	return snap, false, nil
}

// ============================================================================
// Baselines, Workload Heatmap & CSV Streaming
// ============================================================================

func (s *DomainService) ListBaselines(ctx context.Context, rc reqctx.RequestContext, projectID string) ([]BaselineDTO, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "project:read"); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, name, note, captured_rev, project_start_slot, project_end_slot,
		       task_count, milestone_count, captured_by, created_at_ms, updated_at_ms
		FROM phg_baselines
		WHERE tenant_id = ? AND project_id = ?
		ORDER BY created_at_ms DESC, id DESC`, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]BaselineDTO, 0)
	for rows.Next() {
		var b BaselineDTO
		if err := rows.Scan(&b.ID, &b.ProjectID, &b.Name, &b.Note, &b.CapturedRev, &b.ProjectStartSlot, &b.ProjectEndSlot,
			&b.TaskCount, &b.MilestoneCount, &b.CapturedBy, &b.CreatedAtMs, &b.UpdatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *DomainService) CaptureBaseline(ctx context.Context, rc reqctx.RequestContext, cmd CaptureBaselineCmd) (*BaselineDTO, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "baseline:write"); err != nil {
		return nil, err
	}
	fp := hashJSON(cmd)
	if cached, hit, err := s.checkIdempotency(rc, "baseline.capture", cmd.IdempotencyKey, fp); err != nil {
		return nil, err
	} else if hit {
		cp := *(cached.(*BaselineDTO))
		return &cp, nil
	}

	name := strings.TrimSpace(cmd.Name)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 80 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_BASELINE_NAME", "基线名称长度须在 1..80 字符之间")
	}

	var bsl *BaselineDTO
	var pending error
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "新增基线"); err != nil {
			return err
		}
		// Only replacing an existing active baseline is a re-baseline; a first or side snapshot is not governed.
		if cmd.SetAsActive && prj.ActiveBaselineID != nil && *prj.ActiveBaselineID != "" {
			if _, gErr := s.requireApproval(txCtx, rc, ext.ApprovalTarget{
				WorkspaceID: prj.WorkspaceID,
				ProjectID:   prj.ID,
				Action:      ext.ApprovalActionBaselineReset,
				TargetType:  "baseline",
				TargetID:    prj.ID,
				Title:       "重设基线：" + name,
				Summary:     strings.TrimSpace(cmd.Note),
				Payload:     map[string]any{"name": name, "note": strings.TrimSpace(cmd.Note), "setAsActive": true},
			}); gErr != nil {
				if _, ok := ext.AsApprovalPending(gErr); ok {
					// Commit only the approval request; the baseline is captured when it is approved.
					pending = gErr
					return nil
				}
				return gErr
			}
		}
		now := s.nowMs()
		captured, err := s.captureBaselineInTx(txCtx, tx, rc, prj.ID, name, strings.TrimSpace(cmd.Note), cmd.SetAsActive, now)
		if err != nil {
			return err
		}
		if err := s.bumpProjectRevInTx(txCtx, tx, rc.TenantID, prj.ID, prj.Rev, now); err != nil {
			return err
		}
		_, err = s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "baseline.capture",
			RiskLevel:     "L1",
			TargetType:    "baseline",
			TargetID:      captured.ID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":   prj.ID,
				"baselineId":  captured.ID,
				"capturedRev": captured.CapturedRev,
			},
			CreatedAtMs: now,
		})
		bsl = captured
		if err != nil {
			return err
		}
		s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type: events.BaselineCaptured, TargetType: events.TargetBaseline, TargetID: captured.ID,
			Payload: events.BaselinePayload{BaselineID: captured.ID, Name: captured.Name, CapturedRev: captured.CapturedRev, SetAsActive: cmd.SetAsActive},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if pending != nil {
		return nil, pending
	}
	s.storeIdempotency(rc, "baseline.capture", cmd.IdempotencyKey, fp, bsl)
	return bsl, nil
}

func (s *DomainService) ComputeBaselineDiff(ctx context.Context, rc reqctx.RequestContext, projectID, baselineID string) (*BaselineDiffReport, error) {
	prj, err := s.requireProjectPerm(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, err
	}
	bslDTO, blob, err := s.loadBaselineAndBlob(ctx, rc.TenantID, projectID, baselineID)
	if err != nil {
		return nil, err
	}
	cal, _, err := s.loadCompiledCalendar(ctx, rc.TenantID, prj.CalendarID)
	if err != nil {
		return nil, err
	}
	tasks, err := s.loadTasksRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	orderedTasks := SortTasksPreOrderWBS(tasks)
	milestones, err := s.loadMilestonesRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	return ComputeGhostDiffPure(bslDTO, blob, prj, orderedTasks, milestones, cal), nil
}

func (s *DomainService) DeleteBaseline(ctx context.Context, rc reqctx.RequestContext, projectID, baselineID string) error {
	// Per D02 §5.1: baseline.delete requires admin+ AND baseline:write scope.
	prj, role, err := s.requireProjectPermWithRole(ctx, rc, projectID, "baseline:write")
	if err != nil {
		return err
	}
	if role != "owner" && role != "admin" && role != "manager" {
		return errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "删除计划基线需要项目负责人或空间管理员权限")
	}

	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		curPrj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(curPrj, "删除基线"); err != nil {
			return err
		}
		res, err := tx.ExecContext(txCtx, `DELETE FROM phg_baselines WHERE tenant_id = ? AND project_id = ? AND id = ?`, rc.TenantID, projectID, baselineID)
		if err != nil {
			return err
		}
		aff, _ := res.RowsAffected()
		if aff == 0 {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "BASELINE_NOT_FOUND", "基线不存在")
		}

		now := s.nowMs()
		if curPrj.ActiveBaselineID != nil && *curPrj.ActiveBaselineID == baselineID {
			var fallbackID sql.NullString
			_ = tx.QueryRowContext(txCtx,
				`SELECT id FROM phg_baselines WHERE tenant_id = ? AND project_id = ? ORDER BY created_at_ms DESC LIMIT 1`,
				rc.TenantID, projectID).Scan(&fallbackID)
			var nextActive any
			if fallbackID.Valid {
				nextActive = fallbackID.String
			}
			if _, err := tx.ExecContext(txCtx, `UPDATE phg_projects SET active_baseline_id = ?, rev = rev + 1, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
				nextActive, now, rc.TenantID, projectID); err != nil {
				return err
			}
		} else {
			if err := s.bumpProjectRevInTx(txCtx, tx, rc.TenantID, projectID, curPrj.Rev, now); err != nil {
				return err
			}
		}
		_, err = s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "baseline.delete",
			RiskLevel:     "L1",
			TargetType:    "baseline",
			TargetID:      baselineID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"projectId": projectID, "baselineId": baselineID},
			CreatedAtMs:   now,
		})
		if err != nil {
			return err
		}
		s.publish(txCtx, rc, curPrj.WorkspaceID, curPrj.ID, events.Event{
			Type: events.BaselineDeleted, TargetType: events.TargetBaseline, TargetID: baselineID,
			Payload: events.BaselinePayload{BaselineID: baselineID},
		})
		return nil
	})
}

func (s *DomainService) ComputeWorkloadHeatmap(ctx context.Context, rc reqctx.RequestContext, projectID string, fromSlot, toSlot int) (*WorkloadReport, error) {
	prj, err := s.requireProjectPerm(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, err
	}
	if fromSlot < 0 || toSlot <= fromSlot || toSlot > cpm.MaxSlots || (toSlot-fromSlot) > 1460 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "HEATMAP_WINDOW_TOO_WIDE", "负载热力查询区间须满足 0 < toSlot - fromSlot <= 1460")
	}
	cal, _, err := s.loadCompiledCalendar(ctx, rc.TenantID, prj.CalendarID)
	if err != nil {
		return nil, err
	}
	tasks, err := s.loadTasksRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	settings := ProjectSettingsWhitelist(prj.SettingsJSON)
	userNames := s.loadWorkspaceUserNameMap(ctx, rc.TenantID, prj.WorkspaceID)
	return ComputeWorkloadHeatmapPure(tasks, userNames, cal, fromSlot, toSlot, settings.WarnOverloadPct), nil
}

func (s *DomainService) ExportCSVStream(ctx context.Context, rc reqctx.RequestContext, projectID string, includeInternalNote bool, w io.Writer) error {
	prj, role, err := s.requireProjectPermWithRole(ctx, rc, projectID, "export:read")
	if err != nil {
		return err
	}
	// Enforce P1-3: viewer/commenter roles and read-only keys lacking task:write cannot export internal_note or raw PII emails.
	allowSensitive := role != "viewer" && role != "commenter" && (!rc.IsKeyOrAgent() || rc.HasScope("task:write"))
	if !allowSensitive {
		includeInternalNote = false
	}
	milestones, err := s.loadMilestonesRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return err
	}
	mlsNameByID := make(map[string]string, len(milestones))
	for _, m := range milestones {
		mlsNameByID[m.ID] = m.Name
	}

	rawTasks, err := s.loadTasksRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return err
	}
	ordered := SortTasksPreOrderWBS(rawTasks)
	wbsCodes := ComputeWBSCodes(ordered)
	wbsByTaskID := make(map[string]string, len(ordered))
	for i, t := range ordered {
		wbsByTaskID[t.ID] = wbsCodes[i]
	}

	deps, err := s.loadDepsRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return err
	}
	var assigneeLabelByUserID map[string]string
	if allowSensitive {
		assigneeLabelByUserID = s.loadWorkspaceUserEmailMap(ctx, rc.TenantID, prj.WorkspaceID)
	} else {
		assigneeLabelByUserID = s.loadWorkspaceUserNameMap(ctx, rc.TenantID, prj.WorkspaceID)
	}

	cw, err := writeUTF8BOMCSVHeader(w, includeInternalNote)
	if err != nil {
		return err
	}
	for i, t := range ordered {
		startStr := ""
		if t.IsSummary == 0 && t.ConstraintStartSlot >= 0 {
			iso, half := cpm.SlotToISODate(t.ConstraintStartSlot)
			if half == "PM" {
				startStr = iso + " PM"
			} else {
				startStr = iso
			}
		}
		email := ""
		if t.AssigneeID != nil && *t.AssigneeID != "" {
			email = assigneeLabelByUserID[*t.AssigneeID]
		}
		mlsName := ""
		if t.MilestoneID != nil && *t.MilestoneID != "" {
			mlsName = mlsNameByID[*t.MilestoneID]
		}
		preds := formatPredecessorsCell(t.ID, deps, wbsByTaskID)
		urls := formatDeliverableLinksCSV(t.DeliverableURLs)

		row := []string{
			SanitizeCSVCell(wbsCodes[i]),
			SanitizeCSVCell(t.Title),
			SanitizeCSVCell(t.Status),
			SanitizeCSVCell(t.Priority),
			formatHalfDaysAsDays(t.DurationHalfDays),
			SanitizeCSVCell(startStr),
			SanitizeCSVCell(preds),
			SanitizeCSVCell(email),
			SanitizeCSVCell(urls),
			SanitizeCSVCell(mlsName),
		}
		if includeInternalNote {
			row = append(row, SanitizeCSVCell(t.InternalNote))
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func (s *DomainService) ImportCSVStream(ctx context.Context, rc reqctx.RequestContext, projectID string, r io.Reader, dryRun bool, confirmToken string) (*ImportResult, error) {
	reqScope := "task:write"
	if dryRun {
		reqScope = "project:read"
	}
	prj, err := s.requireProjectPerm(ctx, rc, projectID, reqScope)
	if err != nil {
		return nil, err
	}
	if !dryRun {
		if err := requireProjectWritable(prj, "导入任务"); err != nil {
			return nil, err
		}
	}

	rawBytes, err := readBoundedUTF8CSV(r)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawBytes)
	paramsHash := hex.EncodeToString(sum[:])

	cr := csv.NewReader(bytes.NewReader(rawBytes))
	cr.LazyQuotes = false
	cr.FieldsPerRecord = -1

	headerRow, err := cr.Read()
	if err != nil {
		return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "MISSING_REQUIRED_HEADER", "CSV 文件缺少表头行")
	}
	colIdx := make(map[string]int, len(headerRow))
	headerAliases := map[string]string{
		"wbs编码":   "wbs_code",
		"任务标题":    "title",
		"标题":      "title",
		"状态":      "status",
		"优先级":     "priority",
		"工期(天)":   "duration_days",
		"工期":      "duration_days",
		"开始日期":    "start_date",
		"进度(%)":   "progress_pct",
		"前置依赖":    "predecessors",
		"里程碑":     "milestone",
		"负责人":     "assignee_email",
		"内部备注":    "internal_note",
	}
	for idx, h := range headerRow {
		k := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\uFEFF")))
		colIdx[k] = idx
		if mapped, ok := headerAliases[k]; ok {
			if _, exists := colIdx[mapped]; !exists {
				colIdx[mapped] = idx
			}
		}
	}
	_, hasWBS := colIdx["wbs_code"]
	_, hasTitle := colIdx["title"]
	if !hasWBS || !hasTitle {
		return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "MISSING_REQUIRED_HEADER", "CSV 表头必须包含 wbs_code 与 title 列")
	}

	userIDByEmail := s.loadWorkspaceUserIDByEmailMap(ctx, rc.TenantID, prj.WorkspaceID)

	type stagedCSVTask struct {
		rowNum        int
		wbsCode       string
		depth         int
		parentStaged  int // -1 for root
		title         string
		status        string
		priority      string
		durHalfDays   int
		cStartSlot    int
		assigneeID    *string
		urls          []DeliverableLink
		milestoneName string
		internalNote  string
		preds         []parsedPredSpec
	}

	var staged []stagedCSVTask
	wbsToStagedIdx := make(map[string]int)
	ancStack := [5]int{-1, -1, -1, -1, -1}

	rowNum := 1
	for {
		rec, rErr := cr.Read()
		if rErr == io.EOF {
			break
		}
		rowNum++
		if rErr != nil {
			return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "MALFORMED_CSV_ROW", "CSV 行格式解析失败").
				WithDetail("rowNumber", rowNum)
		}
		for _, cell := range rec {
			if len(cell) > 4096 {
				return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "CELL_TOO_LONG", "CSV 单个单元格超过 4096 字节上限").
					WithDetail("rowNumber", rowNum)
			}
		}
		getCell := func(name string) string {
			i, ok := colIdx[name]
			if !ok || i >= len(rec) {
				return ""
			}
			return strings.TrimSpace(rec[i])
		}

		wbsRaw := strings.TrimPrefix(getCell("wbs_code"), "'")
		titleRaw := getCell("title")
		// Unescape single leading quote only if followed by an OWASP trigger byte so round-tripped titles stay clean.
		if len(titleRaw) >= 2 && titleRaw[0] == '\'' {
			rest := strings.TrimLeft(titleRaw[1:], " ")
			if len(rest) > 0 && isFormulaTriggerByte(rest[0]) {
				titleRaw = titleRaw[1:]
			}
		}
		if wbsRaw == "" && titleRaw == "" {
			continue
		}
		if wbsRaw == "" || utf8.RuneCountInString(titleRaw) < 1 || utf8.RuneCountInString(titleRaw) > 200 {
			return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_TITLE_OR_WBS", "wbs_code 不能为空且 title 长度须在 1..200 之间").
				WithDetail("rowNumber", rowNum)
		}
		if _, dup := wbsToStagedIdx[wbsRaw]; dup {
			return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "DUPLICATE_WBS_CODE", "CSV 内存在重复的 wbs_code").
				WithDetail("rowNumber", rowNum)
		}

		segments := strings.Split(wbsRaw, ".")
		depth := len(segments)
		if depth > 5 {
			return nil, errs.New(CodeWBSDepthExceeded, http.StatusUnprocessableEntity, "MAX_WBS_DEPTH_5_EXCEEDED", "WBS 大纲层级不能超过 5 层").
				WithDetail("rowNumber", rowNum)
		}
		for _, seg := range segments {
			nVal, nErr := strconv.Atoi(seg)
			if nErr != nil || nVal <= 0 {
				return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_WBS_CODE", "wbs_code 各级编号必须为正整数").
					WithDetail("rowNumber", rowNum)
			}
		}
		parentStaged := -1
		if depth > 1 {
			parentStaged = ancStack[depth-2]
			if parentStaged < 0 {
				return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "ORPHAN_WBS_CODE", "WBS 大纲号存在断层跳级，未找到上级父节点").
					WithDetail("rowNumber", rowNum)
			}
		}

		statusStr := strings.ToLower(strings.TrimPrefix(getCell("status"), "'"))
		if statusStr == "" {
			statusStr = StatusTodo
		}
		if StatusToCode(statusStr) < 0 {
			return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_STATUS", "非法的任务状态值").
				WithDetail("rowNumber", rowNum)
		}

		prioStr := strings.ToLower(strings.TrimPrefix(getCell("priority"), "'"))
		if prioStr == "" {
			prioStr = PriorityMedium
		}
		if PriorityToCode(prioStr) < 0 {
			return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_PRIORITY", "非法的任务优先级").
				WithDetail("rowNumber", rowNum)
		}

		durHalfDays, err := parseHalfDaysFromDaysString(getCell("duration_days"), rowNum)
		if err != nil {
			return nil, err
		}

		cStart := -1
		startDateRaw := strings.TrimPrefix(getCell("start_date"), "'")
		if startDateRaw != "" {
			fields := strings.Fields(startDateRaw)
			half := "AM"
			if len(fields) >= 2 {
				half = fields[1]
			}
			slotVal, sErr := cpm.ISODateToSlot(fields[0], half)
			if sErr != nil {
				return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "INVALID_START_DATE", "start_date 日期格式不合法").
					WithDetail("rowNumber", rowNum)
			}
			cStart = slotVal
		}

		preds, err := parsePredecessorsCell(getCell("predecessors"), rowNum)
		if err != nil {
			return nil, err
		}

		links, err := parseDeliverableLinksCSV(getCell("deliverable_urls"), rowNum)
		if err != nil {
			return nil, err
		}

		var assigneePtr *string
		if email := strings.ToLower(strings.TrimPrefix(getCell("assignee_email"), "'")); email != "" {
			if uid, ok := userIDByEmail[email]; ok {
				uidCopy := uid
				assigneePtr = &uidCopy
			}
		}

		myIdx := len(staged)
		ancStack[depth-1] = myIdx
		for k := depth; k < 5; k++ {
			ancStack[k] = -1
		}
		wbsToStagedIdx[wbsRaw] = myIdx
		staged = append(staged, stagedCSVTask{
			rowNum:        rowNum,
			wbsCode:       wbsRaw,
			depth:         depth,
			parentStaged:  parentStaged,
			title:         titleRaw,
			status:        statusStr,
			priority:      prioStr,
			durHalfDays:   durHalfDays,
			cStartSlot:    cStart,
			assigneeID:    assigneePtr,
			urls:          links,
			milestoneName: strings.TrimPrefix(getCell("milestone"), "'"),
			internalNote:  strings.TrimPrefix(getCell("internal_note"), "'"),
			preds:         preds,
		})
	}

	if len(staged) == 0 {
		return &ImportResult{
			DryRun:               dryRun,
			ProjectStartSlot:     prj.CalcStartSlot,
			ProjectEndSlot:       prj.CalcEndSlot,
			CriticalTaskCount:    prj.CriticalTaskCount,
			ConfirmParamsHashHex: paramsHash,
		}, nil
	}

	cal, _, err := s.loadCompiledCalendar(ctx, rc.TenantID, prj.CalendarID)
	if err != nil {
		return nil, err
	}
	existingTasks, err := s.loadTasksRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	existingDeps, err := s.loadDepsRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	existingMilestones, err := s.loadMilestonesRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}

	// Build candidate in-memory task & dependency set for CPM validation!
	newIDs := make([]string, len(staged))
	for i := range staged {
		tid, gErr := s.idGen.New(id.PrefixTask)
		if gErr != nil {
			return nil, gErr
		}
		newIDs[i] = tid
	}

	// Assign uniform 2-3 char sort_keys per sibling parent group and kanban_sort_keys per status column (D02 §6.5.2 & T-11).
	siblingGroups := make(map[string][]int)
	for i, st := range staged {
		pKey := "__ROOT__"
		if st.parentStaged >= 0 {
			pKey = newIDs[st.parentStaged]
		}
		siblingGroups[pKey] = append(siblingGroups[pKey], i)
	}
	// If project already has root tasks, step after max root sortKey; if blank project, use pure uniform 2-char keys!
	hasExistingRoot := false
	maxExistingRootKey := ""
	existingKanbanMax := make(map[string]string)
	for _, et := range existingTasks {
		if et.ParentTaskID == nil || *et.ParentTaskID == "" {
			hasExistingRoot = true
			if et.SortKey > maxExistingRootKey {
				maxExistingRootKey = et.SortKey
			}
		}
		if et.KanbanSortKey > existingKanbanMax[et.Status] {
			existingKanbanMax[et.Status] = et.KanbanSortKey
		}
	}

	assignedSortKey := make([]string, len(staged))
	for pKey, idxs := range siblingGroups {
		if pKey == "__ROOT__" && hasExistingRoot {
			curr := maxExistingRootKey
			for _, idx := range idxs {
				curr, _ = GenerateKeyBetween(curr, "")
				assignedSortKey[idx] = curr
			}
		} else {
			uKeys := GenerateBulkUniformKeys(len(idxs))
			for k, idx := range idxs {
				assignedSortKey[idx] = uKeys[k]
			}
		}
	}

	mlsIDByName := make(map[string]string, len(existingMilestones))
	maxMlsKey := ""
	for _, em := range existingMilestones {
		mlsIDByName[em.Name] = em.ID
		if em.SortKey > maxMlsKey {
			maxMlsKey = em.SortKey
		}
	}
	var newMilestones []*Milestone
	now := s.nowMs()
	for _, st := range staged {
		if st.milestoneName == "" {
			continue
		}
		if _, ok := mlsIDByName[st.milestoneName]; !ok {
			mid, gErr := s.idGen.New(id.PrefixMilestone)
			if gErr != nil {
				return nil, gErr
			}
			maxMlsKey, _ = GenerateKeyBetween(maxMlsKey, "")
			mlsIDByName[st.milestoneName] = mid
			newM := &Milestone{
				ID:            mid,
				TenantID:      rc.TenantID,
				ProjectID:     projectID,
				Name:          st.milestoneName,
				TargetSlot:    prj.AnchorStartSlot + 20,
				PredictedSlot: prj.AnchorStartSlot + 20,
				Status:        MilestoneUpcoming,
				SortKey:       maxMlsKey,
				CreatedAtMs:   now,
				UpdatedAtMs:   now,
			}
			newMilestones = append(newMilestones, newM)
		}
	}

	newTasks := make([]*Task, len(staged))
	for i, st := range staged {
		var pPtr *string
		if st.parentStaged >= 0 {
			pid := newIDs[st.parentStaged]
			pPtr = &pid
		}
		var mPtr *string
		if st.milestoneName != "" {
			mid := mlsIDByName[st.milestoneName]
			mPtr = &mid
		}
		var compAt *int64
		pct := 0
		if st.status == StatusDone {
			pct = 100
			tCopy := now
			compAt = &tCopy
		}
		newTasks[i] = &Task{
			ID:                  newIDs[i],
			TenantID:            rc.TenantID,
			ProjectID:           projectID,
			ParentTaskID:        pPtr,
			MilestoneID:         mPtr,
			WBSDepth:            st.depth,
			SortKey:             assignedSortKey[i],
			Title:               st.title,
			Status:              st.status,
			Priority:            st.priority,
			AssigneeID:          st.assigneeID,
			AllocationPct:       100,
			DurationHalfDays:    st.durHalfDays,
			ConstraintStartSlot: st.cStartSlot,
			ProgressPct:         pct,
			InternalNote:        st.internalNote,
			DeliverableURLs:     st.urls,
			CreatedBy:           rc.ActorID,
			CompletedAtMs:       compAt,
			CreatedAtMs:         now,
			UpdatedAtMs:         now,
		}
	}

	var newDeps []cpm.DependencyEdge
	seenPairs := make(map[[2]string]bool)
	for i, st := range staged {
		for _, ps := range st.preds {
			predIdx, ok := wbsToStagedIdx[ps.predWBS]
			if !ok {
				return nil, errs.New(CodeCSVMalformed, http.StatusUnprocessableEntity, "UNKNOWN_PREDECESSOR_WBS", "前置任务 WBS 编码不存在").
					WithDetail("rowNumber", st.rowNum).
					WithDetail("predWbs", ps.predWBS)
			}
			pair := [2]string{newIDs[predIdx], newIDs[i]}
			if seenPairs[pair] {
				continue
			}
			seenPairs[pair] = true
			did, gErr := s.idGen.New(id.PrefixDep)
			if gErr != nil {
				return nil, gErr
			}
			newDeps = append(newDeps, cpm.DependencyEdge{
				ID:          did,
				PredTaskID:  pair[0],
				SuccTaskID:  pair[1],
				Type:        ps.depType,
				LagHalfDays: ps.lagHalfDays,
			})
		}
	}

	allTasks := make([]*Task, 0, len(existingTasks)+len(newTasks))
	allTasks = append(allTasks, existingTasks...)
	allTasks = append(allTasks, newTasks...)
	allTasks = SortTasksPreOrderWBS(allTasks)

	allDeps := make([]cpm.DependencyEdge, 0, len(existingDeps)+len(newDeps))
	allDeps = append(allDeps, existingDeps...)
	allDeps = append(allDeps, newDeps...)

	solvedRes, err := solveAndRollupTasks(cal, prj.AnchorStartSlot, allTasks, allDeps)
	if err != nil {
		return nil, err
	}

	// Assign kanban_sort_key AFTER RollupWBS (since summary tasks derive their status during RollupWBS!).
	statusGroups := make(map[string][]*Task)
	for _, nt := range newTasks {
		statusGroups[nt.Status] = append(statusGroups[nt.Status], nt)
	}
	for stName, grp := range statusGroups {
		if prevMax := existingKanbanMax[stName]; prevMax != "" {
			curr := prevMax
			for _, nt := range grp {
				curr, _ = GenerateKeyBetween(curr, "")
				nt.KanbanSortKey = curr
			}
		} else {
			uKeys := GenerateBulkUniformKeys(len(grp))
			for k, nt := range grp {
				nt.KanbanSortKey = uKeys[k]
			}
		}
	}

	allMls := make([]*Milestone, 0, len(existingMilestones)+len(newMilestones))
	allMls = append(allMls, existingMilestones...)
	allMls = append(allMls, newMilestones...)
	RecomputeMilestones(allMls, allTasks, s.currentEvalSlot())
	for _, nm := range newMilestones {
		// Anchor newly synthesized CSV milestone targetSlot to its initial predictedSlot so imported clean plans start on_track.
		nm.TargetSlot = nm.PredictedSlot
		nm.Status = MilestoneUpcoming
	}

	preview := &ImportResult{
		DryRun:               dryRun,
		ImportedTaskCount:    len(newTasks),
		ImportedDepCount:     len(newDeps),
		ProjectStartSlot:     solvedRes.ProjectStartSlot,
		ProjectEndSlot:       solvedRes.ProjectEndSlot,
		CriticalTaskCount:    len(solvedRes.CriticalTaskIDs),
		CriticalTaskPreview:  solvedRes.CriticalTaskIDs,
		ConfirmParamsHashHex: paramsHash,
	}
	if dryRun {
		return preview, nil
	}

	// L2 Gate for > 3 imported rows (D02 §6.5.2 & SEC-07 & X-08)!
	if len(newTasks) > 3 && strings.TrimSpace(confirmToken) == "" {
		return nil, errs.NewRetryable(CodeConfirmRequired, http.StatusPreconditionRequired, "BATCH_IMPORT_EXCEEDS_L1_THRESHOLD", "批量导入超过 3 条任务，请先确认影响面预览并携带确认令牌").
			WithDetail("dryRunSummary", preview).
			WithDetail("paramsHash", paramsHash)
	}

	var newRev int64
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		curPrj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(curPrj, "导入任务"); err != nil {
			return err
		}
		if len(newTasks) > 3 && s.confirmVerifier != nil {
			if err := s.confirmVerifier.VerifyAndConsume(txCtx, rc, ext.ConfirmVerifyInput{
				Action:     "project.import_csv",
				TargetID:   projectID,
				ParamsHash: paramsHash,
				RawToken:   confirmToken,
			}); err != nil {
				return err
			}
		}
		if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     curPrj.WorkspaceID,
			ProjectID:       projectID,
			Item:            ext.QuotaTasksPerProject,
			Delta:           len(newTasks),
			CurrentOverride: -1,
		}); err != nil {
			return err
		}

		for _, nm := range newMilestones {
			if err := insertMilestoneRowInTx(txCtx, tx, nm); err != nil {
				return err
			}
		}
		// Insert newTasks in ascending WBSDepth order for FK safety.
		sortedInsert := slices.Clone(newTasks)
		slices.SortFunc(sortedInsert, func(a, b *Task) int {
			if a.WBSDepth != b.WBSDepth {
				return a.WBSDepth - b.WBSDepth
			}
			return strings.Compare(a.ID, b.ID)
		})
		for _, nt := range sortedInsert {
			if err := insertTaskRowInTx(txCtx, tx, nt); err != nil {
				return err
			}
		}
		for _, nd := range newDeps {
			if err := insertDepRowInTx(txCtx, tx, rc.TenantID, projectID, nd, now); err != nil {
				return err
			}
		}
		// Update existing tasks & milestones whose schedule/rollup changed, plus project summary header.
		delta, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, projectID, cal, nil)
		if err != nil {
			return err
		}
		if err := s.checkCrossDepCyclesInTx(txCtx, tx, rc.TenantID, curPrj, newDeps); err != nil {
			return err
		}
		newRev = delta.NewRev

		riskLvl := "L1"
		if len(newTasks) > 3 {
			riskLvl = "L2"
		}
		_, err = s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "project.import_csv",
			RiskLevel:     riskLvl,
			TargetType:    "project",
			TargetID:      projectID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":         projectID,
				"importedTaskCount": len(newTasks),
			},
			CreatedAtMs: now,
		})
		if err != nil {
			return err
		}
		imported := events.ImportPayload{Format: "csv", CreatedDepCount: len(newDeps), NewRev: newRev, CreatedTaskIDs: make([]string, 0, len(newTasks))}
		for _, nt := range newTasks {
			imported.CreatedTaskIDs = append(imported.CreatedTaskIDs, nt.ID)
		}
		for _, nm := range newMilestones {
			imported.CreatedMlsIDs = append(imported.CreatedMlsIDs, nm.ID)
		}
		s.publish(txCtx, rc, curPrj.WorkspaceID, curPrj.ID, events.Event{
			Type: events.ProjectImported, TargetType: events.TargetProject, TargetID: curPrj.ID, Payload: imported,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	preview.NewRev = newRev
	return preview, nil
}

// projectTimezone is the wall clock a bare "start today" anchor is resolved in. The tenant
// calendars are all Asia/Shanghai, and slot 0 falls on that same zone's civil date.
func projectTimezone() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.UTC
}
