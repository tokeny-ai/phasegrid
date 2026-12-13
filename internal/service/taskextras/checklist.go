package taskextras

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

func computeChecklistStats(items []ChecklistItem) (total, done, pct int) {
	total = len(items)
	if total == 0 {
		return 0, 0, 0
	}
	for _, it := range items {
		if it.Done {
			done++
		}
	}
	// Exact integer half-up rounding to avoid floating-point edge drift (e.g. 1/3 -> 33, 2/3 -> 67).
	pct = (done*200 + total) / (2 * total)
	return total, done, pct
}

func (s *Service) loadChecklistItems(ctx context.Context, tenantID, projectID, taskID string) ([]ChecklistItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, task_id, title, done, assignee_id, due_slot, position, created_at_ms, updated_at_ms
		FROM phg_task_checklist_items
		WHERE tenant_id = ? AND project_id = ? AND task_id = ?
		ORDER BY position ASC, created_at_ms ASC`,
		tenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]ChecklistItem, 0)
	for rows.Next() {
		var it ChecklistItem
		var doneInt int
		var assignee sql.NullString
		var due sql.NullInt64
		if err := rows.Scan(
			&it.ID, &it.ProjectID, &it.TaskID, &it.Title, &doneInt,
			&assignee, &due, &it.Position, &it.CreatedAtMs, &it.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		it.Done = doneInt == 1
		if assignee.Valid && strings.TrimSpace(assignee.String) != "" {
			v := assignee.String
			it.AssigneeID = &v
		}
		if due.Valid {
			v := int(due.Int64)
			it.DueSlot = &v
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (s *Service) loadDriveProgress(ctx context.Context, tenantID, projectID, taskID string) (bool, error) {
	var flag int
	err := s.db.QueryRowContext(ctx, `
		SELECT drive_progress
		FROM phg_task_checklist_settings
		WHERE tenant_id = ? AND project_id = ? AND task_id = ?`,
		tenantID, projectID, taskID).Scan(&flag)
	if errors.Is(err, db.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return flag == 1, nil
}

func (s *Service) upsertDriveProgressInTx(ctx context.Context, tx db.Tx, tenantID, projectID, taskID string, drive bool, now int64) error {
	flag := 0
	if drive {
		flag = 1
	}
	var exists int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM phg_task_checklist_settings
		WHERE tenant_id = ? AND project_id = ? AND task_id = ?`,
		tenantID, projectID, taskID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		_, err := tx.ExecContext(ctx, `
			UPDATE phg_task_checklist_settings
			SET drive_progress = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND task_id = ?`,
			flag, now, tenantID, projectID, taskID)
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO phg_task_checklist_settings (task_id, tenant_id, project_id, drive_progress, updated_at_ms)
		VALUES (?, ?, ?, ?, ?)`,
		taskID, tenantID, projectID, flag, now)
	return err
}

func (s *Service) syncTaskProgressFromChecklistInTx(
	txCtx context.Context,
	rc reqctx.RequestContext,
	pm projectMeta,
	tm taskMeta,
	drive bool,
	total, pct int,
) (int64, string, int, error) {
	if !drive || total == 0 || tm.IsSummary == 1 || tm.Status == project.StatusCancelled || s.prjSvc == nil {
		return 0, tm.Status, tm.ProgressPct, nil
	}
	// If task is already done and checklist completion drops below 100%, explicitly transition done -> in_progress
	// so checklist drive_progress stays strictly consistent regardless of UpdateTask status rules.
	if tm.Status == project.StatusDone && pct < 100 {
		delta, err := s.prjSvc.TransitionTaskStatus(txCtx, rc, project.TransitionTaskCmd{
			ProjectID:    pm.ID,
			TaskID:       tm.ID,
			TargetStatus: project.StatusInProgress,
			ProgressPct:  &pct,
		})
		if err != nil {
			return 0, tm.Status, tm.ProgressPct, err
		}
		refreshed, rErr := s.loadTaskMeta(txCtx, rc.TenantID, pm.ID, tm.ID)
		if rErr != nil {
			return delta.NewRev, project.StatusInProgress, pct, nil
		}
		return delta.NewRev, refreshed.Status, refreshed.ProgressPct, nil
	}
	if tm.ProgressPct == pct {
		return 0, tm.Status, tm.ProgressPct, nil
	}
	delta, err := s.prjSvc.UpdateTask(txCtx, rc, project.UpdateTaskCmd{
		ProjectID:   pm.ID,
		TaskID:      tm.ID,
		ProgressPct: &pct,
	})
	if err != nil {
		return 0, tm.Status, tm.ProgressPct, err
	}
	refreshed, rErr := s.loadTaskMeta(txCtx, rc.TenantID, pm.ID, tm.ID)
	if rErr != nil {
		return delta.NewRev, tm.Status, pct, nil
	}
	return delta.NewRev, refreshed.Status, refreshed.ProgressPct, nil
}

// ListChecklist returns all checklist items and task-level progress sync metadata for a task.
func (s *Service) ListChecklist(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) (*ChecklistView, error) {
	if _, _, err := s.requireProjectAccess(ctx, rc, projectID, "task:read"); err != nil {
		return nil, err
	}
	tm, err := s.loadTaskMeta(ctx, rc.TenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	items, err := s.loadChecklistItems(ctx, rc.TenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	drive, err := s.loadDriveProgress(ctx, rc.TenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	total, done, pct := computeChecklistStats(items)
	taskPct := tm.ProgressPct
	return &ChecklistView{
		TaskID:          taskID,
		DriveProgress:   drive,
		TotalCount:      total,
		DoneCount:       done,
		ProgressPct:     pct,
		TaskStatus:      tm.Status,
		TaskProgressPct: &taskPct,
		Items:           items,
	}, nil
}

// CreateChecklistItem appends a checklist item, emits checklist.item_assigned when assigned,
// and synchronizes task progressPct when driveProgress is enabled.
func (s *Service) CreateChecklistItem(ctx context.Context, rc reqctx.RequestContext, cmd CreateChecklistItemCmd) (*ChecklistMutationResult, error) {
	pm, _, err := s.requireProjectAccess(ctx, rc, cmd.ProjectID, "task:write")
	if err != nil {
		return nil, err
	}
	if err := requireProjectWritable(pm, "添加检查清单项"); err != nil {
		return nil, err
	}
	title, err := validateShortTitle(cmd.Title, 200, "清单项内容")
	if err != nil {
		return nil, err
	}
	if cmd.DueSlot != nil && (*cmd.DueSlot < 0 || *cmd.DueSlot > cpm.MaxSlots) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DUE_SLOT", "到期槽位超出有效范围")
	}

	var assigneePtr *string
	if cmd.AssigneeID != nil && strings.TrimSpace(*cmd.AssigneeID) != "" {
		uid := strings.TrimSpace(*cmd.AssigneeID)
		ok, mErr := s.isActiveWorkspaceMember(ctx, rc.TenantID, pm.WorkspaceID, uid)
		if mErr != nil || !ok {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ASSIGNEE", "指定的清单负责人不是当前工作空间活跃成员")
		}
		assigneePtr = &uid
	}

	var result ChecklistMutationResult
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		tm, err := s.loadTaskMeta(txCtx, rc.TenantID, cmd.ProjectID, cmd.TaskID)
		if err != nil {
			return err
		}
		existing, err := s.loadChecklistItems(txCtx, rc.TenantID, cmd.ProjectID, cmd.TaskID)
		if err != nil {
			return err
		}
		if len(existing) >= MaxChecklistItemsPerTask {
			return errs.New(CodeConflict, http.StatusConflict, "CHECKLIST_LIMIT_EXCEEDED", "单个任务最多允许添加 100 条检查清单项")
		}
		nextPos := 0
		for _, it := range existing {
			if it.Position >= nextPos {
				nextPos = it.Position + 1
			}
		}

		now := s.nowMs()
		item := ChecklistItem{
			ID:          newPrefixedID("chk"),
			ProjectID:   pm.ID,
			TaskID:      tm.ID,
			Title:       title,
			Done:        false,
			AssigneeID:  assigneePtr,
			DueSlot:     cmd.DueSlot,
			Position:    nextPos,
			CreatedAtMs: now,
			UpdatedAtMs: now,
		}

		var assigneeArg any
		if item.AssigneeID != nil {
			assigneeArg = *item.AssigneeID
		}
		var dueArg any
		if item.DueSlot != nil {
			dueArg = *item.DueSlot
		}
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_task_checklist_items (
				id, tenant_id, project_id, task_id, title, done, assignee_id, due_slot, position, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
			item.ID, rc.TenantID, pm.ID, tm.ID, item.Title, assigneeArg, dueArg, item.Position, now, now,
		); err != nil {
			return err
		}

		if item.AssigneeID != nil {
			s.publishEvent(txCtx, rc, pm.WorkspaceID, pm.ID, events.Event{
				Type:       events.ChecklistItemAssigned,
				TargetType: events.TargetChecklistItem,
				TargetID:   item.ID,
				Payload: events.ChecklistItemAssignedPayload{
					ItemID:     item.ID,
					TaskID:     tm.ID,
					TaskTitle:  tm.Title,
					Title:      item.Title,
					AssigneeID: *item.AssigneeID,
					DueSlot:    item.DueSlot,
				},
			})
		}

		items := append(existing, item)
		drive, err := s.loadDriveProgress(txCtx, rc.TenantID, pm.ID, tm.ID)
		if err != nil {
			return err
		}
		total, done, pct := computeChecklistStats(items)
		newRev, taskStatus, taskPct, err := s.syncTaskProgressFromChecklistInTx(txCtx, rc, pm, tm, drive, total, pct)
		if err != nil {
			return err
		}
		result = ChecklistMutationResult{
			Item:            &item,
			DriveProgress:   drive,
			TotalCount:      total,
			DoneCount:       done,
			ProgressPct:     pct,
			TaskStatus:      taskStatus,
			TaskProgressPct: &taskPct,
			NewRev:          newRev,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.broadcastRev(rc.TenantID, pm.ID, "task.checklist_progress", result.NewRev)
	return &result, nil
}

// UpdateChecklistItem patches title/done/assignee/dueSlot/position, publishes checklist.item_assigned
// on assignee change, and synchronizes task progressPct when driveProgress is enabled.
func (s *Service) UpdateChecklistItem(ctx context.Context, rc reqctx.RequestContext, cmd UpdateChecklistItemCmd) (*ChecklistMutationResult, error) {
	pm, _, err := s.requireProjectAccess(ctx, rc, cmd.ProjectID, "task:write")
	if err != nil {
		return nil, err
	}
	if err := requireProjectWritable(pm, "编辑检查清单项"); err != nil {
		return nil, err
	}
	if cmd.Title != nil {
		clean, vErr := validateShortTitle(*cmd.Title, 200, "清单项内容")
		if vErr != nil {
			return nil, vErr
		}
		cmd.Title = &clean
	}
	if cmd.DueSlot != nil && *cmd.DueSlot != nil && (**cmd.DueSlot < 0 || **cmd.DueSlot > cpm.MaxSlots) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_DUE_SLOT", "到期槽位超出有效范围")
	}
	if cmd.Position != nil && *cmd.Position < 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_POSITION", "排序位置不能为负数")
	}

	var nextAssigneeResolved *string
	assigneePatched := cmd.AssigneeID != nil
	if assigneePatched && *cmd.AssigneeID != nil && strings.TrimSpace(**cmd.AssigneeID) != "" {
		uid := strings.TrimSpace(**cmd.AssigneeID)
		ok, mErr := s.isActiveWorkspaceMember(ctx, rc.TenantID, pm.WorkspaceID, uid)
		if mErr != nil || !ok {
			return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ASSIGNEE", "指定的清单负责人不是当前工作空间活跃成员")
		}
		nextAssigneeResolved = &uid
	}

	var result ChecklistMutationResult
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		tm, err := s.loadTaskMeta(txCtx, rc.TenantID, pm.ID, cmd.TaskID)
		if err != nil {
			return err
		}
		items, err := s.loadChecklistItems(txCtx, rc.TenantID, pm.ID, tm.ID)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(items, func(it ChecklistItem) bool { return it.ID == cmd.ItemID })
		if idx < 0 {
			return errs.New(CodeNotFound, http.StatusNotFound, "CHECKLIST_ITEM_NOT_FOUND", "检查清单项不存在")
		}

		cur := items[idx]
		oldAssignee := ""
		if cur.AssigneeID != nil {
			oldAssignee = *cur.AssigneeID
		}
		doneChanged := false
		if cmd.Title != nil {
			cur.Title = *cmd.Title
		}
		if cmd.Done != nil && cur.Done != *cmd.Done {
			cur.Done = *cmd.Done
			doneChanged = true
		}
		if assigneePatched {
			cur.AssigneeID = nextAssigneeResolved
		}
		if cmd.DueSlot != nil {
			cur.DueSlot = *cmd.DueSlot
		}
		if cmd.Position != nil {
			cur.Position = *cmd.Position
		}
		now := s.nowMs()
		cur.UpdatedAtMs = now

		doneInt := 0
		if cur.Done {
			doneInt = 1
		}
		var assigneeArg any
		if cur.AssigneeID != nil {
			assigneeArg = *cur.AssigneeID
		}
		var dueArg any
		if cur.DueSlot != nil {
			dueArg = *cur.DueSlot
		}

		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_task_checklist_items
			SET title = ?, done = ?, assignee_id = ?, due_slot = ?, position = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND task_id = ? AND id = ?`,
			cur.Title, doneInt, assigneeArg, dueArg, cur.Position, now,
			rc.TenantID, pm.ID, tm.ID, cur.ID,
		); err != nil {
			return err
		}

		newAssignee := ""
		if cur.AssigneeID != nil {
			newAssignee = *cur.AssigneeID
		}
		if assigneePatched && newAssignee != "" && newAssignee != oldAssignee {
			s.publishEvent(txCtx, rc, pm.WorkspaceID, pm.ID, events.Event{
				Type:       events.ChecklistItemAssigned,
				TargetType: events.TargetChecklistItem,
				TargetID:   cur.ID,
				Payload: events.ChecklistItemAssignedPayload{
					ItemID:     cur.ID,
					TaskID:     tm.ID,
					TaskTitle:  tm.Title,
					Title:      cur.Title,
					AssigneeID: newAssignee,
					DueSlot:    cur.DueSlot,
				},
			})
		}

		items[idx] = cur
		drive, err := s.loadDriveProgress(txCtx, rc.TenantID, pm.ID, tm.ID)
		if err != nil {
			return err
		}
		total, done, pct := computeChecklistStats(items)
		var newRev int64
		taskStatus, taskPct := tm.Status, tm.ProgressPct
		if doneChanged {
			newRev, taskStatus, taskPct, err = s.syncTaskProgressFromChecklistInTx(txCtx, rc, pm, tm, drive, total, pct)
			if err != nil {
				return err
			}
		}
		result = ChecklistMutationResult{
			Item:            &cur,
			DriveProgress:   drive,
			TotalCount:      total,
			DoneCount:       done,
			ProgressPct:     pct,
			TaskStatus:      taskStatus,
			TaskProgressPct: &taskPct,
			NewRev:          newRev,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.broadcastRev(rc.TenantID, pm.ID, "task.checklist_progress", result.NewRev)
	return &result, nil
}

// DeleteChecklistItem removes a checklist item and re-syncs task progress when driveProgress is active.
func (s *Service) DeleteChecklistItem(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, itemID string) (*ChecklistMutationResult, error) {
	pm, _, err := s.requireProjectAccess(ctx, rc, projectID, "task:write")
	if err != nil {
		return nil, err
	}
	if err := requireProjectWritable(pm, "删除检查清单项"); err != nil {
		return nil, err
	}

	var result ChecklistMutationResult
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		tm, err := s.loadTaskMeta(txCtx, rc.TenantID, pm.ID, taskID)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(txCtx, `
			DELETE FROM phg_task_checklist_items
			WHERE tenant_id = ? AND project_id = ? AND task_id = ? AND id = ?`,
			rc.TenantID, pm.ID, tm.ID, itemID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errs.New(CodeNotFound, http.StatusNotFound, "CHECKLIST_ITEM_NOT_FOUND", "检查清单项不存在")
		}
		items, err := s.loadChecklistItems(txCtx, rc.TenantID, pm.ID, tm.ID)
		if err != nil {
			return err
		}
		drive, err := s.loadDriveProgress(txCtx, rc.TenantID, pm.ID, tm.ID)
		if err != nil {
			return err
		}
		total, done, pct := computeChecklistStats(items)
		newRev, taskStatus, taskPct, err := s.syncTaskProgressFromChecklistInTx(txCtx, rc, pm, tm, drive, total, pct)
		if err != nil {
			return err
		}
		result = ChecklistMutationResult{
			DriveProgress:   drive,
			TotalCount:      total,
			DoneCount:       done,
			ProgressPct:     pct,
			TaskStatus:      taskStatus,
			TaskProgressPct: &taskPct,
			NewRev:          newRev,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.broadcastRev(rc.TenantID, pm.ID, "task.checklist_progress", result.NewRev)
	return &result, nil
}

// ReorderChecklist updates the position of checklist items on a task in a single atomic transaction.
func (s *Service) ReorderChecklist(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string, itemIDs []string) (*ChecklistView, error) {
	pm, _, err := s.requireProjectAccess(ctx, rc, projectID, "task:write")
	if err != nil {
		return nil, err
	}
	if err := requireProjectWritable(pm, "排序检查清单"); err != nil {
		return nil, err
	}
	if len(itemIDs) == 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "EMPTY_ITEM_IDS", "排序清单 ID 列表不能为空")
	}

	var view ChecklistView
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		tm, err := s.loadTaskMeta(txCtx, rc.TenantID, pm.ID, taskID)
		if err != nil {
			return err
		}
		items, err := s.loadChecklistItems(txCtx, rc.TenantID, pm.ID, taskID)
		if err != nil {
			return err
		}
		byID := make(map[string]ChecklistItem, len(items))
		for _, it := range items {
			byID[it.ID] = it
		}
		seen := make(map[string]bool, len(itemIDs))
		ordered := make([]string, 0, len(items))
		for _, rawID := range itemIDs {
			cid := strings.TrimSpace(rawID)
			if seen[cid] {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "DUPLICATE_ITEM_ID", "排序列表包含重复的清单项 ID")
			}
			if _, ok := byID[cid]; !ok {
				return errs.New(CodeNotFound, http.StatusNotFound, "CHECKLIST_ITEM_NOT_FOUND", "排序列表包含不属于该任务的清单项")
			}
			seen[cid] = true
			ordered = append(ordered, cid)
		}
		// Keep any omitted existing items cleanly ordered at the tail.
		for _, it := range items {
			if !seen[it.ID] {
				ordered = append(ordered, it.ID)
			}
		}

		now := s.nowMs()
		for pos, cid := range ordered {
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_task_checklist_items
				SET position = ?, updated_at_ms = ?
				WHERE tenant_id = ? AND project_id = ? AND task_id = ? AND id = ?`,
				pos, now, rc.TenantID, pm.ID, taskID, cid); err != nil {
				return err
			}
		}

		refreshed, err := s.loadChecklistItems(txCtx, rc.TenantID, pm.ID, taskID)
		if err != nil {
			return err
		}
		drive, err := s.loadDriveProgress(txCtx, rc.TenantID, pm.ID, taskID)
		if err != nil {
			return err
		}
		total, done, pct := computeChecklistStats(refreshed)
		taskPct := tm.ProgressPct
		view = ChecklistView{
			TaskID:          taskID,
			DriveProgress:   drive,
			TotalCount:      total,
			DoneCount:       done,
			ProgressPct:     pct,
			TaskStatus:      tm.Status,
			TaskProgressPct: &taskPct,
			Items:           refreshed,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &view, nil
}

// SetChecklistDriveProgress enables or disables automatic synchronization of task progressPct
// from checklist completion ratio. Enabling immediately syncs progress when items exist.
func (s *Service) SetChecklistDriveProgress(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string, drive bool) (*ChecklistView, error) {
	pm, _, err := s.requireProjectAccess(ctx, rc, projectID, "task:write")
	if err != nil {
		return nil, err
	}
	if err := requireProjectWritable(pm, "修改清单进度联动设置"); err != nil {
		return nil, err
	}

	var view ChecklistView
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		tm, err := s.loadTaskMeta(txCtx, rc.TenantID, pm.ID, taskID)
		if err != nil {
			return err
		}
		if drive && tm.IsSummary == 1 {
			return errs.New(project.CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_PROGRESS_READONLY", "汇总父任务的进度由子任务自动聚合，不支持由检查清单驱动")
		}
		now := s.nowMs()
		if err := s.upsertDriveProgressInTx(txCtx, tx, rc.TenantID, pm.ID, tm.ID, drive, now); err != nil {
			return err
		}
		items, err := s.loadChecklistItems(txCtx, rc.TenantID, pm.ID, tm.ID)
		if err != nil {
			return err
		}
		total, done, pct := computeChecklistStats(items)
		var newRev int64
		taskStatus, taskPct := tm.Status, tm.ProgressPct
		if drive {
			newRev, taskStatus, taskPct, err = s.syncTaskProgressFromChecklistInTx(txCtx, rc, pm, tm, true, total, pct)
			if err != nil {
				return err
			}
		}
		view = ChecklistView{
			TaskID:          tm.ID,
			DriveProgress:   drive,
			TotalCount:      total,
			DoneCount:       done,
			ProgressPct:     pct,
			TaskStatus:      taskStatus,
			TaskProgressPct: &taskPct,
			Items:           items,
			NewRev:          newRev,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.broadcastRev(rc.TenantID, pm.ID, "task.checklist_progress", view.NewRev)
	return &view, nil
}
