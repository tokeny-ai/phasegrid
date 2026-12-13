package project

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/id"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

func roleAllowsScope(role, scope string) bool {
	switch scope {
	case "workspace:read", "project:read", "task:read", "export:read":
		return role == "viewer" || role == "commenter" || role == "editor" || role == "manager" || role == "member" || role == "admin" || role == "owner"
	case "comment:write", "timesheet:write":
		return role == "commenter" || role == "editor" || role == "manager" || role == "member" || role == "admin" || role == "owner"
	case "task:write", "baseline:write", "ai:invoke", "mcp:invoke":
		return role == "editor" || role == "manager" || role == "member" || role == "admin" || role == "owner"
	case "project:write", "portal:manage", "portal:write":
		return role == "manager" || role == "admin" || role == "owner"
	case "workspace:admin":
		return role == "admin" || role == "owner"
	case "tenant:owner":
		return role == "owner"
	default:
		return false
	}
}

func keyAllowsScope(rc reqctx.RequestContext, requiredScope string) bool {
	if rc.HasScope(requiredScope) {
		return true
	}
	// Existing API keys minted with task:write implicitly cover finer-grained comment:write and timesheet:write.
	if (requiredScope == "comment:write" || requiredScope == "timesheet:write") && rc.HasScope("task:write") {
		return true
	}
	return false
}

func requireProjectWritable(prj ProjectDTO, verb string) error {
	if prj.Status == ProjectArchived {
		return errs.New(CodeArchivedReadonly, http.StatusConflict, "PROJECT_IS_ARCHIVED", "归档项目不可"+verb)
	}
	if prj.Status == ProjectCompleted {
		return errs.New(CodeCompletedReadonly, http.StatusConflict, "PROJECT_IS_COMPLETED", "已结项项目请先恢复为推进中后再"+verb)
	}
	return nil
}

func (s *DomainService) lookupMemberRole(ctx context.Context, tenantID, workspaceID, actorID string) (string, error) {
	var role string
	err := s.db.QueryRowContext(ctx,
		`SELECT role FROM phg_workspace_members WHERE tenant_id = ? AND workspace_id = ? AND user_id = ?`,
		tenantID, workspaceID, actorID).Scan(&role)
	if errors.Is(err, db.ErrNoRows) {
		return "", nil
	}
	return role, err
}

func (s *DomainService) authorizeWorkspace(ctx context.Context, rc reqctx.RequestContext, workspaceID, requiredScope, projectID string) (string, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		return "owner", nil
	}
	role, err := s.lookupMemberRole(ctx, rc.TenantID, workspaceID, rc.ActorID)
	if err != nil {
		return "", err
	}
	if role == "" {
		return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ACTOR_NOT_WORKSPACE_MEMBER", "当前用户不是该工作空间成员")
	}
	if !roleAllowsScope(role, requiredScope) {
		return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前工作空间角色权限不足")
	}
	if rc.IsKeyOrAgent() {
		if rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
			return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许访问其他工作空间")
		}
		if !keyAllowsScope(rc, requiredScope) {
			return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥未授予所需权限域")
		}
		if projectID != "" && !rc.IsProjectAllowed(projectID) {
			return "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_API_KEY_WHITELIST", "目标项目不在 API 密钥白名单内")
		}
	}
	return role, nil
}

func (s *DomainService) requireProjectPerm(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (ProjectDTO, error) {
	prj, _, err := s.requireProjectPermWithRole(ctx, rc, projectID, requiredScope)
	return prj, err
}

func (s *DomainService) requireProjectPermWithRole(ctx context.Context, rc reqctx.RequestContext, projectID, requiredScope string) (ProjectDTO, string, error) {
	if rc.TenantID == "" || rc.ActorID == "" {
		return ProjectDTO{}, "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_CREDENTIALS", "缺少有效身份凭证")
	}
	pRow := s.db.QueryRowContext(ctx, `
		SELECT id, workspace_id, calendar_id, code, name, description, status, health_status, health_score,
		       anchor_start_slot, calc_start_slot, calc_end_slot, progress_pct, task_count, critical_task_count,
		       active_baseline_id, template_slug, settings_json, owner_id, rev, completed_at_ms, archived_at_ms,
		       created_at_ms, updated_at_ms
		FROM phg_projects WHERE tenant_id = ? AND id = ?`, rc.TenantID, projectID)
	prj, err := scanProjectSingleRow(pRow, rc.TenantID)
	if err != nil {
		if errors.Is(err, db.ErrNoRows) {
			// Cross-tenant or non-existent project uniformly returns 404 (SEC-01).
			return ProjectDTO{}, "", errs.New(CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
		}
		return ProjectDTO{}, "", err
	}
	if rc.PrincipalType == reqctx.PrincipalSystem {
		return prj, "owner", nil
	}

	wsRole, err := s.lookupMemberRole(ctx, rc.TenantID, prj.WorkspaceID, rc.ActorID)
	if err != nil {
		return ProjectDTO{}, "", err
	}
	if wsRole == "" {
		// Non-member of workspace also gets 404 to prevent workspace project ID enumeration.
		return ProjectDTO{}, "", errs.New(CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
	}

	role := wsRole
	if wsRole != "owner" && wsRole != "admin" {
		visibility, prjRole, aErr := s.lookupProjectAccessMeta(ctx, rc.TenantID, projectID, rc.ActorID)
		if aErr != nil {
			return ProjectDTO{}, "", aErr
		}
		if prjRole != "" {
			role = prjRole
		} else if visibility == "private" {
			// Private projects are invisible to non-admin non-members (404 prevents ID enumeration).
			return ProjectDTO{}, "", errs.New(CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
		}
	}

	if !roleAllowsScope(role, requiredScope) {
		return ProjectDTO{}, "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "ROLE_PERMISSION_INSUFFICIENT", "当前角色权限不足")
	}
	if rc.IsKeyOrAgent() {
		if rc.BoundWorkspace != "" && rc.BoundWorkspace != prj.WorkspaceID {
			return ProjectDTO{}, "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥工作空间不匹配")
		}
		if !keyAllowsScope(rc, requiredScope) {
			return ProjectDTO{}, "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥未授予所需权限域")
		}
		if !rc.IsProjectAllowed(projectID) {
			return ProjectDTO{}, "", errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "PROJECT_NOT_IN_API_KEY_WHITELIST", "项目不在 API 密钥白名单内")
		}
	}
	return prj, role, nil
}

func (s *DomainService) lookupProjectAccessMeta(ctx context.Context, tenantID, projectID, actorID string) (visibility, prjRole string, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(p.visibility, 'workspace'), COALESCE(pm.role, '')
		FROM phg_projects p
		LEFT JOIN phg_project_members pm
		  ON pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		WHERE p.tenant_id = ? AND p.id = ?`,
		actorID, tenantID, projectID).Scan(&visibility, &prjRole)
	if errors.Is(err, db.ErrNoRows) {
		return "workspace", "", nil
	}
	return visibility, prjRole, err
}

// loadVisibleProjectIDs returns the set of project IDs visible to rc within workspaceID (D09 §4.14).
// When restricted is false (system principal or workspace owner/admin), all projects in workspaceID are visible.
func (s *DomainService) loadVisibleProjectIDs(ctx context.Context, rc reqctx.RequestContext, workspaceID, wsRole string) (visible map[string]struct{}, restricted bool, err error) {
	if rc.PrincipalType == reqctx.PrincipalSystem || wsRole == "owner" || wsRole == "admin" {
		return nil, false, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id
		FROM phg_projects p
		WHERE p.tenant_id = ? AND p.workspace_id = ?
		  AND (
		      COALESCE(p.visibility, 'workspace') <> 'private'
		      OR EXISTS (
		          SELECT 1 FROM phg_project_members pm
		          WHERE pm.tenant_id = p.tenant_id AND pm.project_id = p.id AND pm.user_id = ?
		      )
		  )`,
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

// ============================================================================
// Calendar Cache & Compilation Loaders
// ============================================================================

func (s *DomainService) putCachedCalendar(cal *cpm.BitsetCalendar) {
	if cal == nil || cal.ID == "" {
		return
	}
	s.calMu.Lock()
	if len(s.calCache) >= 256 {
		clear(s.calCache)
	}
	s.calCache[calCacheKey{id: cal.ID, version: cal.Version}] = cal
	s.calMu.Unlock()
}

func (s *DomainService) getCachedCalendar(calID string, ver int64) (*cpm.BitsetCalendar, bool) {
	s.calMu.RLock()
	c, ok := s.calCache[calCacheKey{id: calID, version: ver}]
	s.calMu.RUnlock()
	return c, ok
}

func (s *DomainService) loadCompiledCalendar(ctx context.Context, tenantID, calID string) (*cpm.BitsetCalendar, cpm.CalendarConfig, error) {
	var cfg cpm.CalendarConfig
	var mask, isBuiltin, isDef int
	var ovJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, code, name, timezone_iana, workweek_mask, overrides_json, is_builtin, is_default, version
		FROM phg_calendars WHERE tenant_id = ? AND id = ?`, tenantID, calID).
		Scan(&cfg.ID, &cfg.Code, &cfg.Name, &cfg.TimezoneIANA, &mask, &ovJSON, &isBuiltin, &isDef, &cfg.Version)
	if errors.Is(err, db.ErrNoRows) {
		return nil, cfg, errs.New("PHG_CPM_CALENDAR_NOT_FOUND", http.StatusNotFound, "CALENDAR_NOT_FOUND", "工作日历不存在")
	}
	if err != nil {
		return nil, cfg, err
	}
	cfg.WorkweekMask = uint8(mask)
	cfg.IsBuiltin = isBuiltin == 1
	cfg.IsDefault = isDef == 1
	_ = json.Unmarshal([]byte(ovJSON), &cfg.Overrides)

	if cached, ok := s.getCachedCalendar(cfg.ID, cfg.Version); ok {
		return cached, cfg, nil
	}
	compiled, cpmErr := cpm.CompileCalendar(cfg)
	if cpmErr != nil {
		return nil, cfg, mapCPMErr(cpmErr)
	}
	s.putCachedCalendar(compiled)
	return compiled, cfg, nil
}

func (s *DomainService) loadCompiledCalendarInTx(ctx context.Context, tx db.Tx, tenantID, calID string) (*cpm.BitsetCalendar, cpm.CalendarConfig, error) {
	var cfg cpm.CalendarConfig
	var mask, isBuiltin, isDef int
	var ovJSON string
	err := tx.QueryRowContext(ctx, `
		SELECT id, code, name, timezone_iana, workweek_mask, overrides_json, is_builtin, is_default, version
		FROM phg_calendars WHERE tenant_id = ? AND id = ?`, tenantID, calID).
		Scan(&cfg.ID, &cfg.Code, &cfg.Name, &cfg.TimezoneIANA, &mask, &ovJSON, &isBuiltin, &isDef, &cfg.Version)
	if errors.Is(err, db.ErrNoRows) {
		return nil, cfg, errs.New("PHG_CPM_CALENDAR_NOT_FOUND", http.StatusNotFound, "CALENDAR_NOT_FOUND", "工作日历不存在")
	}
	if err != nil {
		return nil, cfg, err
	}
	cfg.WorkweekMask = uint8(mask)
	cfg.IsBuiltin = isBuiltin == 1
	cfg.IsDefault = isDef == 1
	_ = json.Unmarshal([]byte(ovJSON), &cfg.Overrides)

	if cached, ok := s.getCachedCalendar(cfg.ID, cfg.Version); ok {
		return cached, cfg, nil
	}
	compiled, cpmErr := cpm.CompileCalendar(cfg)
	if cpmErr != nil {
		return nil, cfg, mapCPMErr(cpmErr)
	}
	s.putCachedCalendar(compiled)
	return compiled, cfg, nil
}

// ============================================================================
// Template Instantiation & Baseline Capture Helpers
// ============================================================================

func (s *DomainService) instantiateTemplateInTx(
	ctx context.Context,
	tx db.Tx,
	rc reqctx.RequestContext,
	projectID string,
	anchorStartSlot int,
	normAnchorSlot int,
	cal *cpm.BitsetCalendar,
	tpl *TemplateBlueprint,
	nowMs int64,
) error {
	anchorRank := cal.PrefixWorkRank(normAnchorSlot)

	mlsIDByKey := make(map[string]string, len(tpl.Milestones))
	mlsSortKeys := GenerateBulkUniformKeys(len(tpl.Milestones))
	milestones := make([]*Milestone, len(tpl.Milestones))
	for i, mb := range tpl.Milestones {
		mid, err := s.idGen.New(id.PrefixMilestone)
		if err != nil {
			return err
		}
		mlsIDByKey[mb.Key] = mid
		tSlot, cErr := cal.FinishSlotFromStartRank(anchorRank, max(2, mb.TargetOffsetHalfDays))
		if cErr != nil {
			return mapCPMErr(cErr)
		}
		m := &Milestone{
			ID:              mid,
			TenantID:        rc.TenantID,
			ProjectID:       projectID,
			Name:            mb.Name,
			Description:     mb.Description,
			TargetSlot:      tSlot,
			PredictedSlot:   tSlot,
			Status:          MilestoneUpcoming,
			SortKey:         mlsSortKeys[i],
			DeliverableURLs: mb.DeliverableURLs,
			CreatedAtMs:     nowMs,
			UpdatedAtMs:     nowMs,
		}
		milestones[i] = m
	}

	taskIDByKey := make(map[string]string, len(tpl.Tasks))
	for _, tb := range tpl.Tasks {
		tid, err := s.idGen.New(id.PrefixTask)
		if err != nil {
			return err
		}
		taskIDByKey[tb.Key] = tid
	}

	sibGroups := make(map[string][]int)
	for i, tb := range tpl.Tasks {
		sibGroups[tb.ParentKey] = append(sibGroups[tb.ParentKey], i)
	}
	sortKeys := make([]string, len(tpl.Tasks))
	for _, idxs := range sibGroups {
		uKeys := GenerateBulkUniformKeys(len(idxs))
		for k, idx := range idxs {
			sortKeys[idx] = uKeys[k]
		}
	}

	tasks := make([]*Task, len(tpl.Tasks))
	for i, tb := range tpl.Tasks {
		var pPtr *string
		if tb.ParentKey != "" {
			pid := taskIDByKey[tb.ParentKey]
			pPtr = &pid
		}
		var mPtr *string
		if tb.MilestoneKey != "" {
			if mid, ok := mlsIDByKey[tb.MilestoneKey]; ok {
				mPtr = &mid
			}
		}
		prio := tb.Priority
		if prio == "" {
			prio = PriorityMedium
		}
		dur := tb.DurationHalfDays
		if dur <= 0 {
			dur = 2
		}
		tasks[i] = &Task{
			ID:                  taskIDByKey[tb.Key],
			TenantID:            rc.TenantID,
			ProjectID:           projectID,
			ParentTaskID:        pPtr,
			MilestoneID:         mPtr,
			SortKey:             sortKeys[i],
			Title:               tb.Title,
			Status:              StatusTodo,
			Priority:            prio,
			AllocationPct:       100,
			DurationHalfDays:    dur,
			ConstraintStartSlot: -1,
			DeliverableURLs:     tb.DeliverableURLs,
			CreatedBy:           rc.ActorID,
			CreatedAtMs:         nowMs,
			UpdatedAtMs:         nowMs,
		}
	}

	orderedTasks := SortTasksPreOrderWBS(tasks)
	deps := make([]cpm.DependencyEdge, len(tpl.Deps))
	for i, dbp := range tpl.Deps {
		did, err := s.idGen.New(id.PrefixDep)
		if err != nil {
			return err
		}
		deps[i] = cpm.DependencyEdge{
			ID:          did,
			PredTaskID:  taskIDByKey[dbp.PredKey],
			SuccTaskID:  taskIDByKey[dbp.SuccKey],
			Type:        dbp.DepType,
			LagHalfDays: dbp.LagHalfDays,
		}
	}

	solvedRes, err := solveAndRollupTasks(cal, anchorStartSlot, orderedTasks, deps)
	if err != nil {
		return err
	}
	projPct := RollupWBS(orderedTasks, cal)

	// Assign uniform kanban_sort_key per status column.
	byStatus := make(map[string][]*Task)
	for _, t := range orderedTasks {
		byStatus[t.Status] = append(byStatus[t.Status], t)
	}
	for _, grp := range byStatus {
		uKeys := GenerateBulkUniformKeys(len(grp))
		for k, t := range grp {
			t.KanbanSortKey = uKeys[k]
		}
	}

	// Ensure newly instantiated template milestones start healthy (targetSlot >= predictedSlot).
	RecomputeMilestones(milestones, orderedTasks, 0)
	for _, m := range milestones {
		if m.PredictedSlot > m.TargetSlot {
			m.TargetSlot = m.PredictedSlot
		}
		m.Status = MilestoneUpcoming
	}

	for _, m := range milestones {
		if err := insertMilestoneRowInTx(ctx, tx, m); err != nil {
			return err
		}
	}
	sortedByDepth := slices.Clone(orderedTasks)
	slices.SortFunc(sortedByDepth, func(a, b *Task) int {
		if a.WBSDepth != b.WBSDepth {
			return a.WBSDepth - b.WBSDepth
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, t := range sortedByDepth {
		if err := insertTaskRowInTx(ctx, tx, t); err != nil {
			return err
		}
	}
	for _, d := range deps {
		if err := insertDepRowInTx(ctx, tx, rc.TenantID, projectID, d, nowMs); err != nil {
			return err
		}
	}

	riskRep := s.runRiskAuditInternal(projectID, 1, anchorStartSlot, `{"warnOverloadPct":100}`, cal, orderedTasks, deps, milestones)
	_, err = tx.ExecContext(ctx, `
		UPDATE phg_projects
		SET calc_start_slot = ?, calc_end_slot = ?, progress_pct = ?,
		    task_count = ?, critical_task_count = ?, health_status = ?, health_score = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND id = ?`,
		solvedRes.ProjectStartSlot, solvedRes.ProjectEndSlot, projPct,
		len(orderedTasks), len(solvedRes.CriticalTaskIDs), riskRep.HealthStatus, riskRep.HealthScore, nowMs,
		rc.TenantID, projectID)
	return err
}

func (s *DomainService) captureBaselineInTx(
	ctx context.Context,
	tx db.Tx,
	rc reqctx.RequestContext,
	projectID string,
	name, note string,
	setAsActive bool,
	nowMs int64,
) (*BaselineDTO, error) {
	prj, err := s.loadProjectInTx(ctx, tx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	if err := s.quotaGuard.CheckAllowance(ctx, tx, ext.CheckReq{
		TenantID:        rc.TenantID,
		WorkspaceID:     prj.WorkspaceID,
		ProjectID:       projectID,
		Item:            ext.QuotaBaselinesPerProj,
		Delta:           1,
		CurrentOverride: -1,
	}); err != nil {
		return nil, err
	}

	tasks, err := s.loadTasksInTx(ctx, tx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	ordered := SortTasksPreOrderWBS(tasks)
	milestones, err := s.loadMilestonesInTx(ctx, tx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}

	blob := BaselineSnapshotBlob{
		Tasks:      make([]baselineTaskTuple, len(ordered)),
		Milestones: make([]baselineMilestoneTuple, len(milestones)),
	}
	for i, t := range ordered {
		mStr := ""
		if t.MilestoneID != nil {
			mStr = *t.MilestoneID
		}
		blob.Tasks[i] = baselineTaskTuple{
			ID:          t.ID,
			StartSlot:   t.StartSlot,
			EndSlot:     t.EndSlot,
			DurHalfDays: t.DurationHalfDays,
			IsCrit:      t.IsCritical,
			MilestoneID: mStr,
			Title:       t.Title,
			StatusCode:  StatusToCode(t.Status),
			IsSummary:   t.IsSummary,
		}
	}
	for i, m := range milestones {
		blob.Milestones[i] = baselineMilestoneTuple{
			ID:         m.ID,
			TargetSlot: m.TargetSlot,
			Name:       m.Name,
		}
	}
	snapBytes, err := json.Marshal(blob)
	if err != nil {
		return nil, err
	}

	bslID, err := s.idGen.New(id.PrefixBaseline)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO phg_baselines (
			id, tenant_id, project_id, name, note, captured_rev,
			project_start_slot, project_end_slot, task_count, milestone_count,
			snapshot_json, captured_by, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		bslID, rc.TenantID, projectID, name, note, prj.Rev,
		prj.CalcStartSlot, prj.CalcEndSlot, len(ordered), len(milestones),
		string(snapBytes), rc.ActorID, nowMs, nowMs,
	); err != nil {
		return nil, err
	}

	if setAsActive {
		if _, err := tx.ExecContext(ctx, `UPDATE phg_projects SET active_baseline_id = ?, updated_at_ms = ? WHERE tenant_id = ? AND id = ?`,
			bslID, nowMs, rc.TenantID, projectID); err != nil {
			return errOrNilBaseline(err)
		}
	}

	return &BaselineDTO{
		ID:               bslID,
		ProjectID:        projectID,
		Name:             name,
		Note:             note,
		CapturedRev:      prj.Rev,
		ProjectStartSlot: prj.CalcStartSlot,
		ProjectEndSlot:   prj.CalcEndSlot,
		TaskCount:        len(ordered),
		MilestoneCount:   len(milestones),
		CapturedBy:       rc.ActorID,
		CreatedAtMs:      nowMs,
		UpdatedAtMs:      nowMs,
	}, nil
}

func errOrNilBaseline(err error) (*BaselineDTO, error) {
	return nil, err
}

// ============================================================================
// Core CPM Solve + WBS Rollup + Delta Persistence Engine
// ============================================================================

func solveAndRollupTasks(cal *cpm.BitsetCalendar, anchorStartSlot int, orderedTasks []*Task, deps []cpm.DependencyEdge) (*cpm.ScheduleResult, error) {
	idxByID := make(map[string]int, len(orderedTasks))
	for i, t := range orderedTasks {
		idxByID[t.ID] = i
	}

	nodes := make([]cpm.TaskNodeInput, len(orderedTasks))
	for i, t := range orderedTasks {
		pIdx := -1
		if t.ParentTaskID != nil && *t.ParentTaskID != "" {
			if idx, ok := idxByID[*t.ParentTaskID]; ok {
				pIdx = idx
			}
		}
		nodes[i] = cpm.TaskNodeInput{
			ID:                  t.ID,
			ParentIdx:           pIdx,
			WBSDepth:            t.WBSDepth,
			DurationHalfDays:    t.DurationHalfDays,
			ConstraintStartSlot: t.ConstraintStartSlot,
			Status:              t.Status,
			PrevStartSlot:       t.StartSlot,
			PrevEndSlot:         t.EndSlot,
		}
	}

	depInputs := make([]cpm.DependencyEdgeInput, 0, len(deps))
	for _, d := range deps {
		uIdx, okU := idxByID[d.PredTaskID]
		vIdx, okV := idxByID[d.SuccTaskID]
		if !okU || !okV {
			return nil, errs.New(cpm.CodeCrossProjectDependency, http.StatusUnprocessableEntity, "DEPENDENCY_ENDPOINTS_PROJECT_MISMATCH", "依赖边引用了不存在或跨项目的任务")
		}
		depInputs = append(depInputs, cpm.DependencyEdgeInput{
			ID:          d.ID,
			PredIdx:     uIdx,
			SuccIdx:     vIdx,
			Type:        d.Type,
			LagHalfDays: d.LagHalfDays,
		})
	}

	res, cpmErr := cpm.ValidateAndSolve(cpm.SolverInput{
		Calendar:        cal,
		AnchorStartSlot: anchorStartSlot,
		Tasks:           nodes,
		Deps:            depInputs,
	})
	if cpmErr != nil {
		return nil, mapCPMErr(cpmErr)
	}

	for i, st := range res.Tasks {
		t := orderedTasks[i]
		if st.IsSummary {
			t.IsSummary = 1
		} else {
			t.IsSummary = 0
		}
		t.ConstraintStartSlot = st.ConstraintStartSlot
		t.StartSlot = st.StartSlot
		t.EndSlot = st.EndSlot
		t.LSSlot = st.LSSlot
		t.LFSlot = st.LFSlot
		t.DurationHalfDays = st.DurationHalfDays
		t.TotalFloatHalfDays = st.TotalFloatHalfDays
		t.FreeFloatHalfDays = st.FreeFloatHalfDays
		if st.IsCritical {
			t.IsCritical = 1
		} else {
			t.IsCritical = 0
		}
	}

	RollupWBS(orderedTasks, cal)
	return res, nil
}

func (s *DomainService) recomputeAndPersistInTx(
	ctx context.Context,
	tx db.Tx,
	tenantID, projectID string,
	cal *cpm.BitsetCalendar,
	baseRev *int64,
) (*MutationDelta, error) {
	return s.recomputeAndPersistInTxWithBaseline(ctx, tx, tenantID, projectID, cal, baseRev, nil)
}

func (s *DomainService) recomputeAndPersistInTxWithBaseline(
	ctx context.Context,
	tx db.Tx,
	tenantID, projectID string,
	cal *cpm.BitsetCalendar,
	baseRev *int64,
	overrideBefore map[string]Task,
) (*MutationDelta, error) {
	prj, err := s.loadProjectInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	if baseRev != nil && *baseRev != prj.Rev {
		return nil, errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "乐观锁版本冲突").WithDetail("currentRev", prj.Rev)
	}

	tasks, err := s.loadTasksInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	beforeMap := overrideBefore
	if beforeMap == nil {
		beforeMap = cloneTasksValueMap(tasks)
	}
	orderedTasks := SortTasksPreOrderWBS(tasks)

	deps, err := s.loadDepsInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	milestones, err := s.loadMilestonesInTx(ctx, tx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	beforeMls := make(map[string]Milestone, len(milestones))
	for _, m := range milestones {
		beforeMls[m.ID] = *m
	}

	solvedRes, err := solveAndRollupTasks(cal, prj.AnchorStartSlot, orderedTasks, deps)
	if err != nil {
		return nil, err
	}
	projPct := RollupWBS(orderedTasks, cal)

	// If any summary task auto-changed its derived Status, ensure its kanban_sort_key stays unique in (project_id, status)!
	usedKanban := make(map[[2]string]string, len(orderedTasks))
	maxKanbanBySt := make(map[string]string)
	for _, t := range orderedTasks {
		if prev, ok := beforeMap[t.ID]; ok && prev.Status == t.Status {
			usedKanban[[2]string{t.Status, t.KanbanSortKey}] = t.ID
			if t.KanbanSortKey > maxKanbanBySt[t.Status] {
				maxKanbanBySt[t.Status] = t.KanbanSortKey
			}
		}
	}
	for _, t := range orderedTasks {
		pair := [2]string{t.Status, t.KanbanSortKey}
		if owner, taken := usedKanban[pair]; !taken || owner == t.ID {
			usedKanban[pair] = t.ID
			if t.KanbanSortKey > maxKanbanBySt[t.Status] {
				maxKanbanBySt[t.Status] = t.KanbanSortKey
			}
			continue
		}
		nextK, _ := GenerateKeyBetween(maxKanbanBySt[t.Status], "")
		t.KanbanSortKey = nextK
		maxKanbanBySt[t.Status] = nextK
		usedKanban[[2]string{t.Status, nextK}] = t.ID
	}

	evalSlot := s.currentEvalSlot()
	RecomputeMilestones(milestones, orderedTasks, evalSlot)
	nextRev := prj.Rev + 1
	riskRep := s.runRiskAuditInternal(projectID, nextRev, evalSlot, prj.SettingsJSON, cal, orderedTasks, deps, milestones)

	now := s.nowMs()
	var dirtyTasks []*Task
	var shifts []events.ScheduleShift
	for _, t := range orderedTasks {
		prev, existed := beforeMap[t.ID]
		if !existed || taskScheduleOrRollupChanged(prev, *t) {
			dirtyTasks = append(dirtyTasks, t)
		}
		if existed && (prev.StartSlot != t.StartSlot || prev.EndSlot != t.EndSlot) {
			shifts = append(shifts, events.ScheduleShift{
				TaskID: t.ID, StartBefore: prev.StartSlot, StartAfter: t.StartSlot, EndBefore: prev.EndSlot, EndAfter: t.EndSlot,
			})
		}
	}
	// Stage temporary kanban_sort_key for any dirty task whose status or kanban_sort_key changed to prevent swap collisions.
	for _, t := range dirtyTasks {
		if prev, existed := beforeMap[t.ID]; existed && (prev.Status != t.Status || prev.KanbanSortKey != t.KanbanSortKey) {
			if _, err := tx.ExecContext(ctx, `UPDATE phg_tasks SET kanban_sort_key = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, "~"+t.ID, tenantID, projectID, t.ID); err != nil {
				return nil, err
			}
		}
	}
	var changedTasks []ChangedTaskDelta
	for _, t := range dirtyTasks {
		t.UpdatedAtMs = now
		if err := updateTaskComputedColsInTx(ctx, tx, t); err != nil {
			return nil, err
		}
		changedTasks = append(changedTasks, toChangedTaskDelta(t))
	}

	var changedMls []Milestone
	for _, m := range milestones {
		prev := beforeMls[m.ID]
		if prev.PredictedSlot != m.PredictedSlot || prev.Status != m.Status {
			m.UpdatedAtMs = now
			if err := updateMilestoneRowInTx(ctx, tx, m); err != nil {
				return nil, err
			}
			changedMls = append(changedMls, *m)
		}
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE phg_projects
		SET rev = ?, calc_start_slot = ?, calc_end_slot = ?, progress_pct = ?,
		    task_count = ?, critical_task_count = ?, health_status = ?, health_score = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND id = ? AND rev = ?`,
		nextRev, solvedRes.ProjectStartSlot, solvedRes.ProjectEndSlot, projPct,
		len(orderedTasks), len(solvedRes.CriticalTaskIDs), riskRep.HealthStatus, riskRep.HealthScore, now,
		tenantID, projectID, prj.Rev)
	if err != nil {
		return nil, err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return nil, errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "乐观锁版本冲突").WithDetail("currentRev", prj.Rev)
	}

	if changedTasks == nil {
		changedTasks = []ChangedTaskDelta{}
	}
	return &MutationDelta{
		NewRev:            nextRev,
		ProjectStartSlot:  solvedRes.ProjectStartSlot,
		ProjectEndSlot:    solvedRes.ProjectEndSlot,
		ProgressPct:       projPct,
		HealthStatus:      riskRep.HealthStatus,
		HealthScore:       riskRep.HealthScore,
		ChangedTasks:      changedTasks,
		ChangedMilestones: changedMls,
		CriticalTaskIDs:   solvedRes.CriticalTaskIDs,
		scheduleShifts:    shifts,
	}, nil
}

func (s *DomainService) runRiskAuditInternal(
	projectID string,
	rev int64,
	evalSlot int,
	settingsJSON string,
	cal *cpm.BitsetCalendar,
	tasks []*Task,
	deps []cpm.DependencyEdge,
	milestones []*Milestone,
) cpm.RiskAuditReport {
	settings := ProjectSettingsWhitelist(settingsJSON)
	rTasks := make([]cpm.RiskTaskInput, len(tasks))
	for i, t := range tasks {
		pStr, mStr, aStr := "", "", ""
		if t.ParentTaskID != nil {
			pStr = *t.ParentTaskID
		}
		if t.MilestoneID != nil {
			mStr = *t.MilestoneID
		}
		if t.AssigneeID != nil {
			aStr = *t.AssigneeID
		}
		rTasks[i] = cpm.RiskTaskInput{
			ID:                  t.ID,
			Title:               t.Title,
			ParentID:            pStr,
			MilestoneID:         mStr,
			WBSDepth:            t.WBSDepth,
			IsSummary:           t.IsSummary == 1,
			Status:              t.Status,
			AssigneeID:          aStr,
			AllocationPct:       t.AllocationPct,
			DurationHalfDays:    t.DurationHalfDays,
			ConstraintStartSlot: t.ConstraintStartSlot,
			StartSlot:           t.StartSlot,
			EndSlot:             t.EndSlot,
			TotalFloatHalfDays:  t.TotalFloatHalfDays,
			FreeFloatHalfDays:   t.FreeFloatHalfDays,
			IsCritical:          t.IsCritical == 1,
			ProgressPct:         t.ProgressPct,
		}
	}
	rMls := make([]cpm.RiskMilestoneInput, len(milestones))
	for i, m := range milestones {
		rMls[i] = cpm.RiskMilestoneInput{
			ID:         m.ID,
			Name:       m.Name,
			TargetSlot: m.TargetSlot,
			Status:     m.Status,
		}
	}
	return cpm.AuditProjectRisks(cpm.RiskAuditInput{
		ProjectID:        projectID,
		EvaluatedRev:     rev,
		EvalSlot:         evalSlot,
		WarnThresholdPct: settings.WarnOverloadPct,
		Calendar:         cal,
		Tasks:            rTasks,
		Deps:             deps,
		Milestones:       rMls,
	})
}

// ============================================================================
// Pure Domain Helpers (7-State Machine, Fractional Anchors, SQL Row Mappers)
// ============================================================================

func applyLeafTaskStatusTransition(t *Task, target string, explicitPct *int, blockedReason string, nowMs int64) error {
	return applyLeafTaskStatusTransitionWithOverrides(t, target, explicitPct, blockedReason, nowMs, nil, nil)
}

func applyActualDatesOnStatusTransition(t *Task, curr, target string, todaySlot int) {
	if curr == StatusDone && target != StatusDone {
		t.ActualEndSlot = nil
	}
	if (target == StatusTodo || target == StatusBacklog) && (curr == StatusInProgress || curr == StatusDone) {
		t.ActualEndSlot = nil
		if t.ActualStartSlot != nil && *t.ActualStartSlot == todaySlot {
			t.ActualStartSlot = nil
		}
	}
	switch target {
	case StatusInProgress:
		if t.ActualStartSlot == nil {
			val := todaySlot
			if t.ActualEndSlot != nil && val > *t.ActualEndSlot {
				val = *t.ActualEndSlot
			}
			t.ActualStartSlot = &val
		}
	case StatusDone:
		if t.ActualStartSlot == nil {
			sVal := todaySlot
			if t.ActualEndSlot != nil && sVal > *t.ActualEndSlot {
				sVal = *t.ActualEndSlot
			}
			t.ActualStartSlot = &sVal
		}
		if t.ActualEndSlot == nil {
			eVal := todaySlot
			if t.ActualStartSlot != nil && eVal < *t.ActualStartSlot {
				eVal = *t.ActualStartSlot
			}
			t.ActualEndSlot = &eVal
		}
	}
}

func applyActualSlotOverrides(t *Task, startOverride, endOverride **int) error {
	if startOverride == nil && endOverride == nil {
		return nil
	}
	if startOverride != nil {
		if *startOverride == nil {
			t.ActualStartSlot = nil
		} else {
			v := **startOverride
			t.ActualStartSlot = &v
		}
	}
	if endOverride != nil {
		if *endOverride == nil {
			t.ActualEndSlot = nil
		} else {
			v := **endOverride
			t.ActualEndSlot = &v
		}
	}
	return validateActualSlots(t.ActualStartSlot, t.ActualEndSlot)
}

func applyLeafTaskStatusTransitionWithOverrides(t *Task, target string, explicitPct *int, blockedReason string, nowMs int64, startOverride, endOverride **int) error {
	target = strings.TrimSpace(target)
	if StatusToCode(target) < 0 {
		return errs.New(CodeInvalidTaskTransition, http.StatusConflict, "DISALLOWED_TASK_TRANSITION", "非法的目标任务状态")
	}
	todaySlot := evalSlotAtMs(nowMs)
	curr := t.Status
	if curr == target {
		if explicitPct != nil && *explicitPct >= 0 && *explicitPct <= 100 {
			t.ProgressPct = *explicitPct
			if *explicitPct == 100 && curr != StatusCancelled && curr != StatusBlocked && curr != StatusDone {
				t.Status = StatusDone
				tCopy := nowMs
				t.CompletedAtMs = &tCopy
				t.BlockedReason = ""
				applyActualDatesOnStatusTransition(t, curr, StatusDone, todaySlot)
			} else if *explicitPct < 100 && curr == StatusDone {
				t.Status = StatusInProgress
				t.CompletedAtMs = nil
				t.BlockedReason = ""
				applyActualDatesOnStatusTransition(t, curr, StatusInProgress, todaySlot)
			}
		}
		return applyActualSlotOverrides(t, startOverride, endOverride)
	}

	if curr == StatusDone && target == StatusCancelled {
		return errs.New(CodeInvalidTaskTransition, http.StatusConflict, "CANNOT_CANCEL_COMPLETED_TASK", "已验收完工任务不可直接取消，请先重新打开返工")
	}

	allowed := false
	switch curr {
	case StatusBacklog:
		allowed = target == StatusTodo || target == StatusInProgress || target == StatusDone || target == StatusCancelled
	case StatusTodo:
		allowed = target == StatusBacklog || target == StatusInProgress || target == StatusBlocked || target == StatusDone || target == StatusCancelled
	case StatusInProgress:
		allowed = target == StatusBacklog || target == StatusTodo || target == StatusInReview || target == StatusBlocked || target == StatusDone || target == StatusCancelled
	case StatusInReview:
		allowed = target == StatusTodo || target == StatusInProgress || target == StatusBlocked || target == StatusDone || target == StatusCancelled
	case StatusBlocked:
		allowed = target == StatusTodo || target == StatusInProgress || target == StatusInReview || target == StatusCancelled
	case StatusDone:
		allowed = target == StatusBacklog || target == StatusTodo || target == StatusInProgress || target == StatusInReview
	case StatusCancelled:
		allowed = target == StatusBacklog || target == StatusTodo || target == StatusInProgress || target == StatusInReview || target == StatusBlocked
	}
	if !allowed {
		return errs.New(CodeInvalidTaskTransition, http.StatusConflict, "DISALLOWED_TASK_TRANSITION", "不允许的任务状态跃迁")
	}

	t.Status = target
	if target != StatusBlocked {
		// Leaving blocked (including blocked -> cancelled) ALWAYS clears blocked_reason.
		t.BlockedReason = ""
	}
	switch target {
	case StatusDone:
		t.ProgressPct = 100
		tCopy := nowMs
		t.CompletedAtMs = &tCopy
	case StatusInProgress:
		t.CompletedAtMs = nil
		if explicitPct != nil && *explicitPct >= 0 && *explicitPct < 100 {
			t.ProgressPct = *explicitPct
		} else if curr == StatusDone {
			t.ProgressPct = 90
		} else if curr == StatusInReview && t.ProgressPct > 90 {
			t.ProgressPct = 90
		} else if (curr == StatusTodo || curr == StatusBacklog) && t.ProgressPct == 0 && explicitPct == nil {
			t.ProgressPct = 5
		} else if t.ProgressPct >= 100 {
			t.ProgressPct = 90
		}
	case StatusInReview:
		t.CompletedAtMs = nil
		if explicitPct != nil && *explicitPct >= 0 && *explicitPct < 100 {
			t.ProgressPct = *explicitPct
		} else if curr == StatusDone || t.ProgressPct >= 100 {
			t.ProgressPct = 90
		}
	case StatusTodo, StatusBacklog:
		t.CompletedAtMs = nil
		if explicitPct != nil && *explicitPct >= 0 && *explicitPct < 100 {
			t.ProgressPct = *explicitPct
		} else {
			t.ProgressPct = 0
		}
	case StatusBlocked:
		cleanReason := strings.TrimSpace(blockedReason)
		if utf8.RuneCountInString(cleanReason) > 300 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "阻塞原因最长 300 字符")
		}
		if containsUnsafeMultilineChars(cleanReason) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "UNSAFE_CONTROL_OR_BIDI_CHAR", "阻塞原因包含非法控制字符或双向覆盖字符")
		}
		t.CompletedAtMs = nil
		t.BlockedReason = cleanReason
		if explicitPct != nil && *explicitPct >= 0 && *explicitPct < 100 {
			t.ProgressPct = *explicitPct
		}
	case StatusCancelled:
		t.CompletedAtMs = nil
	}

	applyActualDatesOnStatusTransition(t, curr, target, todaySlot)
	return applyActualSlotOverrides(t, startOverride, endOverride)
}

func computeSiblingInsertionKey(allTasks []*Task, parentID *string, afterID, beforeID, excludeTaskID string) (string, []SiblingKeyPatch, error) {
	var sibs []*Task
	pVal := ""
	if parentID != nil {
		pVal = *parentID
	}
	for _, t := range allTasks {
		if t.ID == excludeTaskID {
			continue
		}
		tp := ""
		if t.ParentTaskID != nil {
			tp = *t.ParentTaskID
		}
		if tp == pVal {
			sibs = append(sibs, t)
		}
	}
	slices.SortFunc(sibs, func(a, b *Task) int {
		if c := strings.Compare(a.SortKey, b.SortKey); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	prevKey, nextKey, insertPos, err := resolveAnchorBounds(sibs, afterID, beforeID, func(t *Task) string { return t.SortKey })
	if err != nil {
		return "", nil, err
	}
	cand, err := GenerateKeyBetween(prevKey, nextKey)
	if err != nil {
		return "", nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_SORT_ANCHOR", "无法在指定兄弟锚点之间生成排序键")
	}
	if len(cand) <= MaxSortKeySoftLimit {
		return cand, nil, nil
	}

	// Soft limit > 32 reached: locally rebalance siblings + placeholder at insertPos!
	placeholder := &Task{ID: "__NEW__", SortKey: cand}
	combined := make([]*Task, 0, len(sibs)+1)
	combined = append(combined, sibs[:insertPos]...)
	combined = append(combined, placeholder)
	combined = append(combined, sibs[insertPos:]...)
	rawPatches := RebalanceSiblings(combined)
	filtered := make([]SiblingKeyPatch, 0, len(rawPatches))
	for _, p := range rawPatches {
		if p.TaskID != "__NEW__" {
			filtered = append(filtered, p)
		}
	}
	return placeholder.SortKey, filtered, nil
}

func computeKanbanInsertionKey(allTasks []*Task, status, afterID, beforeID, excludeTaskID string) (string, []KanbanKeyPatch, error) {
	var col []*Task
	for _, t := range allTasks {
		if t.ID == excludeTaskID || t.Status != status {
			continue
		}
		col = append(col, t)
	}
	slices.SortFunc(col, func(a, b *Task) int {
		if c := strings.Compare(a.KanbanSortKey, b.KanbanSortKey); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	prevKey, nextKey, insertPos, err := resolveAnchorBounds(col, afterID, beforeID, func(t *Task) string { return t.KanbanSortKey })
	if err != nil {
		return "", nil, err
	}
	cand, err := GenerateKeyBetween(prevKey, nextKey)
	if err != nil {
		return "", nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_SORT_ANCHOR", "无法在指定看板位置生成排序键")
	}
	if len(cand) <= MaxSortKeySoftLimit {
		return cand, nil, nil
	}

	placeholder := &Task{ID: "__NEW__", KanbanSortKey: cand}
	combined := make([]*Task, 0, len(col)+1)
	combined = append(combined, col[:insertPos]...)
	combined = append(combined, placeholder)
	combined = append(combined, col[insertPos:]...)
	rawPatches := RebalanceKanbanColumn(combined)
	filtered := make([]KanbanKeyPatch, 0, len(rawPatches))
	for _, p := range rawPatches {
		if p.TaskID != "__NEW__" {
			filtered = append(filtered, p)
		}
	}
	return placeholder.KanbanSortKey, filtered, nil
}

func resolveAnchorBounds(ordered []*Task, afterID, beforeID string, getKey func(*Task) string) (prevKey, nextKey string, insertPos int, err error) {
	afterID = strings.TrimSpace(afterID)
	beforeID = strings.TrimSpace(beforeID)
	if afterID == "" && beforeID == "" {
		if len(ordered) == 0 {
			return "", "", 0, nil
		}
		return getKey(ordered[len(ordered)-1]), "", len(ordered), nil
	}

	afterIdx := -1
	beforeIdx := -1
	for i, t := range ordered {
		if afterID != "" && t.ID == afterID {
			afterIdx = i
		}
		if beforeID != "" && t.ID == beforeID {
			beforeIdx = i
		}
	}
	if afterID != "" && afterIdx < 0 {
		return "", "", 0, errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "INVALID_SORT_ANCHOR", "afterTaskId 不属于目标同级集合")
	}
	if beforeID != "" && beforeIdx < 0 {
		return "", "", 0, errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "INVALID_SORT_ANCHOR", "beforeTaskId 不属于目标同级集合")
	}

	if afterIdx >= 0 && beforeIdx >= 0 {
		if afterIdx >= beforeIdx {
			return "", "", 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_SORT_ANCHOR", "afterTaskId 必须排在 beforeTaskId 之前")
		}
		// Place immediately after afterIdx (bounded above by ordered[afterIdx+1] so key never collides with intermediate siblings!).
		return getKey(ordered[afterIdx]), getKey(ordered[afterIdx+1]), afterIdx + 1, nil
	}
	if afterIdx >= 0 {
		if afterIdx+1 < len(ordered) {
			return getKey(ordered[afterIdx]), getKey(ordered[afterIdx+1]), afterIdx + 1, nil
		}
		return getKey(ordered[afterIdx]), "", len(ordered), nil
	}
	// beforeIdx >= 0
	if beforeIdx > 0 {
		return getKey(ordered[beforeIdx-1]), getKey(ordered[beforeIdx]), beforeIdx, nil
	}
	return "", getKey(ordered[0]), 0, nil
}

func computeSubtreeRelativeHeight(tasks []*Task, rootID string) (int, []string) {
	children := make(map[string][]string)
	for _, t := range tasks {
		if t.ParentTaskID != nil && *t.ParentTaskID != "" {
			children[*t.ParentTaskID] = append(children[*t.ParentTaskID], t.ID)
		}
	}
	var desc []string
	var dfs func(id string) int
	dfs = func(curr string) int {
		maxH := 0
		for _, cid := range children[curr] {
			desc = append(desc, cid)
			h := 1 + dfs(cid)
			if h > maxH {
				maxH = h
			}
		}
		return maxH
	}
	return dfs(rootID), desc
}

func expandCascadeSubtree(tasks []*Task, seedIDs []string) map[string]bool {
	children := make(map[string][]string)
	for _, t := range tasks {
		if t.ParentTaskID != nil && *t.ParentTaskID != "" {
			children[*t.ParentTaskID] = append(children[*t.ParentTaskID], t.ID)
		}
	}
	out := make(map[string]bool)
	queue := slices.Clone(seedIDs)
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if out[curr] {
			continue
		}
		out[curr] = true
		for _, c := range children[curr] {
			if !out[c] {
				queue = append(queue, c)
			}
		}
	}
	return out
}

func indexTasksByID(tasks []*Task) map[string]*Task {
	m := make(map[string]*Task, len(tasks))
	for _, t := range tasks {
		m[t.ID] = t
	}
	return m
}

func cloneTasksValueMap(tasks []*Task) map[string]Task {
	m := make(map[string]Task, len(tasks))
	for _, t := range tasks {
		m[t.ID] = *t
	}
	return m
}

func taskScheduleOrRollupChanged(a, b Task) bool {
	pA, pB := "", ""
	if a.ParentTaskID != nil {
		pA = *a.ParentTaskID
	}
	if b.ParentTaskID != nil {
		pB = *b.ParentTaskID
	}
	aAss, bAss := "", ""
	if a.AssigneeID != nil {
		aAss = *a.AssigneeID
	}
	if b.AssigneeID != nil {
		bAss = *b.AssigneeID
	}
	return pA != pB ||
		a.WBSDepth != b.WBSDepth ||
		a.SortKey != b.SortKey ||
		a.KanbanSortKey != b.KanbanSortKey ||
		a.IsSummary != b.IsSummary ||
		a.Status != b.Status ||
		aAss != bAss ||
		a.ConstraintStartSlot != b.ConstraintStartSlot ||
		a.StartSlot != b.StartSlot ||
		a.EndSlot != b.EndSlot ||
		a.LSSlot != b.LSSlot ||
		a.LFSlot != b.LFSlot ||
		a.DurationHalfDays != b.DurationHalfDays ||
		a.TotalFloatHalfDays != b.TotalFloatHalfDays ||
		a.FreeFloatHalfDays != b.FreeFloatHalfDays ||
		a.IsCritical != b.IsCritical ||
		a.ProgressPct != b.ProgressPct
}

func toChangedTaskDelta(t *Task) ChangedTaskDelta {
	pStr := ""
	if t.ParentTaskID != nil {
		pStr = *t.ParentTaskID
	}
	return ChangedTaskDelta{
		ID:                  t.ID,
		ParentTaskID:        pStr,
		WBSDepth:            t.WBSDepth,
		SortKey:             t.SortKey,
		KanbanSortKey:       t.KanbanSortKey,
		IsSummary:           t.IsSummary,
		Status:              t.Status,
		ProgressPct:         t.ProgressPct,
		ConstraintStartSlot: t.ConstraintStartSlot,
		StartSlot:           t.StartSlot,
		EndSlot:             t.EndSlot,
		LSSlot:              t.LSSlot,
		LFSlot:              t.LFSlot,
		DurationHalfDays:    t.DurationHalfDays,
		TotalFloatHalfDays:  t.TotalFloatHalfDays,
		FreeFloatHalfDays:   t.FreeFloatHalfDays,
		IsCritical:          t.IsCritical,
	}
}

func ensureTaskInDelta(mut *MutationDelta, tasks []*Task, taskID string) {
	for _, ct := range mut.ChangedTasks {
		if ct.ID == taskID {
			return
		}
	}
	for _, t := range tasks {
		if t.ID == taskID {
			mut.ChangedTasks = append(mut.ChangedTasks, toChangedTaskDelta(t))
			return
		}
	}
}

func buildMutationDelta(
	rev int64,
	ordered []*Task,
	before map[string]Task,
	milestones []*Milestone,
	solved *cpm.ScheduleResult,
	riskRep cpm.RiskAuditReport,
) *MutationDelta {
	var changed []ChangedTaskDelta
	for _, t := range ordered {
		if prev, ok := before[t.ID]; !ok || taskScheduleOrRollupChanged(prev, *t) {
			changed = append(changed, toChangedTaskDelta(t))
		}
	}
	return &MutationDelta{
		NewRev:           rev,
		ProjectStartSlot: solved.ProjectStartSlot,
		ProjectEndSlot:   solved.ProjectEndSlot,
		HealthStatus:     riskRep.HealthStatus,
		HealthScore:      riskRep.HealthScore,
		ChangedTasks:     changed,
		CriticalTaskIDs:  solved.CriticalTaskIDs,
	}
}

func mapCPMErr(err error) error {
	if err == nil {
		return nil
	}
	var sErr *cpm.SolverError
	if errors.As(err, &sErr) && sErr != nil {
		status := http.StatusUnprocessableEntity
		switch sErr.Code {
		case cpm.CodeDuplicateDependency, "PHG_CPM_CALENDAR_IN_USE":
			status = http.StatusConflict
		case "PHG_CPM_BUILTIN_CALENDAR_READONLY":
			status = http.StatusForbidden
		case "PHG_CPM_DEPENDENCY_NOT_FOUND", "PHG_CPM_CALENDAR_NOT_FOUND":
			status = http.StatusNotFound
		}
		appErr := errs.New(sErr.Code, status, sErr.Reason, sErr.Message)
		if len(sErr.CyclePath) > 0 {
			appErr = appErr.WithDetail("cyclePath", sErr.CyclePath)
		}
		return appErr
	}
	return err
}

// ============================================================================
// Idempotency Cache (15-min TTL per D02 §6.6)
// ============================================================================

func hashJSON(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *DomainService) checkIdempotency(rc reqctx.RequestContext, action, idemKey, fingerprint string) (any, bool, error) {
	idemKey = strings.TrimSpace(idemKey)
	if idemKey == "" {
		return nil, false, nil
	}
	cacheKey := rc.TenantID + "|" + rc.ActorID + "|" + action + "|" + idemKey
	now := s.nowMs()
	s.idemMu.Lock()
	defer s.idemMu.Unlock()

	ent, ok := s.idemCache[cacheKey]
	if !ok || now >= ent.expiresAtMs {
		delete(s.idemCache, cacheKey)
		return nil, false, nil
	}
	if ent.payloadHash != fingerprint {
		return nil, false, errs.New(CodeIdempotencyMismatch, http.StatusConflict, "IDEMPOTENCY_PAYLOAD_CHANGED", "复用相同幂等键但请求载荷不一致")
	}
	return ent.response, true, nil
}

func (s *DomainService) storeIdempotency(rc reqctx.RequestContext, action, idemKey, fingerprint string, resp any) {
	idemKey = strings.TrimSpace(idemKey)
	if idemKey == "" {
		return
	}
	cacheKey := rc.TenantID + "|" + rc.ActorID + "|" + action + "|" + idemKey
	now := s.nowMs()
	s.idemMu.Lock()
	if len(s.idemCache) >= 4096 {
		for k, v := range s.idemCache {
			if now >= v.expiresAtMs {
				delete(s.idemCache, k)
			}
		}
		if len(s.idemCache) >= 4096 {
			clear(s.idemCache)
		}
	}
	s.idemCache[cacheKey] = idemEntry{
		payloadHash: fingerprint,
		response:    resp,
		expiresAtMs: now + 15*60*1000,
	}
	s.idemMu.Unlock()
}

// ============================================================================
// Low-Level SQL Scanners & Writers (Strict tenant_id Scoping)
// ============================================================================

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProjectSingleRow(r rowScanner, tenantID string) (ProjectDTO, error) {
	var p ProjectDTO
	var actBsl sql.NullString
	var compAt, archAt sql.NullInt64
	err := r.Scan(
		&p.ID, &p.WorkspaceID, &p.CalendarID, &p.Code, &p.Name, &p.Description,
		&p.Status, &p.HealthStatus, &p.HealthScore,
		&p.AnchorStartSlot, &p.CalcStartSlot, &p.CalcEndSlot,
		&p.ProgressPct, &p.TaskCount, &p.CriticalTaskCount,
		&actBsl, &p.TemplateSlug, &p.SettingsJSON, &p.OwnerID,
		&p.Rev, &compAt, &archAt, &p.CreatedAtMs, &p.UpdatedAtMs,
	)
	if err != nil {
		return p, err
	}
	p.TenantID = tenantID
	if p.SettingsJSON != "" && p.SettingsJSON != "{}" {
		var meta struct {
			FolderID string `json:"folderId"`
		}
		if json.Unmarshal([]byte(p.SettingsJSON), &meta) == nil && meta.FolderID != "" {
			p.FolderID = meta.FolderID
		}
	}
	if actBsl.Valid {
		s := actBsl.String
		p.ActiveBaselineID = &s
	}
	if compAt.Valid {
		v := compAt.Int64
		p.CompletedAtMs = &v
	}
	if archAt.Valid {
		v := archAt.Int64
		p.ArchivedAtMs = &v
	}
	return p, nil
}

func scanProjectRow(rows *sql.Rows, tenantID string) (ProjectDTO, error) {
	return scanProjectSingleRow(rows, tenantID)
}

func (s *DomainService) loadProjectInTx(ctx context.Context, tx db.Tx, tenantID, projectID string) (ProjectDTO, error) {
	row := tx.QueryRowContext(ctx, `
		SELECT id, workspace_id, calendar_id, code, name, description, status, health_status, health_score,
		       anchor_start_slot, calc_start_slot, calc_end_slot, progress_pct, task_count, critical_task_count,
		       active_baseline_id, template_slug, settings_json, owner_id, rev, completed_at_ms, archived_at_ms,
		       created_at_ms, updated_at_ms
		FROM phg_projects WHERE tenant_id = ? AND id = ?`, tenantID, projectID)
	prj, err := scanProjectSingleRow(row, tenantID)
	if errors.Is(err, db.ErrNoRows) {
		return prj, errs.New(CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
	}
	return prj, err
}

func (s *DomainService) bumpProjectRevInTx(ctx context.Context, tx db.Tx, tenantID, projectID string, expectedRev, nowMs int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE phg_projects SET rev = rev + 1, updated_at_ms = ? WHERE tenant_id = ? AND id = ? AND rev = ?`,
		nowMs, tenantID, projectID, expectedRev)
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突")
	}
	return nil
}

func (s *DomainService) existsMilestoneInProjectInTx(ctx context.Context, tx db.Tx, tenantID, projectID, milestoneID string) (bool, error) {
	var cnt int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_milestones WHERE tenant_id = ? AND project_id = ? AND id = ?`, tenantID, projectID, milestoneID).Scan(&cnt)
	return cnt == 1, err
}

func (s *DomainService) loadMilestonesRead(ctx context.Context, tenantID, projectID string) ([]*Milestone, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, name, description, target_slot, predicted_slot, status, owner_id, sort_key, deliverable_urls_json, achieved_at_ms, created_at_ms, updated_at_ms
		FROM phg_milestones WHERE tenant_id = ? AND project_id = ? ORDER BY sort_key ASC`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanMilestonesRows(rows, tenantID)
}

func (s *DomainService) loadMilestonesInTx(ctx context.Context, tx db.Tx, tenantID, projectID string) ([]*Milestone, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, project_id, name, description, target_slot, predicted_slot, status, owner_id, sort_key, deliverable_urls_json, achieved_at_ms, created_at_ms, updated_at_ms
		FROM phg_milestones WHERE tenant_id = ? AND project_id = ? ORDER BY sort_key ASC`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanMilestonesRows(rows, tenantID)
}

func scanMilestonesRows(rows *sql.Rows, tenantID string) ([]*Milestone, error) {
	var out []*Milestone
	for rows.Next() {
		var m Milestone
		var owner sql.NullString
		var achAt sql.NullInt64
		var urlsJSON string
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.Name, &m.Description, &m.TargetSlot, &m.PredictedSlot, &m.Status, &owner, &m.SortKey, &urlsJSON, &achAt, &m.CreatedAtMs, &m.UpdatedAtMs); err != nil {
			return nil, err
		}
		m.TenantID = tenantID
		if owner.Valid && owner.String != "" {
			v := owner.String
			m.OwnerID = &v
		}
		if achAt.Valid {
			v := achAt.Int64
			m.AchievedAtMs = &v
		}
		_ = json.Unmarshal([]byte(urlsJSON), &m.DeliverableURLs)
		out = append(out, &m)
	}
	return out, rows.Err()
}

func (s *DomainService) loadTasksRead(ctx context.Context, tenantID, projectID string) ([]*Task, error) {
	rows, err := s.db.QueryContext(ctx, selectTasksSQL, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanTasksRows(rows, tenantID)
}

func (s *DomainService) loadTasksInTx(ctx context.Context, tx db.Tx, tenantID, projectID string) ([]*Task, error) {
	rows, err := tx.QueryContext(ctx, selectTasksSQL, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanTasksRows(rows, tenantID)
}

const selectTasksSQL = `
SELECT id, project_id, parent_task_id, milestone_id, wbs_depth, sort_key, kanban_sort_key, is_summary,
       title, description, internal_note, status, priority, assignee_id, allocation_pct,
       duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot,
       total_float_half_days, free_float_half_days, is_critical, progress_pct, blocked_reason,
       tags_json, deliverable_urls_json, created_by, completed_at_ms, created_at_ms, updated_at_ms,
       item_type, actual_start_slot, actual_end_slot, planned_hours_override_tenths
FROM phg_tasks WHERE tenant_id = ? AND project_id = ?`

func (s *DomainService) loadTaskByIDRead(ctx context.Context, tenantID, projectID, taskID string) (*Task, error) {
	rows, err := s.db.QueryContext(ctx, selectTasksSQL+` AND id = ? LIMIT 1`, tenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list, err := scanTasksRows(rows, tenantID)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
	}
	return list[0], nil
}

func (s *DomainService) existsWorkspaceMemberInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, userID string) (bool, error) {
	var cnt int
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1)
		FROM phg_workspace_members wm
		JOIN phg_users u ON u.id = wm.user_id AND u.tenant_id = wm.tenant_id
		WHERE wm.tenant_id = ? AND wm.workspace_id = ? AND wm.user_id = ? AND u.status = 'active'`,
		tenantID, workspaceID, userID).Scan(&cnt)
	return cnt > 0, err
}

func scanTasksRows(rows *sql.Rows, tenantID string) ([]*Task, error) {
	var out []*Task
	for rows.Next() {
		var t Task
		var pID, mID, aID sql.NullString
		var compAt, actStart, actEnd, phTenths sql.NullInt64
		var tagsJSON, urlsJSON string
		if err := rows.Scan(
			&t.ID, &t.ProjectID, &pID, &mID, &t.WBSDepth, &t.SortKey, &t.KanbanSortKey, &t.IsSummary,
			&t.Title, &t.Description, &t.InternalNote, &t.Status, &t.Priority, &aID, &t.AllocationPct,
			&t.DurationHalfDays, &t.ConstraintStartSlot, &t.StartSlot, &t.EndSlot, &t.LSSlot, &t.LFSlot,
			&t.TotalFloatHalfDays, &t.FreeFloatHalfDays, &t.IsCritical, &t.ProgressPct, &t.BlockedReason,
			&tagsJSON, &urlsJSON, &t.CreatedBy, &compAt, &t.CreatedAtMs, &t.UpdatedAtMs,
			&t.ItemType, &actStart, &actEnd, &phTenths,
		); err != nil {
			return nil, err
		}
		t.ActualStartSlot = nullIntPtr(actStart)
		t.ActualEndSlot = nullIntPtr(actEnd)
		t.PlannedHoursOverrideTenths = nullIntPtr(phTenths)
		t.TenantID = tenantID
		if pID.Valid && pID.String != "" {
			v := pID.String
			t.ParentTaskID = &v
		}
		if mID.Valid && mID.String != "" {
			v := mID.String
			t.MilestoneID = &v
		}
		if aID.Valid && aID.String != "" {
			v := aID.String
			t.AssigneeID = &v
		}
		if compAt.Valid {
			v := compAt.Int64
			t.CompletedAtMs = &v
		}
		_ = json.Unmarshal([]byte(tagsJSON), &t.Tags)
		_ = json.Unmarshal([]byte(urlsJSON), &t.DeliverableURLs)
		out = append(out, &t)
	}
	return out, rows.Err()
}

func (s *DomainService) loadDepsRead(ctx context.Context, tenantID, projectID string) ([]cpm.DependencyEdge, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, pred_task_id, succ_task_id, dep_type, lag_half_days
		FROM phg_dependencies WHERE tenant_id = ? AND project_id = ? ORDER BY id ASC`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanDepsRows(rows)
}

func (s *DomainService) loadDepsInTx(ctx context.Context, tx db.Tx, tenantID, projectID string) ([]cpm.DependencyEdge, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, pred_task_id, succ_task_id, dep_type, lag_half_days
		FROM phg_dependencies WHERE tenant_id = ? AND project_id = ? ORDER BY id ASC`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanDepsRows(rows)
}

func scanDepsRows(rows *sql.Rows) ([]cpm.DependencyEdge, error) {
	var out []cpm.DependencyEdge
	for rows.Next() {
		var d cpm.DependencyEdge
		var dt string
		if err := rows.Scan(&d.ID, &d.PredTaskID, &d.SuccTaskID, &dt, &d.LagHalfDays); err != nil {
			return nil, err
		}
		d.Type = cpm.DepType(dt)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *DomainService) loadBaselineAndBlob(ctx context.Context, tenantID, projectID, baselineID string) (BaselineDTO, BaselineSnapshotBlob, error) {
	var b BaselineDTO
	var blob BaselineSnapshotBlob
	var snapJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, project_id, name, note, captured_rev, project_start_slot, project_end_slot,
		       task_count, milestone_count, snapshot_json, captured_by, created_at_ms, updated_at_ms
		FROM phg_baselines WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, baselineID).
		Scan(&b.ID, &b.ProjectID, &b.Name, &b.Note, &b.CapturedRev, &b.ProjectStartSlot, &b.ProjectEndSlot,
			&b.TaskCount, &b.MilestoneCount, &snapJSON, &b.CapturedBy, &b.CreatedAtMs, &b.UpdatedAtMs)
	if errors.Is(err, db.ErrNoRows) {
		return b, blob, errs.New(CodeProjectNotFound, http.StatusNotFound, "BASELINE_NOT_FOUND", "计划基线不存在")
	}
	if err != nil {
		return b, blob, err
	}
	if err := json.Unmarshal([]byte(snapJSON), &blob); err != nil {
		return b, blob, err
	}
	return b, blob, nil
}

func (s *DomainService) loadWorkspaceUserDictEntries(ctx context.Context, tenantID, workspaceID string, userIDs []string) []CompactUserDictEntry {
	if len(userIDs) == 0 {
		return []CompactUserDictEntry{}
	}
	placeholders := make([]string, len(userIDs))
	args := make([]any, 0, len(userIDs)+2)
	args = append(args, tenantID, workspaceID)
	for i, uid := range userIDs {
		placeholders[i] = "?"
		args = append(args, uid)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.display_name, u.avatar_color
		FROM phg_users u
		JOIN phg_workspace_members wm ON wm.user_id = u.id AND wm.tenant_id = u.tenant_id
		WHERE u.tenant_id = ? AND wm.workspace_id = ? AND u.id IN (`+strings.Join(placeholders, ",")+`)`,
		args...)
	byID := make(map[string]CompactUserDictEntry, len(userIDs))
	if err == nil {
		for rows.Next() {
			var e CompactUserDictEntry
			if sErr := rows.Scan(&e.ID, &e.Name, &e.AvatarColor); sErr == nil {
				byID[e.ID] = e
			}
		}
		_ = rows.Close()
	}
	out := make([]CompactUserDictEntry, len(userIDs))
	for i, uid := range userIDs {
		if e, ok := byID[uid]; ok {
			out[i] = e
		} else {
			out[i] = CompactUserDictEntry{ID: uid, Name: "历史成员", AvatarColor: "#64748B"}
		}
	}
	return out
}

func (s *DomainService) loadWorkspaceUserNameMap(ctx context.Context, tenantID, workspaceID string) map[string]string {
	out := make(map[string]string)
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.display_name
		FROM phg_users u
		JOIN phg_workspace_members wm ON wm.user_id = u.id AND wm.tenant_id = u.tenant_id
		WHERE u.tenant_id = ? AND wm.workspace_id = ?`, tenantID, workspaceID)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid, name string
		if err := rows.Scan(&uid, &name); err == nil {
			out[uid] = name
		}
	}
	return out
}

func (s *DomainService) loadWorkspaceUserEmailMap(ctx context.Context, tenantID, workspaceID string) map[string]string {
	out := make(map[string]string)
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.email
		FROM phg_users u
		JOIN phg_workspace_members wm ON wm.user_id = u.id AND wm.tenant_id = u.tenant_id
		WHERE u.tenant_id = ? AND wm.workspace_id = ?`, tenantID, workspaceID)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid, email string
		if err := rows.Scan(&uid, &email); err == nil {
			out[uid] = email
		}
	}
	return out
}

func (s *DomainService) loadWorkspaceUserIDByEmailMap(ctx context.Context, tenantID, workspaceID string) map[string]string {
	out := make(map[string]string)
	rows, err := s.db.QueryContext(ctx, `
		SELECT u.id, u.email
		FROM phg_users u
		JOIN phg_workspace_members wm ON wm.user_id = u.id AND wm.tenant_id = u.tenant_id
		WHERE u.tenant_id = ? AND wm.workspace_id = ? AND u.status = 'active'`, tenantID, workspaceID)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid, email string
		if err := rows.Scan(&uid, &email); err == nil {
			out[strings.ToLower(strings.TrimSpace(email))] = uid
		}
	}
	return out
}

func insertMilestoneRowInTx(ctx context.Context, tx db.Tx, m *Milestone) error {
	urlsJSON := "[]"
	if len(m.DeliverableURLs) > 0 {
		b, _ := json.Marshal(m.DeliverableURLs)
		urlsJSON = string(b)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO phg_milestones (
			id, tenant_id, project_id, name, description, target_slot, predicted_slot,
			status, owner_id, sort_key, deliverable_urls_json, achieved_at_ms, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.TenantID, m.ProjectID, m.Name, m.Description, m.TargetSlot, m.PredictedSlot,
		m.Status, nullableString(m.OwnerID), m.SortKey, urlsJSON, nullableInt64(m.AchievedAtMs),
		m.CreatedAtMs, m.UpdatedAtMs)
	return err
}

func updateMilestoneRowInTx(ctx context.Context, tx db.Tx, m *Milestone) error {
	urlsJSON := "[]"
	if len(m.DeliverableURLs) > 0 {
		b, _ := json.Marshal(m.DeliverableURLs)
		urlsJSON = string(b)
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE phg_milestones
		SET name = ?, description = ?, target_slot = ?, predicted_slot = ?, status = ?,
		    owner_id = ?, sort_key = ?, deliverable_urls_json = ?, achieved_at_ms = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		m.Name, m.Description, m.TargetSlot, m.PredictedSlot, m.Status,
		nullableString(m.OwnerID), m.SortKey, urlsJSON, nullableInt64(m.AchievedAtMs), m.UpdatedAtMs,
		m.TenantID, m.ProjectID, m.ID)
	return err
}

func upsertMilestoneRowInTx(ctx context.Context, tx db.Tx, m *Milestone) error {
	var existTenant, existProj string
	err := tx.QueryRowContext(ctx,
		`SELECT tenant_id, project_id FROM phg_milestones WHERE id = ?`, m.ID,
	).Scan(&existTenant, &existProj)
	if errors.Is(err, db.ErrNoRows) {
		return insertMilestoneRowInTx(ctx, tx, m)
	}
	if err != nil {
		return err
	}
	if existTenant != m.TenantID || existProj != m.ProjectID {
		return nil
	}
	return updateMilestoneRowInTx(ctx, tx, m)
}

func insertTaskRowInTx(ctx context.Context, tx db.Tx, t *Task) error {
	tagsJSON := "[]"
	if len(t.Tags) > 0 {
		b, _ := json.Marshal(t.Tags)
		tagsJSON = string(b)
	}
	urlsJSON := "[]"
	if len(t.DeliverableURLs) > 0 {
		b, _ := json.Marshal(t.DeliverableURLs)
		urlsJSON = string(b)
	}
	alloc := t.AllocationPct
	if alloc < 10 {
		alloc = 100
	}
	kKey := t.KanbanSortKey
	if kKey == "" {
		kKey = "V"
	}
	sKey := t.SortKey
	if sKey == "" {
		sKey = "V"
	}
	createdBy := t.CreatedBy
	if createdBy == "" {
		createdBy = "usr_00000000000000000000"
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO phg_tasks (
			id, tenant_id, project_id, parent_task_id, milestone_id, wbs_depth, sort_key, kanban_sort_key,
			is_summary, title, description, internal_note, status, priority, assignee_id, allocation_pct,
			duration_half_days, constraint_start_slot, start_slot, end_slot, ls_slot, lf_slot,
			total_float_half_days, free_float_half_days, is_critical, progress_pct, blocked_reason,
			tags_json, deliverable_urls_json, created_by, completed_at_ms, created_at_ms, updated_at_ms,
			item_type, actual_start_slot, actual_end_slot, planned_hours_override_tenths
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.TenantID, t.ProjectID, nullableString(t.ParentTaskID), nullableString(t.MilestoneID),
		t.WBSDepth, sKey, kKey, t.IsSummary, t.Title, t.Description, t.InternalNote, t.Status, t.Priority,
		nullableString(t.AssigneeID), alloc, t.DurationHalfDays, t.ConstraintStartSlot,
		t.StartSlot, t.EndSlot, t.LSSlot, t.LFSlot, t.TotalFloatHalfDays, max(0, t.FreeFloatHalfDays),
		t.IsCritical, t.ProgressPct, t.BlockedReason, tagsJSON, urlsJSON, createdBy,
		nullableInt64(t.CompletedAtMs), t.CreatedAtMs, t.UpdatedAtMs,
		itemTypeOrDefault(t.ItemType), nullableInt(t.ActualStartSlot), nullableInt(t.ActualEndSlot), nullableInt(t.PlannedHoursOverrideTenths))
	return err
}

func updateTaskEditableColsInTx(ctx context.Context, tx db.Tx, t *Task) error {
	urlsJSON := "[]"
	if len(t.DeliverableURLs) > 0 {
		b, _ := json.Marshal(t.DeliverableURLs)
		urlsJSON = string(b)
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE phg_tasks
		SET milestone_id = ?, kanban_sort_key = ?, title = ?, description = ?, internal_note = ?,
		    status = ?, priority = ?, assignee_id = ?, allocation_pct = ?, duration_half_days = ?,
		    constraint_start_slot = ?, progress_pct = ?, blocked_reason = ?, deliverable_urls_json = ?,
		    completed_at_ms = ?, updated_at_ms = ?,
		    item_type = ?, actual_start_slot = ?, actual_end_slot = ?, planned_hours_override_tenths = ?
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		nullableString(t.MilestoneID), t.KanbanSortKey, t.Title, t.Description, t.InternalNote,
		t.Status, t.Priority, nullableString(t.AssigneeID), t.AllocationPct, t.DurationHalfDays,
		t.ConstraintStartSlot, t.ProgressPct, t.BlockedReason, urlsJSON,
		nullableInt64(t.CompletedAtMs), t.UpdatedAtMs,
		itemTypeOrDefault(t.ItemType), nullableInt(t.ActualStartSlot), nullableInt(t.ActualEndSlot), nullableInt(t.PlannedHoursOverrideTenths),
		t.TenantID, t.ProjectID, t.ID)
	return err
}

func updateTaskComputedColsInTx(ctx context.Context, tx db.Tx, t *Task) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE phg_tasks
		SET wbs_depth = ?, sort_key = ?, kanban_sort_key = ?, is_summary = ?, status = ?, assignee_id = ?,
		    duration_half_days = ?, constraint_start_slot = ?, start_slot = ?, end_slot = ?,
		    ls_slot = ?, lf_slot = ?, total_float_half_days = ?, free_float_half_days = ?,
		    is_critical = ?, progress_pct = ?, completed_at_ms = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		t.WBSDepth, t.SortKey, t.KanbanSortKey, t.IsSummary, t.Status, nullableString(t.AssigneeID),
		t.DurationHalfDays, t.ConstraintStartSlot, t.StartSlot, t.EndSlot,
		t.LSSlot, t.LFSlot, t.TotalFloatHalfDays, max(0, t.FreeFloatHalfDays),
		t.IsCritical, t.ProgressPct, nullableInt64(t.CompletedAtMs), t.UpdatedAtMs,
		t.TenantID, t.ProjectID, t.ID)
	return err
}

func upsertTaskRowInTx(ctx context.Context, tx db.Tx, t *Task) error {
	var existTenant, existProj string
	err := tx.QueryRowContext(ctx,
		`SELECT tenant_id, project_id FROM phg_tasks WHERE id = ?`, t.ID,
	).Scan(&existTenant, &existProj)
	if errors.Is(err, db.ErrNoRows) {
		return insertTaskRowInTx(ctx, tx, t)
	}
	if err != nil {
		return err
	}
	if existTenant != t.TenantID || existProj != t.ProjectID {
		return nil
	}

	tagsJSON := "[]"
	if len(t.Tags) > 0 {
		b, _ := json.Marshal(t.Tags)
		tagsJSON = string(b)
	}
	urlsJSON := "[]"
	if len(t.DeliverableURLs) > 0 {
		b, _ := json.Marshal(t.DeliverableURLs)
		urlsJSON = string(b)
	}
	alloc := t.AllocationPct
	if alloc < 10 {
		alloc = 100
	}
	kKey := t.KanbanSortKey
	if kKey == "" {
		kKey = "V"
	}
	sKey := t.SortKey
	if sKey == "" {
		sKey = "V"
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE phg_tasks SET
			parent_task_id = ?,
			milestone_id = ?,
			wbs_depth = ?,
			sort_key = ?,
			kanban_sort_key = ?,
			is_summary = ?,
			title = ?,
			description = ?,
			internal_note = ?,
			status = ?,
			priority = ?,
			assignee_id = ?,
			allocation_pct = ?,
			duration_half_days = ?,
			constraint_start_slot = ?,
			start_slot = ?,
			end_slot = ?,
			ls_slot = ?,
			lf_slot = ?,
			total_float_half_days = ?,
			free_float_half_days = ?,
			is_critical = ?,
			progress_pct = ?,
			blocked_reason = ?,
			tags_json = ?,
			deliverable_urls_json = ?,
			completed_at_ms = ?,
			updated_at_ms = ?,
			item_type = ?,
			actual_start_slot = ?,
			actual_end_slot = ?,
			planned_hours_override_tenths = ?
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		nullableString(t.ParentTaskID), nullableString(t.MilestoneID),
		t.WBSDepth, sKey, kKey, t.IsSummary, t.Title, t.Description, t.InternalNote, t.Status, t.Priority,
		nullableString(t.AssigneeID), alloc, t.DurationHalfDays, t.ConstraintStartSlot,
		t.StartSlot, t.EndSlot, t.LSSlot, t.LFSlot, t.TotalFloatHalfDays, max(0, t.FreeFloatHalfDays),
		t.IsCritical, t.ProgressPct, t.BlockedReason, tagsJSON, urlsJSON,
		nullableInt64(t.CompletedAtMs), t.UpdatedAtMs,
		itemTypeOrDefault(t.ItemType), nullableInt(t.ActualStartSlot), nullableInt(t.ActualEndSlot), nullableInt(t.PlannedHoursOverrideTenths),
		t.TenantID, t.ProjectID, t.ID)
	return err
}

func insertDepRowInTx(ctx context.Context, tx db.Tx, tenantID, projectID string, d cpm.DependencyEdge, nowMs int64) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO phg_dependencies (
			id, tenant_id, project_id, pred_task_id, succ_task_id, dep_type, lag_half_days, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, tenantID, projectID, d.PredTaskID, d.SuccTaskID, string(d.Type), d.LagHalfDays, nowMs, nowMs)
	return err
}

// loadDepRowInTx loads one dependency edge of the project (404 when absent).
func loadDepRowInTx(ctx context.Context, tx db.Tx, tenantID, projectID, depID string) (cpm.DependencyEdge, error) {
	d := cpm.DependencyEdge{ID: depID}
	var depType string
	err := tx.QueryRowContext(ctx,
		`SELECT pred_task_id, succ_task_id, dep_type, lag_half_days FROM phg_dependencies WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, depID).Scan(&d.PredTaskID, &d.SuccTaskID, &depType, &d.LagHalfDays)
	if errors.Is(err, db.ErrNoRows) {
		return d, errs.New("PHG_CPM_DEPENDENCY_NOT_FOUND", http.StatusNotFound, "DEPENDENCY_NOT_FOUND", "依赖边不存在")
	}
	d.Type = cpm.DepType(depType)
	return d, err
}

func upsertDepRowInTx(ctx context.Context, tx db.Tx, tenantID, projectID string, d cpm.DependencyEdge, nowMs int64) error {
	var existTenant, existProj string
	err := tx.QueryRowContext(ctx,
		`SELECT tenant_id, project_id FROM phg_dependencies WHERE id = ?`, d.ID,
	).Scan(&existTenant, &existProj)
	if errors.Is(err, db.ErrNoRows) {
		return insertDepRowInTx(ctx, tx, tenantID, projectID, d, nowMs)
	}
	if err != nil {
		return err
	}
	if existTenant != tenantID || existProj != projectID {
		return nil
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE phg_dependencies
		SET dep_type = ?, lag_half_days = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		string(d.Type), d.LagHalfDays, nowMs, tenantID, projectID, d.ID)
	return err
}

func nullableString(p *string) any {
	if p == nil || *p == "" {
		return nil
	}
	return *p
}

func nullableInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullableInt(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullIntPtr(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

func itemTypeOrDefault(t string) string {
	if t == "" {
		return ItemTypeTask
	}
	return t
}

func applySiblingRebalanceInTx(ctx context.Context, tx db.Tx, tenantID, projectID string, patches []SiblingKeyPatch, nowMs int64) error {
	if len(patches) == 0 {
		return nil
	}
	for _, p := range patches {
		if _, err := tx.ExecContext(ctx, `UPDATE phg_tasks SET sort_key = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, "~"+p.TaskID, tenantID, projectID, p.TaskID); err != nil {
			return err
		}
	}
	for _, p := range patches {
		if _, err := tx.ExecContext(ctx, `UPDATE phg_tasks SET sort_key = ?, updated_at_ms = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, p.NewSortKey, nowMs, tenantID, projectID, p.TaskID); err != nil {
			return err
		}
	}
	return nil
}

func applyKanbanRebalanceInTx(ctx context.Context, tx db.Tx, tenantID, projectID string, patches []KanbanKeyPatch, nowMs int64) error {
	if len(patches) == 0 {
		return nil
	}
	for _, p := range patches {
		if _, err := tx.ExecContext(ctx, `UPDATE phg_tasks SET kanban_sort_key = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, "~"+p.TaskID, tenantID, projectID, p.TaskID); err != nil {
			return err
		}
	}
	for _, p := range patches {
		if _, err := tx.ExecContext(ctx, `UPDATE phg_tasks SET kanban_sort_key = ?, updated_at_ms = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, p.NewKanbanKey, nowMs, tenantID, projectID, p.TaskID); err != nil {
			return err
		}
	}
	return nil
}
