package portfolio

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// ListWorkspaceCrossDeps returns all cross-project dependencies in workspaceID (optionally filtered by projectID).
func (s *Service) ListWorkspaceCrossDeps(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectIDFilter string) ([]CrossDependencyDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	return s.queryCrossDeps(ctx, rc, workspaceID, strings.TrimSpace(projectIDFilter))
}

// ListProjectCrossDeps returns all upstream and downstream cross-project dependencies involving projectID.
func (s *Service) ListProjectCrossDeps(ctx context.Context, rc reqctx.RequestContext, projectID string) ([]CrossDependencyDTO, error) {
	wsID, _, err := s.authorizeProject(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, err
	}
	list, err := s.queryCrossDeps(ctx, rc, wsID, strings.TrimSpace(projectID))
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].SuccProjectID == projectID {
			list[i].Direction = "upstream"
		} else {
			list[i].Direction = "downstream"
		}
	}
	return list, nil
}

// ListCrossDepTargetCatalog returns lightweight tasks and milestones across visible workspace projects
// so UI pickers can select external predecessors/successors in a single request.
func (s *Service) ListCrossDepTargetCatalog(ctx context.Context, rc reqctx.RequestContext, workspaceID string) ([]CrossDepTargetCatalogDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	projects, err := s.loadVisibleWorkspaceProjects(ctx, rc, workspaceID, "", "")
	if err != nil {
		return nil, err
	}
	if len(projects) == 0 {
		return []CrossDepTargetCatalogDTO{}, nil
	}
	pids := make([]string, len(projects))
	placeholders := make([]string, len(projects))
	args := make([]any, 0, 1+len(projects))
	args = append(args, rc.TenantID)
	for i, p := range projects {
		pids[i] = p.ID
		placeholders[i] = "?"
		args = append(args, p.ID)
	}

	tasksByPrj := make(map[string][]CrossDepTargetOption)
	if tRows, tErr := s.db.QueryContext(ctx, `
		SELECT id, project_id, title, status, is_summary, start_slot, end_slot
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		  AND status <> 'cancelled'
		ORDER BY sort_key COLLATE "C" ASC`, args...); tErr == nil {
		for tRows.Next() {
			var pid string
			var opt CrossDepTargetOption
			var isSum, sSlot, eSlot int
			if tRows.Scan(&opt.ID, &pid, &opt.Title, &opt.Status, &isSum, &sSlot, &eSlot) == nil {
				opt.IsSummary = isSum == 1
				opt.StartDate = slotToDateISO(sSlot)
				opt.EndDate = endSlotToInclusiveDateISO(eSlot, sSlot)
				tasksByPrj[pid] = append(tasksByPrj[pid], opt)
			}
		}
		_ = tRows.Close()
	}

	mlsByPrj := make(map[string][]CrossDepTargetOption)
	if mRows, mErr := s.db.QueryContext(ctx, `
		SELECT id, project_id, name, status, target_slot, predicted_slot
		FROM phg_milestones
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY target_slot ASC, sort_key COLLATE "C" ASC`, args...); mErr == nil {
		for mRows.Next() {
			var pid string
			var opt CrossDepTargetOption
			var tSlot, pSlot int
			if mRows.Scan(&opt.ID, &pid, &opt.Title, &opt.Status, &tSlot, &pSlot) == nil {
				opt.StartDate = slotToDateISO(tSlot)
				opt.EndDate = slotToDateISO(pSlot)
				mlsByPrj[pid] = append(mlsByPrj[pid], opt)
			}
		}
		_ = mRows.Close()
	}

	out := make([]CrossDepTargetCatalogDTO, 0, len(projects))
	for _, p := range projects {
		tList := tasksByPrj[p.ID]
		if tList == nil {
			tList = []CrossDepTargetOption{}
		}
		mList := mlsByPrj[p.ID]
		if mList == nil {
			mList = []CrossDepTargetOption{}
		}
		out = append(out, CrossDepTargetCatalogDTO{
			ProjectID:  p.ID,
			Code:       p.Code,
			Name:       p.Name,
			Status:     p.Status,
			Tasks:      tList,
			Milestones: mList,
		})
	}
	return out, nil
}

func (s *Service) queryCrossDeps(ctx context.Context, rc reqctx.RequestContext, workspaceID, projectIDFilter string) ([]CrossDependencyDTO, error) {
	// Load visible projects & tenant users BEFORE opening rows cursor (P0-4 + SQL #4).
	visibleProjects, err := s.loadVisibleWorkspaceProjects(ctx, rc, workspaceID, "", "")
	if err != nil {
		return nil, err
	}
	visibleSet := make(map[string]struct{}, len(visibleProjects))
	for _, vp := range visibleProjects {
		visibleSet[vp.ID] = struct{}{}
	}
	users := s.loadTenantUsers(ctx, rc.TenantID)

	// The polymorphic predecessor (task or milestone) is LEFT JOINed so the list costs one query
	// regardless of how many dependencies the workspace has.
	query := `
		SELECT d.id, d.workspace_id, d.pred_project_id, pp.code, pp.name,
		       d.pred_target_type, d.pred_target_id,
		       d.succ_project_id, sp.code, sp.name, d.succ_task_id,
		       st.title, st.status, st.start_slot, st.end_slot, COALESCE(st.assignee_id, ''),
		       d.dep_type, d.lag_half_days, d.last_synced_slot,
		       d.created_by, d.created_at_ms, d.updated_at_ms,
		       CASE WHEN pt.id IS NULL THEN 0 ELSE 1 END, COALESCE(pt.title, ''), COALESCE(pt.status, ''),
		       COALESCE(pt.start_slot, 0), COALESCE(pt.end_slot, 0),
		       CASE WHEN pm.id IS NULL THEN 0 ELSE 1 END, COALESCE(pm.name, ''), COALESCE(pm.status, ''),
		       COALESCE(pm.target_slot, 0), COALESCE(pm.predicted_slot, 0)
		FROM phg_cross_dependencies d
		JOIN phg_projects pp ON pp.id = d.pred_project_id AND pp.tenant_id = d.tenant_id
		JOIN phg_projects sp ON sp.id = d.succ_project_id AND sp.tenant_id = d.tenant_id
		JOIN phg_tasks st ON st.id = d.succ_task_id AND st.tenant_id = d.tenant_id
		LEFT JOIN phg_tasks pt ON d.pred_target_type = ? AND pt.id = d.pred_target_id
		     AND pt.tenant_id = d.tenant_id AND pt.project_id = d.pred_project_id
		LEFT JOIN phg_milestones pm ON d.pred_target_type = ? AND pm.id = d.pred_target_id
		     AND pm.tenant_id = d.tenant_id AND pm.project_id = d.pred_project_id
		WHERE d.tenant_id = ? AND d.workspace_id = ?`
	args := []any{PredTargetTask, PredTargetMilestone, rc.TenantID, workspaceID}
	if projectIDFilter != "" {
		query += ` AND (d.pred_project_id = ? OR d.succ_project_id = ?)`
		args = append(args, projectIDFilter, projectIDFilter)
	}
	query += ` ORDER BY d.created_at_ms DESC, d.id DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	list := []CrossDependencyDTO{}
	for rows.Next() {
		var dto CrossDependencyDTO
		var pred crossDepPredecessor
		if err := rows.Scan(
			&dto.ID, &dto.WorkspaceID, &dto.PredProjectID, &dto.PredProjectCode, &dto.PredProjectName,
			&dto.PredTargetType, &dto.PredTargetID,
			&dto.SuccProjectID, &dto.SuccProjectCode, &dto.SuccProjectName, &dto.SuccTaskID,
			&dto.SuccTaskTitle, &dto.SuccTaskStatus, &dto.SuccStartSlot, &dto.SuccEndSlot, &dto.SuccAssigneeID,
			&dto.DepType, &dto.LagHalfDays, &dto.LastSyncedSlot,
			&dto.CreatedBy, &dto.CreatedAtMs, &dto.UpdatedAtMs,
			&pred.taskFound, &pred.taskTitle, &pred.taskStatus, &pred.taskStartSlot, &pred.taskEndSlot,
			&pred.mlsFound, &pred.mlsName, &pred.mlsStatus, &pred.mlsTargetSlot, &pred.mlsPredictedSlot,
		); err != nil {
			return nil, err
		}
		if !rc.IsProjectAllowed(dto.PredProjectID) || !rc.IsProjectAllowed(dto.SuccProjectID) {
			continue
		}
		if _, predVis := visibleSet[dto.PredProjectID]; !predVis {
			continue
		}
		if _, succVis := visibleSet[dto.SuccProjectID]; !succVis {
			continue
		}
		dto.SuccStartDate = slotToDateISO(dto.SuccStartSlot)
		dto.SuccEndDate = endSlotToInclusiveDateISO(dto.SuccEndSlot, dto.SuccStartSlot)
		if dto.SuccAssigneeID != "" {
			if u, ok := users[dto.SuccAssigneeID]; ok && u.Name != "" {
				dto.SuccAssigneeName = u.Name
			} else {
				dto.SuccAssigneeName = dto.SuccAssigneeID
			}
		}
		pred.applyTo(&dto)
		list = append(list, dto)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

// crossDepPredecessor is the LEFT JOINed predecessor target of one cross-project dependency row.
type crossDepPredecessor struct {
	taskFound                       int
	taskTitle, taskStatus           string
	taskStartSlot, taskEndSlot      int
	mlsFound                        int
	mlsName, mlsStatus              string
	mlsTargetSlot, mlsPredictedSlot int
}

func (p crossDepPredecessor) applyTo(dto *CrossDependencyDTO) {
	if dto.PredTargetType == PredTargetMilestone {
		if p.mlsFound == 0 {
			dto.PredTargetTitle = "(已删除里程碑)"
			return
		}
		dto.PredTargetTitle = p.mlsName
		dto.PredTargetStatus = p.mlsStatus
		dto.PredStartSlot = p.mlsTargetSlot
		if p.mlsPredictedSlot > 0 {
			dto.PredEndSlot = p.mlsPredictedSlot
		} else {
			dto.PredEndSlot = p.mlsTargetSlot
		}
		dto.PredStartDate = slotToDateISO(dto.PredStartSlot)
		dto.PredEndDate = slotToDateISO(dto.PredEndSlot)
		dto.IsDelayed = dto.PredEndSlot+dto.LagHalfDays > dto.SuccStartSlot
		return
	}
	if p.taskFound == 0 {
		dto.PredTargetTitle = "(已删除任务)"
		return
	}
	dto.PredTargetTitle = p.taskTitle
	dto.PredTargetStatus = p.taskStatus
	dto.PredStartSlot = p.taskStartSlot
	dto.PredEndSlot = p.taskEndSlot
	dto.PredStartDate = slotToDateISO(p.taskStartSlot)
	dto.PredEndDate = endSlotToInclusiveDateISO(p.taskEndSlot, p.taskStartSlot)
	refSlot := p.taskEndSlot
	if dto.DepType == CrossDepSS {
		refSlot = p.taskStartSlot
	}
	dto.IsDelayed = refSlot+dto.LagHalfDays > dto.SuccStartSlot
}

// CreateCrossDep creates a validated cross-project dependency (rejecting same-project, summary
// successor, duplicate, and cross-project cycles) and immediately aligns the successor if needed.
func (s *Service) CreateCrossDep(ctx context.Context, rc reqctx.RequestContext, workspaceID string, cmd CreateCrossDepCmd) (*CrossDependencyDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	if rc.IsKeyOrAgent() && !rc.HasScope("task:write") {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: task:write")
	}
	predPrj := strings.TrimSpace(cmd.PredProjectID)
	succPrj := strings.TrimSpace(cmd.SuccProjectID)
	predType := strings.ToLower(strings.TrimSpace(cmd.PredTargetType))
	if predType == "" {
		predType = PredTargetTask
	}
	predID := strings.TrimSpace(cmd.PredTargetID)
	succTaskID := strings.TrimSpace(cmd.SuccTaskID)
	depType := strings.ToUpper(strings.TrimSpace(cmd.DepType))
	if depType == "" {
		depType = CrossDepFS
	}

	if predPrj == "" || succPrj == "" || predID == "" || succTaskID == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "MISSING_CROSSDEP_FIELDS", "前置项目、前置节点、后置项目与后置任务均不能为空")
	}
	if predPrj == succPrj {
		return nil, errs.New(CodeCrossDepSameProj, http.StatusUnprocessableEntity, "SAME_PROJECT_USE_INTERNAL_DEP", "同项目任务请使用项目内标准依赖，跨项目依赖须连接不同项目")
	}
	if predType != PredTargetTask && predType != PredTargetMilestone {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PRED_TARGET_TYPE", "外部前置类型仅支持 task 或 milestone")
	}
	if depType != CrossDepFS && depType != CrossDepSS {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_CROSSDEP_TYPE", "跨项目依赖类型仅支持 FS 或 SS")
	}
	if cmd.LagHalfDays < -MaxCrossDepLagHalfDays || cmd.LagHalfDays > MaxCrossDepLagHalfDays {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_LAG_RANGE", "滞后量须在 -1460..1460 半天范围内")
	}

	// Verify per-project access when authorizer is configured.
	if pWs, _, err := s.authorizeProject(ctx, rc, predPrj, "project:read"); err != nil {
		return nil, err
	} else if pWs != workspaceID {
		return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PRED_PROJECT_WORKSPACE_MISMATCH", "前置项目不属于当前工作空间")
	}
	if sWs, _, err := s.authorizeProject(ctx, rc, succPrj, "task:write"); err != nil {
		return nil, err
	} else if sWs != workspaceID {
		return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "SUCC_PROJECT_WORKSPACE_MISMATCH", "后置项目不属于当前工作空间")
	}

	depID := newID(prefixCrossDep)
	now := s.nowMs()

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		// Validate both projects belong to tenant + workspace, and successor project is writable.
		var predStatus, succStatus string
		if err := tx.QueryRowContext(txCtx, `SELECT status FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, predPrj).Scan(&predStatus); err != nil {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PRED_PROJECT_NOT_FOUND", "前置项目不存在")
		}
		if err := tx.QueryRowContext(txCtx, `SELECT status FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, succPrj).Scan(&succStatus); err != nil {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "SUCC_PROJECT_NOT_FOUND", "后置项目不存在")
		}
		if succStatus == project.ProjectArchived || succStatus == project.ProjectCompleted {
			return errs.New(CodeProjectReadonly, http.StatusConflict, "SUCC_PROJECT_READONLY", "后置项目已结项或归档，无法添加跨项目依赖")
		}

		// Validate predecessor node exists in predPrj.
		if predType == PredTargetMilestone {
			var cnt int
			if err := tx.QueryRowContext(txCtx, `SELECT COUNT(1) FROM phg_milestones WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				rc.TenantID, predPrj, predID).Scan(&cnt); err != nil || cnt == 0 {
				return errs.New(CodeNotFound, http.StatusNotFound, "PRED_MILESTONE_NOT_FOUND", "指定的前置里程碑不存在于前置项目中")
			}
		} else {
			var pStatus string
			if err := tx.QueryRowContext(txCtx, `SELECT status FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				rc.TenantID, predPrj, predID).Scan(&pStatus); err != nil {
				return errs.New(CodeNotFound, http.StatusNotFound, "PRED_TASK_NOT_FOUND", "指定的前置任务不存在于前置项目中")
			}
			if pStatus == project.StatusCancelled {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "PRED_TASK_CANCELLED", "无法依赖已取消的任务")
			}
		}

		// Validate successor leaf task exists in succPrj.
		var succIsSummary int
		var succTaskStatus string
		if err := tx.QueryRowContext(txCtx, `SELECT is_summary, status FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, succPrj, succTaskID).Scan(&succIsSummary, &succTaskStatus); err != nil {
			return errs.New(CodeNotFound, http.StatusNotFound, "SUCC_TASK_NOT_FOUND", "指定的后置任务不存在于后置项目中")
		}
		if succIsSummary == 1 {
			return errs.New(CodeCrossDepSummary, http.StatusUnprocessableEntity, "SUMMARY_TASK_CANNOT_BE_SUCCESSOR", "汇总父任务不可作为跨项目依赖的后置节点，请选择叶子任务")
		}
		if succTaskStatus == project.StatusCancelled {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "SUCC_TASK_CANCELLED", "无法为已取消的任务添加外部前置")
		}

		// Cycle check across the combined cross-project + intra-project dependency graph!
		hasCycle, err := s.wouldCreateCrossProjectCycleInTx(txCtx, tx, rc.TenantID, workspaceID, predType, predID, succTaskID)
		if err != nil {
			return err
		}
		if hasCycle {
			return errs.New(CodeCrossDepCycle, http.StatusUnprocessableEntity, "CROSS_PROJECT_CYCLE_DETECTED", "检测到跨项目循环依赖，无法建立此连接")
		}

		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_cross_dependencies (
				id, tenant_id, workspace_id, pred_project_id, pred_target_type, pred_target_id,
				succ_project_id, succ_task_id, dep_type, lag_half_days, last_synced_slot,
				created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, -1, ?, ?, ?)`,
			depID, rc.TenantID, workspaceID, predPrj, predType, predID,
			succPrj, succTaskID, depType, cmd.LagHalfDays,
			rc.ActorID, now, now,
		); err != nil {
			if db.IsUniqueConflict(err) {
				return errs.New(CodeCrossDepDuplicate, http.StatusConflict, "CROSSDEP_ALREADY_EXISTS", "相同的跨项目依赖已存在")
			}
			return err
		}

		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "crossdep.create",
			RiskLevel:     "L1",
			TargetType:    "cross_dependency",
			TargetID:      depID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"predProjectId":  predPrj,
				"predTargetType": predType,
				"predTargetId":   predID,
				"succProjectId":  succPrj,
				"succTaskId":     succTaskID,
				"depType":        depType,
				"lagHalfDays":    cmd.LagHalfDays,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}

	// Run initial schedule alignment so successor immediately respects the external predecessor!
	s.alignCrossDepsForPredecessor(ctx, rc.TenantID, workspaceID, predPrj, predType, predID, rc.ActorID, 0)

	list, err := s.queryCrossDeps(ctx, rc, workspaceID, succPrj)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == depID {
			cp := list[i]
			return &cp, nil
		}
	}
	return nil, errs.New(CodeCrossDepNotFound, http.StatusNotFound, "CROSSDEP_NOT_FOUND", "跨项目依赖不存在")
}

// DeleteCrossDep removes a cross-project dependency link and, when releaseConstraint is true,
// releases or lowers the downstream task's constraint_start_slot if it was auto-pinned by this link.
func (s *Service) DeleteCrossDep(ctx context.Context, rc reqctx.RequestContext, workspaceID, depID string, releaseConstraint bool) (bool, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return false, err
	}
	if rc.IsKeyOrAgent() && !rc.HasScope("task:write") {
		return false, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_SCOPE_NOT_GRANTED", "API 密钥缺少所需权限: task:write")
	}
	var predPrj, succPrj string
	err := s.db.QueryRowContext(ctx, `
		SELECT pred_project_id, succ_project_id FROM phg_cross_dependencies
		WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
		rc.TenantID, workspaceID, depID).Scan(&predPrj, &succPrj)
	if errors.Is(err, db.ErrNoRows) {
		return false, errs.New(CodeCrossDepNotFound, http.StatusNotFound, "CROSSDEP_NOT_FOUND", "跨项目依赖不存在或无权访问")
	}
	if err != nil {
		return false, err
	}
	if pWs, _, err := s.authorizeProject(ctx, rc, predPrj, "project:read"); err != nil {
		return false, err
	} else if pWs != workspaceID {
		return false, errs.New(CodeCrossDepNotFound, http.StatusNotFound, "CROSSDEP_NOT_FOUND", "跨项目依赖不存在或无权访问")
	}
	if sWs, _, err := s.authorizeProject(ctx, rc, succPrj, "task:write"); err != nil {
		return false, err
	} else if sWs != workspaceID {
		return false, errs.New(CodeCrossDepNotFound, http.StatusNotFound, "CROSSDEP_NOT_FOUND", "跨项目依赖不存在或无权访问")
	}

	now := s.nowMs()
	var txSuccPrj, txSuccTaskID string
	var txLastSyncedSlot int
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		err := tx.QueryRowContext(txCtx, `
			SELECT succ_project_id, succ_task_id, last_synced_slot FROM phg_cross_dependencies
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, depID).Scan(&txSuccPrj, &txSuccTaskID, &txLastSyncedSlot)
		if errors.Is(err, db.ErrNoRows) {
			return errs.New(CodeCrossDepNotFound, http.StatusNotFound, "CROSSDEP_NOT_FOUND", "跨项目依赖不存在或无权访问")
		}
		if err != nil {
			return err
		}
		var succStatus string
		if err := tx.QueryRowContext(txCtx, `
			SELECT status FROM phg_projects WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, txSuccPrj).Scan(&succStatus); err != nil {
			return errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "SUCC_PROJECT_NOT_FOUND", "后置项目不存在")
		}
		if succStatus == project.ProjectArchived || succStatus == project.ProjectCompleted {
			return errs.New(CodeProjectReadonly, http.StatusConflict, "SUCC_PROJECT_READONLY", "后置项目已结项或归档，无法删除跨项目依赖")
		}
		if _, err := tx.ExecContext(txCtx, `
			DELETE FROM phg_cross_dependencies
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, depID); err != nil {
			return err
		}
		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "crossdep.delete",
			RiskLevel:     "L1",
			TargetType:    "cross_dependency",
			TargetID:      depID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"workspaceId":       workspaceID,
				"succProjectId":     txSuccPrj,
				"succTaskId":        txSuccTaskID,
				"releaseConstraint": releaseConstraint,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return false, err
	}

	released := false
	if releaseConstraint && txLastSyncedSlot >= 0 {
		released = s.releaseDownstreamConstraintIfAutoPinned(ctx, rc.TenantID, txSuccPrj, txSuccTaskID, txLastSyncedSlot, rc.ActorID)
	}
	return released, nil
}

// releaseDownstreamConstraintIfAutoPinned checks whether a downstream task's constraint_start_slot
// matches removedLastSyncedSlot (meaning it was auto-pinned by the removed cross-dependency rather than
// manually edited elsewhere). If so, it either lowers the constraint to the highest remaining cross-dep
// requirement or clears it (-1) so CPM pulls the task back naturally.
func (s *Service) releaseDownstreamConstraintIfAutoPinned(
	ctx context.Context,
	tenantID, succProjectID, succTaskID string,
	removedLastSyncedSlot int,
	actorID string,
) bool {
	if s.prjSvc == nil || removedLastSyncedSlot < 0 || succProjectID == "" || succTaskID == "" {
		return false
	}
	var succCalID, succPrjStatus string
	if err := s.db.QueryRowContext(ctx, `
		SELECT calendar_id, status FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		tenantID, succProjectID).Scan(&succCalID, &succPrjStatus); err != nil {
		return false
	}
	if succPrjStatus == project.ProjectArchived || succPrjStatus == project.ProjectCompleted {
		return false
	}

	var succIsSummary int
	var succStatus string
	var succConstraint int
	if err := s.db.QueryRowContext(ctx, `
		SELECT is_summary, status, constraint_start_slot
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, succProjectID, succTaskID).Scan(&succIsSummary, &succStatus, &succConstraint); err != nil {
		return false
	}
	if succIsSummary == 1 || succStatus == project.StatusDone || succStatus == project.StatusCancelled {
		return false
	}
	// Only release if the task's current constraint matches the deleted cross-dep's lastSyncedSlot.
	if succConstraint < 0 || succConstraint != removedLastSyncedSlot {
		return false
	}

	type remainingDep struct {
		predPrjID      string
		predType       string
		predID         string
		depType        string
		lagHalfDays    int
		lastSyncedSlot int
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT pred_project_id, pred_target_type, pred_target_id, dep_type, lag_half_days, last_synced_slot
		FROM phg_cross_dependencies
		WHERE tenant_id = ? AND succ_project_id = ? AND succ_task_id = ?`,
		tenantID, succProjectID, succTaskID)
	if err != nil {
		return false
	}
	var remaining []remainingDep
	for rows.Next() {
		var r remainingDep
		if rows.Scan(&r.predPrjID, &r.predType, &r.predID, &r.depType, &r.lagHalfDays, &r.lastSyncedSlot) == nil {
			remaining = append(remaining, r)
		}
	}
	_ = rows.Close()

	maxSlot := -1
	if len(remaining) > 0 {
		cal := s.loadCompiledCalendar(ctx, tenantID, succCalID)
		for _, r := range remaining {
			slot := r.lastSyncedSlot
			var baseSlot int
			found := false
			if r.predType == PredTargetMilestone {
				var tSlot, pSlot int
				if s.db.QueryRowContext(ctx, `SELECT target_slot, predicted_slot FROM phg_milestones WHERE tenant_id = ? AND project_id = ? AND id = ?`,
					tenantID, r.predPrjID, r.predID).Scan(&tSlot, &pSlot) == nil {
					baseSlot = pSlot
					if baseSlot <= 0 {
						baseSlot = tSlot
					}
					found = true
				}
			} else {
				var sSlot, eSlot int
				if s.db.QueryRowContext(ctx, `SELECT start_slot, end_slot FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
					tenantID, r.predPrjID, r.predID).Scan(&sSlot, &eSlot) == nil {
					baseSlot = eSlot
					if r.depType == CrossDepSS {
						baseSlot = sSlot
					}
					found = true
				}
			}
			if found {
				var recomputed int
				var cErr error
				if r.lagHalfDays != 0 {
					recomputed, cErr = cal.AddWorkingHalfDays(baseSlot, r.lagHalfDays)
				} else {
					recomputed, cErr = cal.NextWorkingSlot(baseSlot)
				}
				if cErr == nil {
					slot = recomputed
				}
			}
			if slot > maxSlot {
				maxSlot = slot
			}
		}
	}

	targetConstraint := -1
	if maxSlot >= 0 {
		targetConstraint = maxSlot
	}
	if targetConstraint == succConstraint {
		return false
	}

	sysActor := actorID
	if sysActor == "" {
		sysActor = "system"
	}
	sysRC := reqctx.RequestContext{
		TenantID:      tenantID,
		ActorID:       sysActor,
		PrincipalType: reqctx.PrincipalSystem,
	}
	mut, err := s.prjSvc.UpdateTask(ctx, sysRC, project.UpdateTaskCmd{
		ProjectID:           succProjectID,
		TaskID:              succTaskID,
		ConstraintStartSlot: &targetConstraint,
	})
	if err != nil {
		return false
	}
	if s.collab != nil && mut != nil {
		s.collab.BroadcastExternalMutation(tenantID, succProjectID, "crossdep.release", mut.NewRev)
	}
	return true
}

// wouldCreateCrossProjectCycleInTx checks reachability from succTaskID back to predTargetID
// across BOTH intra-project dependencies (phg_dependencies + milestone task bindings) AND
// cross-project dependencies (phg_cross_dependencies).
func (s *Service) wouldCreateCrossProjectCycleInTx(
	ctx context.Context,
	tx db.Tx,
	tenantID, workspaceID, predType, predID, succTaskID string,
) (bool, error) {
	adj, err := loadWorkspaceDepGraphInTx(ctx, tx, tenantID, workspaceID)
	if err != nil {
		return false, err
	}
	target := depGraphTaskKey(predID)
	if predType == PredTargetMilestone {
		target = depGraphMilestoneKey(predID)
	}
	// Adding pred -> succ closes a loop when pred is already reachable from succ.
	return depGraphReaches(adj, depGraphTaskKey(succTaskID), target), nil
}

// CheckIntraDepsInTx implements project.CrossDepCycleChecker: it rejects new dependency edges inside
// projectID that close a cycle through cross-project dependencies. Such a cycle can never be satisfied,
// and the event-driven alignment would keep pushing its tasks later. It runs inside the transaction that
// wrote the edges, after the project's own CPM pass has ruled out purely intra-project cycles.
func (s *Service) CheckIntraDepsInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID, projectID string, edges []cpm.DependencyEdge) error {
	if len(edges) == 0 {
		return nil
	}
	// A cycle through an edge inside projectID has to leave the project and come back, which needs at least
	// one outgoing and one incoming cross-project dependency; skip loading the workspace graph otherwise.
	var hasOut, hasIn int
	if err := tx.QueryRowContext(ctx, `
		SELECT
			EXISTS (SELECT 1 FROM phg_cross_dependencies WHERE tenant_id = ? AND pred_project_id = ?),
			EXISTS (SELECT 1 FROM phg_cross_dependencies WHERE tenant_id = ? AND succ_project_id = ?)`,
		tenantID, projectID, tenantID, projectID).Scan(&hasOut, &hasIn); err != nil {
		return err
	}
	if hasOut == 0 || hasIn == 0 {
		return nil
	}
	adj, err := loadWorkspaceDepGraphInTx(ctx, tx, tenantID, workspaceID)
	if err != nil {
		return err
	}
	for _, e := range edges {
		if depGraphReaches(adj, depGraphTaskKey(e.SuccTaskID), depGraphTaskKey(e.PredTaskID)) {
			return errs.New(CodeCrossDepCycle, http.StatusUnprocessableEntity, "CROSS_PROJECT_CYCLE_DETECTED",
				"该依赖会与跨项目依赖形成循环，无法建立此连接").
				WithDetail("predTaskId", e.PredTaskID).WithDetail("succTaskId", e.SuccTaskID)
		}
	}
	return nil
}

func depGraphTaskKey(taskID string) string     { return "t:" + taskID }
func depGraphMilestoneKey(mlsID string) string { return "m:" + mlsID }

// loadWorkspaceDepGraphInTx builds the workspace-wide dependency graph: cross-project edges, intra-project
// task dependencies and task -> milestone bindings (so milestone predecessors take part in cycles).
func loadWorkspaceDepGraphInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID string) (map[string][]string, error) {
	adj := make(map[string][]string)
	addEdges := func(query string, edge func(a, b, c string), cols int, args ...any) error {
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var a, b, c string
		dest := []any{&a, &b, &c}[:cols]
		for rows.Next() {
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			edge(a, b, c)
		}
		return rows.Err()
	}

	if err := addEdges(`
		SELECT pred_target_type, pred_target_id, succ_task_id
		FROM phg_cross_dependencies
		WHERE tenant_id = ? AND workspace_id = ?`,
		func(predType, predID, succID string) {
			from := depGraphTaskKey(predID)
			if predType == PredTargetMilestone {
				from = depGraphMilestoneKey(predID)
			}
			adj[from] = append(adj[from], depGraphTaskKey(succID))
		}, 3, tenantID, workspaceID); err != nil {
		return nil, err
	}
	if err := addEdges(`
		SELECT d.pred_task_id, d.succ_task_id
		FROM phg_dependencies d
		JOIN phg_projects p ON p.id = d.project_id AND p.tenant_id = d.tenant_id
		WHERE d.tenant_id = ? AND p.workspace_id = ?`,
		func(predID, succID, _ string) {
			adj[depGraphTaskKey(predID)] = append(adj[depGraphTaskKey(predID)], depGraphTaskKey(succID))
		}, 2, tenantID, workspaceID); err != nil {
		return nil, err
	}
	if err := addEdges(`
		SELECT t.id, t.milestone_id
		FROM phg_tasks t
		JOIN phg_projects p ON p.id = t.project_id AND p.tenant_id = t.tenant_id
		WHERE t.tenant_id = ? AND p.workspace_id = ? AND t.milestone_id IS NOT NULL AND t.milestone_id <> ''`,
		func(taskID, mlsID, _ string) {
			adj[depGraphTaskKey(taskID)] = append(adj[depGraphTaskKey(taskID)], depGraphMilestoneKey(mlsID))
		}, 2, tenantID, workspaceID); err != nil {
		return nil, err
	}
	return adj, nil
}

// depGraphReaches reports whether target is reachable from start (BFS).
func depGraphReaches(adj map[string][]string, start, target string) bool {
	visited := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == target {
			return true
		}
		for _, nxt := range adj[cur] {
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return false
}

// ============================================================================
// Domain Event Subscriber: Automatic Cross-Project Alignment & Delay Notification
// ============================================================================

// HandleEvent subscribes to the PhaseGrid domain event bus (registered in httpserver/portfolio.go).
// When an upstream task or milestone shifts, downstream tasks in other projects are rescheduled
// via project.Service.RescheduleTask (normal CPM recompute) and crossdep.delayed is published on slip.
func (s *Service) HandleEvent(ctx context.Context, ev events.Event) {
	if s == nil || s.db == nil || ev.TenantID == "" {
		return
	}
	switch ev.Type {
	case events.TaskRescheduled, events.TaskUpdated, events.TaskStatusChanged, events.TaskMoved:
		s.handleTaskScheduleEvent(ctx, ev)
	case events.DependencyLinked, events.DependencyUpdated, events.DependencyUnlinked:
		s.handleDependencyCascadeEvent(ctx, ev)
	case events.MilestoneUpdated, events.MilestoneSignedOff:
		s.handleMilestoneScheduleEvent(ctx, ev)
	case events.TaskDeleted:
		if ev.TargetID != "" {
			s.cleanupDeletedPredecessorCrossDeps(ctx, ev.TenantID, PredTargetTask, ev.TargetID, ev.ActorID)
		}
	case events.MilestoneDeleted:
		if ev.TargetID != "" {
			s.cleanupDeletedPredecessorCrossDeps(ctx, ev.TenantID, PredTargetMilestone, ev.TargetID, ev.ActorID)
		}
	}
}

func (s *Service) cleanupDeletedPredecessorCrossDeps(ctx context.Context, tenantID, predTargetType, predTargetID, actorID string) {
	type affectedSucc struct {
		succProjectID  string
		succTaskID     string
		lastSyncedSlot int
	}
	var affected []affectedSucc
	if rows, err := s.db.QueryContext(ctx, `
		SELECT succ_project_id, succ_task_id, last_synced_slot
		FROM phg_cross_dependencies
		WHERE tenant_id = ? AND pred_target_type = ? AND pred_target_id = ?`,
		tenantID, predTargetType, predTargetID); err == nil {
		for rows.Next() {
			var a affectedSucc
			if rows.Scan(&a.succProjectID, &a.succTaskID, &a.lastSyncedSlot) == nil {
				affected = append(affected, a)
			}
		}
		_ = rows.Close()
	}
	_, _ = s.db.ExecContext(ctx, `
		DELETE FROM phg_cross_dependencies
		WHERE tenant_id = ? AND pred_target_type = ? AND pred_target_id = ?`,
		tenantID, predTargetType, predTargetID)
	for _, a := range affected {
		if a.lastSyncedSlot >= 0 {
			s.releaseDownstreamConstraintIfAutoPinned(ctx, tenantID, a.succProjectID, a.succTaskID, a.lastSyncedSlot, actorID)
		}
	}
}

func (s *Service) handleTaskScheduleEvent(ctx context.Context, ev events.Event) {
	wsID := s.resolveEventWorkspaceID(ctx, ev)
	if wsID == "" || ev.ProjectID == "" {
		return
	}
	// Collect primary task + any tasks shifted by CPM cascade.
	seen := make(map[string]struct{})
	var taskIDs []string
	addID := func(tid string) {
		if tid == "" {
			return
		}
		if _, ok := seen[tid]; ok {
			return
		}
		seen[tid] = struct{}{}
		taskIDs = append(taskIDs, tid)
	}

	// A system reschedule issued by alignSingleCrossDep carries on that alignment chain's hop count.
	hop := s.takeAlignHop(ev)
	tp, hasTP := decodeTaskPayload(ev.Payload)
	if ev.TargetID != "" {
		// On task.updated / task.moved / task.status_changed, check if schedule changed or force-check when TargetID has cross-deps.
		if ev.Type == events.TaskRescheduled ||
			ev.Changes == nil ||
			hasScheduleChange(ev.Changes) {
			addID(ev.TargetID)
		}
	}
	if hasTP {
		for _, sh := range tp.ScheduleShifts {
			addID(sh.TaskID)
		}
		// If this task is bound to a milestone whose predicted_slot may have shifted, align milestone cross-deps too.
		if tp.MilestoneID != "" {
			s.alignCrossDepsForPredecessor(ctx, ev.TenantID, wsID, ev.ProjectID, PredTargetMilestone, tp.MilestoneID, ev.ActorID, hop)
		}
	}
	for _, tid := range taskIDs {
		s.alignCrossDepsForPredecessor(ctx, ev.TenantID, wsID, ev.ProjectID, PredTargetTask, tid, ev.ActorID, hop)
	}
}

func (s *Service) handleDependencyCascadeEvent(ctx context.Context, ev events.Event) {
	wsID := s.resolveEventWorkspaceID(ctx, ev)
	if wsID == "" || ev.ProjectID == "" {
		return
	}
	dp, ok := decodeDependencyPayload(ev.Payload)
	if !ok {
		return
	}
	for _, sh := range dp.ScheduleShifts {
		s.alignCrossDepsForPredecessor(ctx, ev.TenantID, wsID, ev.ProjectID, PredTargetTask, sh.TaskID, ev.ActorID, 0)
	}
}

func (s *Service) handleMilestoneScheduleEvent(ctx context.Context, ev events.Event) {
	wsID := s.resolveEventWorkspaceID(ctx, ev)
	if wsID == "" || ev.ProjectID == "" || ev.TargetID == "" {
		return
	}
	s.alignCrossDepsForPredecessor(ctx, ev.TenantID, wsID, ev.ProjectID, PredTargetMilestone, ev.TargetID, ev.ActorID, 0)
}

func (s *Service) resolveEventWorkspaceID(ctx context.Context, ev events.Event) string {
	if ev.WorkspaceID != "" {
		return ev.WorkspaceID
	}
	if ev.ProjectID == "" {
		return ""
	}
	var wsID string
	_ = s.db.QueryRowContext(ctx, `SELECT workspace_id FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		ev.TenantID, ev.ProjectID).Scan(&wsID)
	return wsID
}

// maxCrossDepAlignHops bounds how many successive cross-project reschedules one change may trigger. Cycles are
// rejected when dependencies are created, but a cycle that slipped through (e.g. two concurrent edits, or a
// task -> milestone binding) would otherwise push the same tasks later forever.
const maxCrossDepAlignHops = 32

func alignHopKey(tenantID, taskID string) string { return tenantID + "\x00" + taskID }

// takeAlignHop returns the hop count recorded for the system reschedule that produced ev (0 for any other
// change) and forgets it. Events of one subscriber are handled in order, so the entry is consumed by the
// task.rescheduled event of the very reschedule that recorded it.
func (s *Service) takeAlignHop(ev events.Event) int {
	if ev.PrincipalType != reqctx.PrincipalSystem || ev.TargetID == "" {
		return 0
	}
	key := alignHopKey(ev.TenantID, ev.TargetID)
	s.alignMu.Lock()
	defer s.alignMu.Unlock()
	hop := s.alignHops[key]
	delete(s.alignHops, key)
	return hop
}

func (s *Service) setAlignHop(tenantID, taskID string, hop int) {
	s.alignMu.Lock()
	defer s.alignMu.Unlock()
	if hop <= 0 {
		delete(s.alignHops, alignHopKey(tenantID, taskID))
		return
	}
	s.alignHops[alignHopKey(tenantID, taskID)] = hop
}

type crossDepRow struct {
	id             string
	predProjectID  string
	succProjectID  string
	succTaskID     string
	depType        string
	lagHalfDays    int
	lastSyncedSlot int
}

// alignCrossDepsForPredecessor checks all downstream cross-project dependencies of (predType, predID)
// and updates each successor task's constraint_start_slot through project.Service.RescheduleTask.
// hop is the number of cross-project reschedules that led to this call (0 for a direct change).
func (s *Service) alignCrossDepsForPredecessor(ctx context.Context, tenantID, workspaceID, predProjectID, predType, predID, actorID string, hop int) {
	if s.prjSvc == nil {
		return
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, succ_project_id, succ_task_id, dep_type, lag_half_days, last_synced_slot
		FROM phg_cross_dependencies
		WHERE tenant_id = ? AND pred_project_id = ? AND pred_target_type = ? AND pred_target_id = ?`,
		tenantID, predProjectID, predType, predID)
	if err != nil {
		return
	}
	var deps []crossDepRow
	for rows.Next() {
		d := crossDepRow{predProjectID: predProjectID}
		if rows.Scan(&d.id, &d.succProjectID, &d.succTaskID, &d.depType, &d.lagHalfDays, &d.lastSyncedSlot) == nil {
			deps = append(deps, d)
		}
	}
	_ = rows.Close()
	if len(deps) == 0 {
		return
	}

	// Read predecessor's current committed title and slots.
	var predTitle string
	var predStartSlot, predEndSlot int
	if predType == PredTargetMilestone {
		var targetSlot, predSlot int
		if err := s.db.QueryRowContext(ctx, `
			SELECT name, target_slot, predicted_slot
			FROM phg_milestones
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			tenantID, predProjectID, predID).Scan(&predTitle, &targetSlot, &predSlot); err != nil {
			return
		}
		predStartSlot = targetSlot
		predEndSlot = predSlot
		if predEndSlot <= 0 {
			predEndSlot = targetSlot
		}
	} else {
		var status string
		if err := s.db.QueryRowContext(ctx, `
			SELECT title, status, start_slot, end_slot
			FROM phg_tasks
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			tenantID, predProjectID, predID).Scan(&predTitle, &status, &predStartSlot, &predEndSlot); err != nil {
			return
		}
		if status == project.StatusCancelled {
			return
		}
	}

	for _, dep := range deps {
		s.alignSingleCrossDep(ctx, tenantID, workspaceID, dep, predTitle, predStartSlot, predEndSlot, actorID, hop)
	}
}

func (s *Service) alignSingleCrossDep(
	ctx context.Context,
	tenantID, workspaceID string,
	dep crossDepRow,
	predTitle string,
	predStartSlot, predEndSlot int,
	actorID string,
	hop int,
) {
	// Load successor project & task metadata.
	var succCalID, succPrjStatus string
	if err := s.db.QueryRowContext(ctx, `
		SELECT calendar_id, status FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		tenantID, dep.succProjectID).Scan(&succCalID, &succPrjStatus); err != nil {
		return
	}
	if succPrjStatus == project.ProjectArchived || succPrjStatus == project.ProjectCompleted {
		return
	}

	var succIsSummary int
	var succStatus string
	var succConstraint, succStartBefore, succEndBefore int
	var succAssignee sql.NullString
	if err := s.db.QueryRowContext(ctx, `
		SELECT is_summary, status, constraint_start_slot, start_slot, end_slot, assignee_id
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, dep.succProjectID, dep.succTaskID).Scan(
		&succIsSummary, &succStatus, &succConstraint, &succStartBefore, &succEndBefore, &succAssignee,
	); err != nil {
		return
	}
	if succIsSummary == 1 || succStatus == project.StatusDone || succStatus == project.StatusCancelled {
		return
	}

	baseSlot := predEndSlot
	if dep.depType == CrossDepSS {
		baseSlot = predStartSlot
	}
	cal := s.loadCompiledCalendar(ctx, tenantID, succCalID)
	var reqSlot int
	var cErr error
	if dep.lagHalfDays != 0 {
		reqSlot, cErr = cal.AddWorkingHalfDays(baseSlot, dep.lagHalfDays)
	} else {
		reqSlot, cErr = cal.NextWorkingSlot(baseSlot)
	}
	if cErr != nil {
		return
	}

	// Guard against redundant reschedules and event re-entry loops.
	if dep.lastSyncedSlot == reqSlot && succConstraint >= reqSlot {
		return
	}

	// Only push forward if requiredSlot exceeds current start/constraint, OR pull back if we previously set
	// this exact constraint (succConstraint == dep.lastSyncedSlot) and the predecessor moved earlier.
	shouldReschedule := reqSlot > succStartBefore || reqSlot > succConstraint
	if !shouldReschedule && dep.lastSyncedSlot >= 0 && succConstraint == dep.lastSyncedSlot && reqSlot != dep.lastSyncedSlot {
		shouldReschedule = true
	}

	now := s.nowMs()
	if !shouldReschedule {
		_, _ = s.db.ExecContext(ctx, `
			UPDATE phg_cross_dependencies SET last_synced_slot = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ?`,
			reqSlot, now, tenantID, dep.id)
		return
	}
	if hop >= maxCrossDepAlignHops {
		log.Printf("portfolio: cross-dependency %s not aligned: chain exceeded %d hops (likely a dependency cycle)", dep.id, maxCrossDepAlignHops)
		return
	}

	// Take max across all external predecessors targeting this same succTaskID so pulling back one
	// link never violates another external predecessor!
	effectiveReq := s.maxRequiredSlotForSuccessor(ctx, tenantID, dep.succProjectID, dep.succTaskID, dep.id, reqSlot, cal)

	sysActor := actorID
	if sysActor == "" {
		sysActor = "system"
	}
	sysRC := reqctx.RequestContext{
		TenantID:      tenantID,
		ActorID:       sysActor,
		PrincipalType: reqctx.PrincipalSystem,
	}

	// Recorded before the reschedule: its event may be handled concurrently when this runs on a request goroutine.
	s.setAlignHop(tenantID, dep.succTaskID, hop+1)
	mut, err := s.prjSvc.RescheduleTask(ctx, sysRC, project.RescheduleTaskCmd{
		ProjectID:           dep.succProjectID,
		TaskID:              dep.succTaskID,
		ConstraintStartSlot: effectiveReq,
	})
	if err != nil {
		s.setAlignHop(tenantID, dep.succTaskID, 0)
		return
	}

	_, _ = s.db.ExecContext(ctx, `
		UPDATE phg_cross_dependencies SET last_synced_slot = ?, updated_at_ms = ?
		WHERE tenant_id = ? AND id = ?`,
		reqSlot, now, tenantID, dep.id)

	if s.collab != nil && mut != nil {
		s.collab.BroadcastExternalMutation(tenantID, dep.succProjectID, "crossdep.align", mut.NewRev)
	}

	// Determine actual post-CPM start slot to compute exact shiftHalfDays.
	newStartSlot := effectiveReq
	if mut != nil {
		for _, ct := range mut.ChangedTasks {
			if ct.ID == dep.succTaskID {
				newStartSlot = ct.StartSlot
				break
			}
		}
	}
	shiftHalfDays := cal.SignedWorkingSlotsBetween(succStartBefore, newStartSlot)
	if shiftHalfDays > 0 && s.events != nil {
		assigneeID := ""
		if succAssignee.Valid {
			assigneeID = succAssignee.String
		}
		s.events.Publish(ctx, events.Event{
			Type:          events.CrossDepDelayed,
			TenantID:      tenantID,
			WorkspaceID:   workspaceID,
			ProjectID:     dep.succProjectID,
			ActorID:       sysActor,
			PrincipalType: reqctx.PrincipalSystem,
			TargetType:    events.TargetCrossDependency,
			TargetID:      dep.id,
			Payload: events.CrossDepDelayedPayload{
				SuccessorProjectID:   dep.succProjectID,
				SuccessorTaskID:      dep.succTaskID,
				PredecessorProjectID: dep.predProjectID,
				PredecessorTitle:     predTitle,
				ShiftHalfDays:        shiftHalfDays,
				SuccessorAssigneeID:  assigneeID,
			},
			AtMs: now,
		})
	}
}

func (s *Service) maxRequiredSlotForSuccessor(ctx context.Context, tenantID, succPrjID, succTaskID, currentDepID string, currentReq int, cal interface {
	AddWorkingHalfDays(slot, delta int) (int, error)
	NextWorkingSlot(slot int) (int, error)
}) int {
	maxReq := currentReq
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, pred_project_id, pred_target_type, pred_target_id, dep_type, lag_half_days
		FROM phg_cross_dependencies
		WHERE tenant_id = ? AND succ_project_id = ? AND succ_task_id = ? AND id <> ?`,
		tenantID, succPrjID, succTaskID, currentDepID)
	if err != nil {
		return maxReq
	}
	type siblingDep struct {
		oid, pPrj, pType, pID, dType string
		lag                          int
	}
	var siblings []siblingDep
	for rows.Next() {
		var sb siblingDep
		if rows.Scan(&sb.oid, &sb.pPrj, &sb.pType, &sb.pID, &sb.dType, &sb.lag) == nil {
			siblings = append(siblings, sb)
		}
	}
	_ = rows.Close()

	for _, sb := range siblings {
		var baseSlot int
		if sb.pType == PredTargetMilestone {
			var tSlot, pSlot int
			if s.db.QueryRowContext(ctx, `SELECT target_slot, predicted_slot FROM phg_milestones WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				tenantID, sb.pPrj, sb.pID).Scan(&tSlot, &pSlot) != nil {
				continue
			}
			baseSlot = pSlot
			if baseSlot <= 0 {
				baseSlot = tSlot
			}
		} else {
			var sSlot, eSlot int
			if s.db.QueryRowContext(ctx, `SELECT start_slot, end_slot FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				tenantID, sb.pPrj, sb.pID).Scan(&sSlot, &eSlot) != nil {
				continue
			}
			baseSlot = eSlot
			if sb.dType == CrossDepSS {
				baseSlot = sSlot
			}
		}
		var r int
		var err error
		if sb.lag != 0 {
			r, err = cal.AddWorkingHalfDays(baseSlot, sb.lag)
		} else {
			r, err = cal.NextWorkingSlot(baseSlot)
		}
		if err == nil && r > maxReq {
			maxReq = r
		}
	}
	return maxReq
}

func hasScheduleChange(changes map[string]events.Change) bool {
	for _, k := range []string{
		events.TaskFieldStartSlot,
		events.TaskFieldEndSlot,
		events.TaskFieldDurationHalfDays,
		events.TaskFieldConstraintStartSlot,
		events.TaskFieldStatus,
	} {
		if _, ok := changes[k]; ok {
			return true
		}
	}
	return false
}

func decodeTaskPayload(raw any) (events.TaskPayload, bool) {
	switch v := raw.(type) {
	case events.TaskPayload:
		return v, true
	case *events.TaskPayload:
		if v != nil {
			return *v, true
		}
	default:
		b, err := json.Marshal(raw)
		if err == nil {
			var out events.TaskPayload
			if json.Unmarshal(b, &out) == nil && out.TaskID != "" {
				return out, true
			}
		}
	}
	return events.TaskPayload{}, false
}

func decodeDependencyPayload(raw any) (events.DependencyPayload, bool) {
	switch v := raw.(type) {
	case events.DependencyPayload:
		return v, true
	case *events.DependencyPayload:
		if v != nil {
			return *v, true
		}
	default:
		b, err := json.Marshal(raw)
		if err == nil {
			var out events.DependencyPayload
			if json.Unmarshal(b, &out) == nil {
				return out, true
			}
		}
	}
	return events.DependencyPayload{}, false
}
