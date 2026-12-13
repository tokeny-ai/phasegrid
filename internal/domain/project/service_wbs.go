package project

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

// ============================================================================
// Milestones CRUD
// ============================================================================

func (s *DomainService) refreshProjectHealthAndBumpRevInTx(ctx context.Context, tx db.Tx, tenantID string, prj ProjectDTO, now int64) error {
	cal, _, err := s.loadCompiledCalendarInTx(ctx, tx, tenantID, prj.CalendarID)
	if err != nil {
		return err
	}
	tasks, err := s.loadTasksInTx(ctx, tx, tenantID, prj.ID)
	if err != nil {
		return err
	}
	deps, err := s.loadDepsInTx(ctx, tx, tenantID, prj.ID)
	if err != nil {
		return err
	}
	milestones, err := s.loadMilestonesInTx(ctx, tx, tenantID, prj.ID)
	if err != nil {
		return err
	}
	riskRep := s.runRiskAuditInternal(prj.ID, prj.Rev+1, s.currentEvalSlot(), prj.SettingsJSON, cal, tasks, deps, milestones)
	res, err := tx.ExecContext(ctx, `
		UPDATE phg_projects
		SET health_status = ?, health_score = ?, rev = rev + 1, updated_at_ms = ?
		WHERE tenant_id = ? AND id = ? AND rev = ?`,
		riskRep.HealthStatus, riskRep.HealthScore, now, tenantID, prj.ID, prj.Rev)
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "项目版本并发冲突")
	}
	return nil
}

func (s *DomainService) CreateMilestone(ctx context.Context, rc reqctx.RequestContext, cmd CreateMilestoneCmd) (*Milestone, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(cmd.Name)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 120 || containsControlOrBidi(name) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MILESTONE_NAME", "里程碑名称长度须在 1..120 之间且不含非法控制字符")
	}
	desc := strings.TrimSpace(cmd.Description)
	if utf8.RuneCountInString(desc) > 500 || containsUnsafeMultilineChars(desc) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MILESTONE_DESCRIPTION", "里程碑说明最长 500 字符且不含非法控制字符")
	}
	if cmd.TargetSlot < 0 || cmd.TargetSlot > cpm.MaxSlots {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "目标槽位越界")
	}
	if err := ValidateDeliverableLinks(cmd.DeliverableURLs); err != nil {
		return nil, err
	}

	var out Milestone
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "新增里程碑"); err != nil {
			return err
		}
		if cmd.OwnerID != nil && strings.TrimSpace(*cmd.OwnerID) != "" {
			if ok, mErr := s.existsWorkspaceMemberInTx(txCtx, tx, rc.TenantID, prj.WorkspaceID, strings.TrimSpace(*cmd.OwnerID)); mErr != nil || !ok {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_OWNER", "指定的里程碑责任人不是当前工作空间活跃成员")
			}
		}

		var maxKey sql.NullString
		_ = tx.QueryRowContext(txCtx, `SELECT MAX(sort_key) FROM phg_milestones WHERE tenant_id = ? AND project_id = ?`, rc.TenantID, cmd.ProjectID).Scan(&maxKey)
		sortKey, err := GenerateKeyBetween(maxKey.String, "")
		if err != nil {
			return err
		}

		mid, err := s.idGen.New(id.PrefixMilestone)
		if err != nil {
			return err
		}
		now := s.nowMs()
		m := &Milestone{
			ID:              mid,
			TenantID:        rc.TenantID,
			ProjectID:       cmd.ProjectID,
			Name:            name,
			Description:     desc,
			TargetSlot:      cmd.TargetSlot,
			PredictedSlot:   cmd.TargetSlot,
			Status:          MilestoneUpcoming,
			OwnerID:         cmd.OwnerID,
			SortKey:         sortKey,
			DeliverableURLs: cmd.DeliverableURLs,
			CreatedAtMs:     now,
			UpdatedAtMs:     now,
		}
		RecomputeMilestones([]*Milestone{m}, nil, s.currentEvalSlot())
		if err := insertMilestoneRowInTx(txCtx, tx, m); err != nil {
			return err
		}
		if err := s.refreshProjectHealthAndBumpRevInTx(txCtx, tx, rc.TenantID, prj, now); err != nil {
			return err
		}
		out = *m
		s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type: events.MilestoneCreated, TargetType: events.TargetMilestone, TargetID: m.ID, Payload: milestonePayload(*m),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *DomainService) UpdateMilestone(ctx context.Context, rc reqctx.RequestContext, cmd UpdateMilestoneCmd) (*Milestone, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	if cmd.DeliverableURLs != nil {
		if err := ValidateDeliverableLinks(*cmd.DeliverableURLs); err != nil {
			return nil, err
		}
	}

	var out Milestone
	var pending error
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "修改里程碑"); err != nil {
			return err
		}
		milestones, err := s.loadMilestonesInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		var target *Milestone
		for _, m := range milestones {
			if m.ID == cmd.MilestoneID {
				target = m
				break
			}
		}
		if target == nil {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "MILESTONE_NOT_FOUND", "里程碑不存在")
		}
		mlsBefore := *target
		if cmd.Name != nil {
			nm := strings.TrimSpace(*cmd.Name)
			if utf8.RuneCountInString(nm) < 1 || utf8.RuneCountInString(nm) > 120 || containsControlOrBidi(nm) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MILESTONE_NAME", "里程碑名称长度须在 1..120 之间且不含非法控制字符")
			}
			target.Name = nm
		}
		if cmd.Description != nil {
			desc := strings.TrimSpace(*cmd.Description)
			if utf8.RuneCountInString(desc) > 500 || containsUnsafeMultilineChars(desc) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MILESTONE_DESCRIPTION", "里程碑说明最长 500 字符且不含非法控制字符")
			}
			target.Description = desc
		}
		if cmd.TargetSlot != nil {
			if *cmd.TargetSlot < 0 || *cmd.TargetSlot > cpm.MaxSlots {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "目标槽位越界")
			}
			target.TargetSlot = *cmd.TargetSlot
		}
		if cmd.OwnerID != nil {
			oid := strings.TrimSpace(*cmd.OwnerID)
			if oid == "" {
				target.OwnerID = nil
			} else {
				if ok, mErr := s.existsWorkspaceMemberInTx(txCtx, tx, rc.TenantID, prj.WorkspaceID, oid); mErr != nil || !ok {
					return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_OWNER", "指定的里程碑责任人不是当前工作空间活跃成员")
				}
				target.OwnerID = &oid
			}
		}
		if cmd.DeliverableURLs != nil {
			target.DeliverableURLs = *cmd.DeliverableURLs
		}
		now := s.nowMs()
		oldStatus := target.Status
		if cmd.Status != nil {
			switch *cmd.Status {
			case MilestoneAchieved:
				target.Status = MilestoneAchieved
				tCopy := now
				target.AchievedAtMs = &tCopy
			case MilestoneUpcoming, MilestoneAtRisk, MilestoneOverdue:
				target.Status = *cmd.Status
				target.AchievedAtMs = nil
			default:
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_MILESTONE_STATUS", "非法的里程碑状态")
			}
		}
		if oldStatus != MilestoneAchieved && target.Status == MilestoneAchieved {
			if _, gErr := s.requireApproval(txCtx, rc, ext.ApprovalTarget{
				WorkspaceID: prj.WorkspaceID,
				ProjectID:   prj.ID,
				Action:      ext.ApprovalActionMilestoneSignoff,
				TargetType:  "milestone",
				TargetID:    target.ID,
				Title:       "里程碑验收：" + mlsBefore.Name,
				Payload:     map[string]any{"milestoneId": target.ID},
			}); gErr != nil {
				if _, ok := ext.AsApprovalPending(gErr); ok {
					// Commit only the approval request; the sign-off runs when it is approved.
					pending = gErr
					return nil
				}
				return gErr
			}
		}

		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		RecomputeMilestones([]*Milestone{target}, tasks, s.currentEvalSlot())
		target.UpdatedAtMs = now
		if err := updateMilestoneRowInTx(txCtx, tx, target); err != nil {
			return err
		}
		if err := s.refreshProjectHealthAndBumpRevInTx(txCtx, tx, rc.TenantID, prj, now); err != nil {
			return err
		}
		if oldStatus != target.Status && (target.Status == MilestoneAchieved || oldStatus == MilestoneAchieved) {
			auditAction := "milestone.signoff"
			if oldStatus == MilestoneAchieved && target.Status != MilestoneAchieved {
				auditAction = "milestone.reopen"
			}
			if _, aErr := s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
				TenantID:      rc.TenantID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				KeyID:         rc.KeyID,
				Action:        auditAction,
				RiskLevel:     "L1",
				TargetType:    "milestone",
				TargetID:      target.ID,
				RequestID:     rc.RequestID,
				ClientIP:      rc.ClientIP,
				Payload: map[string]any{
					"projectId": prj.ID,
					"name":      target.Name,
					"from":      oldStatus,
					"to":        target.Status,
				},
				CreatedAtMs: now,
			}); aErr != nil {
				return aErr
			}
		}
		out = *target
		if changes := diffMilestoneFields(mlsBefore, *target); changes != nil {
			evType := events.MilestoneUpdated
			if oldStatus != target.Status && target.Status == MilestoneAchieved {
				evType = events.MilestoneSignedOff
			}
			s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
				Type: evType, TargetType: events.TargetMilestone, TargetID: target.ID, Changes: changes, Payload: milestonePayload(*target),
			})
		}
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

func (s *DomainService) DeleteMilestone(ctx context.Context, rc reqctx.RequestContext, projectID, milestoneID string) error {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "task:write"); err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "删除里程碑"); err != nil {
			return err
		}
		milestones, err := s.loadMilestonesInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(milestones, func(m *Milestone) bool { return m.ID == milestoneID })
		if idx < 0 {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "MILESTONE_NOT_FOUND", "里程碑不存在")
		}
		deletedMls := *milestones[idx]
		if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_milestones WHERE tenant_id = ? AND project_id = ? AND id = ?`, rc.TenantID, projectID, milestoneID); err != nil {
			return err
		}
		now := s.nowMs()
		if err := s.refreshProjectHealthAndBumpRevInTx(txCtx, tx, rc.TenantID, prj, now); err != nil {
			return err
		}
		_, aErr := s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "milestone.delete",
			RiskLevel:     "L1",
			TargetType:    "milestone",
			TargetID:      milestoneID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload:       map[string]any{"projectId": projectID},
			CreatedAtMs:   now,
		})
		if aErr != nil {
			return aErr
		}
		s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type: events.MilestoneDeleted, TargetType: events.TargetMilestone, TargetID: milestoneID, Payload: milestonePayload(deletedMls),
		})
		return nil
	})
}

// ============================================================================
// WBS Tasks, Fractional Move, Status, Reschedule, Delete & Dependencies
// ============================================================================

func (s *DomainService) GetTask(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) (*Task, error) {
	_, role, err := s.requireProjectPermWithRole(ctx, rc, projectID, "task:read")
	if err != nil {
		return nil, err
	}
	t, err := s.loadTaskByIDRead(ctx, rc.TenantID, projectID, taskID)
	if err != nil {
		return nil, err
	}
	if t.Collaborators, err = loadTaskCollaborators(ctx, s.db, rc.TenantID, taskID); err != nil {
		return nil, err
	}
	if role == "viewer" || role == "commenter" {
		t.InternalNote = ""
	}
	return t, nil
}

func (s *DomainService) CreateTask(ctx context.Context, rc reqctx.RequestContext, cmd CreateTaskCmd) (*MutationDelta, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	fp := hashJSON(cmd)
	if cached, hit, err := s.checkIdempotency(rc, "task.create", cmd.IdempotencyKey, fp); err != nil {
		return nil, err
	} else if hit {
		cp := *(cached.(*MutationDelta))
		return &cp, nil
	}

	title := strings.TrimSpace(cmd.Title)
	if utf8.RuneCountInString(title) < 1 || utf8.RuneCountInString(title) > 200 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TASK_TITLE", "任务标题长度须在 1..200 字符之间")
	}
	status := cmd.Status
	if status == "" {
		status = StatusTodo
	}
	if StatusToCode(status) < 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_STATUS", "任务状态不合法")
	}
	prio := cmd.Priority
	if prio == "" {
		prio = PriorityMedium
	}
	if PriorityToCode(prio) < 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PRIORITY", "任务优先级不合法")
	}
	alloc := cmd.AllocationPct
	if alloc == 0 {
		alloc = 100
	}
	if alloc < 10 || alloc > 200 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "负载占比须在 10..200% 之间")
	}
	dur := 2
	if cmd.DurationHalfDays != nil {
		dur = *cmd.DurationHalfDays
	}
	if dur < 0 || dur > 1460 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "任务工期须在 0..1460 工作半天之间")
	}
	cStart := -1
	if cmd.ConstraintStartSlot != nil {
		cStart = *cmd.ConstraintStartSlot
	}
	if cStart < -1 || cStart >= cpm.MaxSlots {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "约束起始槽位越界")
	}
	pct := 0
	if cmd.ProgressPct != nil {
		pct = *cmd.ProgressPct
	}
	if pct < 0 || pct > 100 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "完成度百分比须在 0..100 之间")
	}
	if err := ValidateDeliverableLinks(cmd.DeliverableURLs); err != nil {
		return nil, err
	}
	cleanDesc := strings.TrimSpace(cmd.Description)
	if utf8.RuneCountInString(cleanDesc) > 4000 || containsUnsafeMultilineChars(cleanDesc) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "任务描述最长 4000 字符且不含非法控制字符")
	}
	if utf8.RuneCountInString(cmd.InternalNote) > 2000 || containsUnsafeMultilineChars(cmd.InternalNote) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "内部备注最长 2000 字符且不含非法控制字符")
	}
	itemType := cmd.ItemType
	if itemType == "" {
		itemType = ItemTypeTask
	}
	if err := validateItemType(itemType); err != nil {
		return nil, err
	}
	if err := validateActualSlots(cmd.ActualStartSlot, cmd.ActualEndSlot); err != nil {
		return nil, err
	}
	if err := validatePlannedHoursTenths(cmd.PlannedHoursOverrideTenths); err != nil {
		return nil, err
	}

	var delta *MutationDelta
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "新建任务"); err != nil {
			return err
		}
		if cmd.AssigneeID != nil && strings.TrimSpace(*cmd.AssigneeID) != "" {
			if ok, mErr := s.existsWorkspaceMemberInTx(txCtx, tx, rc.TenantID, prj.WorkspaceID, strings.TrimSpace(*cmd.AssigneeID)); mErr != nil || !ok {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ASSIGNEE", "指定的任务负责人不是当前工作空间活跃成员")
			}
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本已变更").WithDetail("currentRev", prj.Rev)
		}

		if err := s.quotaGuard.CheckAllowance(txCtx, tx, ext.CheckReq{
			TenantID:        rc.TenantID,
			WorkspaceID:     prj.WorkspaceID,
			ProjectID:       prj.ID,
			Item:            ext.QuotaTasksPerProject,
			Delta:           1,
			CurrentOverride: -1,
		}); err != nil {
			return err
		}

		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		taskByID := indexTasksByID(tasks)

		wbsDepth := 1
		var parentPtr *string
		if cmd.ParentTaskID != nil && *cmd.ParentTaskID != "" {
			parent, ok := taskByID[*cmd.ParentTaskID]
			if !ok {
				// Enforce SEC-02: cross-project parent reference returns 422 PHG_PRJ_CROSS_PROJECT_REFERENCE!
				return errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "FOREIGN_ENTITY_PROJECT_MISMATCH", "指定的父任务不属于当前项目")
			}
			if parent.WBSDepth >= 5 {
				return errs.New(CodeWBSDepthExceeded, http.StatusUnprocessableEntity, "MAX_WBS_DEPTH_5_EXCEEDED", "WBS 树最大支持 5 层嵌套")
			}
			wbsDepth = parent.WBSDepth + 1
			cp := *cmd.ParentTaskID
			parentPtr = &cp
		}

		var mlsPtr *string
		if cmd.MilestoneID != nil && *cmd.MilestoneID != "" {
			if ok, err := s.existsMilestoneInProjectInTx(txCtx, tx, rc.TenantID, prj.ID, *cmd.MilestoneID); err != nil || !ok {
				return errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "FOREIGN_ENTITY_PROJECT_MISMATCH", "指定的里程碑不属于当前项目")
			}
			cp := *cmd.MilestoneID
			mlsPtr = &cp
		}

		sortKey, rebalSibs, err := computeSiblingInsertionKey(tasks, parentPtr, cmd.AfterTaskID, cmd.BeforeTaskID, "")
		if err != nil {
			return err
		}
		kanbanKey, rebalKanban, err := computeKanbanInsertionKey(tasks, status, "", "", "")
		if err != nil {
			return err
		}

		now := s.nowMs()
		var compAt *int64
		if status == StatusDone {
			pct = 100
			tCopy := now
			compAt = &tCopy
		} else if pct == 100 && status != StatusCancelled {
			status = StatusDone
			tCopy := now
			compAt = &tCopy
		}

		tid, err := s.idGen.New(id.PrefixTask)
		if err != nil {
			return err
		}
		newTask := &Task{
			ID:                  tid,
			TenantID:            rc.TenantID,
			ProjectID:           prj.ID,
			ParentTaskID:        parentPtr,
			MilestoneID:         mlsPtr,
			WBSDepth:            wbsDepth,
			SortKey:             sortKey,
			KanbanSortKey:       kanbanKey,
			IsSummary:           0,
			Title:               title,
			Description:         strings.TrimSpace(cmd.Description),
			InternalNote:        cmd.InternalNote,
			Status:              status,
			Priority:            prio,
			AssigneeID:          cmd.AssigneeID,
			AllocationPct:       alloc,
			DurationHalfDays:    dur,
			ConstraintStartSlot: cStart,
			StartSlot:           prj.AnchorStartSlot,
			EndSlot:             prj.AnchorStartSlot,
			LSSlot:              prj.AnchorStartSlot,
			LFSlot:              prj.AnchorStartSlot,
			ProgressPct:         pct,
			DeliverableURLs:     cmd.DeliverableURLs,
			CreatedBy:           rc.ActorID,
			CompletedAtMs:       compAt,
			CreatedAtMs:         now,
			UpdatedAtMs:         now,
		}
		newTask.ItemType = itemType
		newTask.ActualStartSlot = cmd.ActualStartSlot
		newTask.ActualEndSlot = cmd.ActualEndSlot
		newTask.PlannedHoursOverrideTenths = cmd.PlannedHoursOverrideTenths

		if err := applySiblingRebalanceInTx(txCtx, tx, rc.TenantID, prj.ID, rebalSibs, now); err != nil {
			return err
		}
		if err := applyKanbanRebalanceInTx(txCtx, tx, rc.TenantID, prj.ID, rebalKanban, now); err != nil {
			return err
		}
		if err := insertTaskRowInTx(txCtx, tx, newTask); err != nil {
			return err
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, cmd.BaseRev)
		if err != nil {
			return err
		}
		mut.CreatedID = tid
		mut.RebalancedSiblings = rebalSibs
		mut.RebalancedKanban = rebalKanban
		delta = mut
		s.emitTaskEvent(txCtx, rc, prj, events.TaskCreated, nil, *newTask, mut, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.storeIdempotency(rc, "task.create", cmd.IdempotencyKey, fp, delta)
	return delta, nil
}

func (s *DomainService) UpdateTask(ctx context.Context, rc reqctx.RequestContext, cmd UpdateTaskCmd) (*MutationDelta, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	if cmd.DeliverableURLs != nil {
		if err := ValidateDeliverableLinks(*cmd.DeliverableURLs); err != nil {
			return nil, err
		}
	}

	var delta *MutationDelta
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "编辑任务"); err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突").WithDetail("currentRev", prj.Rev)
		}

		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		taskByID := indexTasksByID(tasks)
		t, ok := taskByID[cmd.TaskID]
		if !ok {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
		}
		before := *t

		// Summary task immutability guards (D02 §3.2 & §8.1) — reject genuine mutation attempts while allowing echoed unchanged fields!
		if t.IsSummary == 1 {
			if (cmd.DurationHalfDays != nil && *cmd.DurationHalfDays != t.DurationHalfDays) ||
				(cmd.ConstraintStartSlot != nil && *cmd.ConstraintStartSlot != t.ConstraintStartSlot) {
				return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_DURATION_READONLY", "汇总父任务的工期与起止槽由子任务自动包络计算，不可直接修改")
			}
			if cmd.ProgressPct != nil && *cmd.ProgressPct != t.ProgressPct {
				return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_PROGRESS_READONLY", "汇总父任务的进度由子任务自动加权聚合，不可直接修改")
			}
			if cmd.AssigneeID != nil && *cmd.AssigneeID != nil && **cmd.AssigneeID != "" {
				return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_ASSIGNEE_FORBIDDEN", "汇总父任务禁止指派个人执行人")
			}
		}

		if cmd.Title != nil {
			tl := strings.TrimSpace(*cmd.Title)
			if utf8.RuneCountInString(tl) < 1 || utf8.RuneCountInString(tl) > 200 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_TASK_TITLE", "任务标题长度须在 1..200 之间")
			}
			t.Title = tl
		}
		if cmd.Description != nil {
			desc := strings.TrimSpace(*cmd.Description)
			if utf8.RuneCountInString(desc) > 4000 || containsUnsafeMultilineChars(desc) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "任务描述最长 4000 字符且不含非法控制字符")
			}
			t.Description = desc
		}
		if cmd.InternalNote != nil {
			if utf8.RuneCountInString(*cmd.InternalNote) > 2000 || containsUnsafeMultilineChars(*cmd.InternalNote) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "内部备注最长 2000 字符且不含非法控制字符")
			}
			t.InternalNote = *cmd.InternalNote
		}
		if cmd.BlockedReason != nil {
			cleanReason := strings.TrimSpace(*cmd.BlockedReason)
			if utf8.RuneCountInString(cleanReason) > 300 || containsUnsafeMultilineChars(cleanReason) {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "阻塞原因最长 300 字符且不含非法控制字符")
			}
			if t.IsSummary == 0 && t.Status == StatusBlocked {
				t.BlockedReason = cleanReason
			} else if cleanReason == "" {
				t.BlockedReason = ""
			}
		}
		if cmd.Priority != nil {
			if PriorityToCode(*cmd.Priority) < 0 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_PRIORITY", "非法优先级")
			}
			t.Priority = *cmd.Priority
		}
		if cmd.AllocationPct != nil {
			if *cmd.AllocationPct < 10 || *cmd.AllocationPct > 200 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "负载占比须在 10..200% 之间")
			}
			t.AllocationPct = *cmd.AllocationPct
		}
		if cmd.AssigneeID != nil {
			if *cmd.AssigneeID == nil || strings.TrimSpace(**cmd.AssigneeID) == "" {
				t.AssigneeID = nil
			} else {
				cp := strings.TrimSpace(**cmd.AssigneeID)
				if ok, mErr := s.existsWorkspaceMemberInTx(txCtx, tx, rc.TenantID, prj.WorkspaceID, cp); mErr != nil || !ok {
					return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ASSIGNEE", "指定的任务负责人不是当前工作空间活跃成员")
				}
				t.AssigneeID = &cp
			}
		}
		if cmd.MilestoneID != nil {
			if *cmd.MilestoneID == nil || **cmd.MilestoneID == "" {
				t.MilestoneID = nil
			} else {
				mid := **cmd.MilestoneID
				if ok, err := s.existsMilestoneInProjectInTx(txCtx, tx, rc.TenantID, prj.ID, mid); err != nil || !ok {
					return errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "FOREIGN_ENTITY_PROJECT_MISMATCH", "关联里程碑不属于当前项目")
				}
				t.MilestoneID = &mid
			}
		}
		if cmd.DeliverableURLs != nil {
			t.DeliverableURLs = *cmd.DeliverableURLs
		}
		if cmd.DurationHalfDays != nil {
			if *cmd.DurationHalfDays < 0 || *cmd.DurationHalfDays > 1460 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "工期越界")
			}
			t.DurationHalfDays = *cmd.DurationHalfDays
		}
		if cmd.ConstraintStartSlot != nil {
			if *cmd.ConstraintStartSlot < -1 || *cmd.ConstraintStartSlot >= cpm.MaxSlots {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "约束起始槽越界")
			}
			t.ConstraintStartSlot = *cmd.ConstraintStartSlot
		}
		if cmd.ItemType != nil {
			if err := validateItemType(*cmd.ItemType); err != nil {
				return err
			}
			t.ItemType = *cmd.ItemType
		}
		if cmd.ActualStartSlot != nil || cmd.ActualEndSlot != nil {
			if cmd.ActualStartSlot != nil {
				t.ActualStartSlot = *cmd.ActualStartSlot
			}
			if cmd.ActualEndSlot != nil {
				t.ActualEndSlot = *cmd.ActualEndSlot
			}
			if err := validateActualSlots(t.ActualStartSlot, t.ActualEndSlot); err != nil {
				return err
			}
		}
		if cmd.PlannedHoursOverrideTenths != nil {
			if err := validatePlannedHoursTenths(*cmd.PlannedHoursOverrideTenths); err != nil {
				return err
			}
			t.PlannedHoursOverrideTenths = *cmd.PlannedHoursOverrideTenths
		}

		// Collaborators: explicit replacement, or implicit removal of a collaborator promoted to assignee.
		var collabChange map[string]events.Change
		if cmd.Collaborators != nil || (cmd.AssigneeID != nil && t.AssigneeID != nil) {
			curCollabs, err := loadTaskCollaborators(txCtx, tx, rc.TenantID, t.ID)
			if err != nil {
				return err
			}
			var nextCollabs []TaskCollaborator
			if cmd.Collaborators != nil {
				nextCollabs = make([]TaskCollaborator, 0, len(*cmd.Collaborators))
				for _, c := range *cmd.Collaborators {
					nextCollabs = append(nextCollabs, TaskCollaborator{UserID: strings.TrimSpace(c.UserID), AllocationPct: c.AllocationPct})
				}
			} else {
				nextCollabs = slices.DeleteFunc(slices.Clone(curCollabs), func(c TaskCollaborator) bool { return c.UserID == *t.AssigneeID })
			}
			if !collaboratorsEqual(curCollabs, nextCollabs) {
				if err := s.validateCollaboratorSetInTx(txCtx, tx, rc.TenantID, prj.WorkspaceID, t, nextCollabs); err != nil {
					return err
				}
				if err := writeTaskCollaboratorsInTx(txCtx, tx, rc.TenantID, prj.ID, t.ID, curCollabs, nextCollabs, s.nowMs()); err != nil {
					return err
				}
				collabChange = map[string]events.Change{events.TaskFieldCollaborators: {Before: curCollabs, After: nextCollabs}}
			}
		}

		now := s.nowMs()
		var rebalKanban []KanbanKeyPatch
		if cmd.ProgressPct != nil {
			p := *cmd.ProgressPct
			if p < 0 || p > 100 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "进度须在 0..100 之间")
			}
			t.ProgressPct = p
			// Auto-advance leaf task to done when progress_pct == 100 (D02 §3.4)!
			if p == 100 && t.Status != StatusDone && t.Status != StatusCancelled && t.Status != StatusBlocked {
				prevSt := t.Status
				kKey, rk, kErr := computeKanbanInsertionKey(tasks, StatusDone, "", "", t.ID)
				if kErr != nil {
					return kErr
				}
				rebalKanban = rk
				t.Status = StatusDone
				t.KanbanSortKey = kKey
				tCopy := now
				t.CompletedAtMs = &tCopy
				t.BlockedReason = ""
				if cmd.ActualStartSlot == nil || cmd.ActualEndSlot == nil {
					origStart, origEnd := t.ActualStartSlot, t.ActualEndSlot
					applyActualDatesOnStatusTransition(t, prevSt, StatusDone, evalSlotAtMs(now))
					if cmd.ActualStartSlot != nil {
						t.ActualStartSlot = origStart
					}
					if cmd.ActualEndSlot != nil {
						t.ActualEndSlot = origEnd
					}
				}
			} else if p < 100 && t.Status == StatusDone {
				// Lowering progress below 100% on a done task reverts to in_progress and clears completed_at_ms & actual_end_slot.
				kKey, rk, kErr := computeKanbanInsertionKey(tasks, StatusInProgress, "", "", t.ID)
				if kErr != nil {
					return kErr
				}
				rebalKanban = rk
				t.Status = StatusInProgress
				t.KanbanSortKey = kKey
				t.CompletedAtMs = nil
				t.BlockedReason = ""
				if cmd.ActualEndSlot == nil {
					t.ActualEndSlot = nil
				}
			}
		}

		if len(rebalKanban) > 0 {
			if _, err := tx.ExecContext(txCtx, `UPDATE phg_tasks SET kanban_sort_key = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, "~"+t.ID, rc.TenantID, prj.ID, t.ID); err != nil {
				return err
			}
			if err := applyKanbanRebalanceInTx(txCtx, tx, rc.TenantID, prj.ID, rebalKanban, now); err != nil {
				return err
			}
		}
		t.UpdatedAtMs = now
		if err := updateTaskEditableColsInTx(txCtx, tx, t); err != nil {
			return err
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, cmd.BaseRev)
		if err != nil {
			return err
		}
		// Ensure explicitly updated task is included in ChangedTasks even if schedule slots stayed identical.
		ensureTaskInDelta(mut, tasks, t.ID)
		mut.RebalancedKanban = rebalKanban
		delta = mut
		s.emitTaskEvent(txCtx, rc, prj, events.TaskUpdated, &before, *t, mut, collabChange)
		return nil
	})
	return delta, err
}

func (s *DomainService) MoveTask(ctx context.Context, rc reqctx.RequestContext, cmd MoveTaskCmd) (*MutationDelta, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	mode := strings.ToLower(strings.TrimSpace(cmd.Mode))
	if mode == "" {
		mode = "wbs"
	}

	var delta *MutationDelta
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "移动任务"); err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突").WithDetail("currentRev", prj.Rev)
		}

		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		taskByID := indexTasksByID(tasks)
		moving, ok := taskByID[cmd.TaskID]
		if !ok {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
		}
		movingBefore := *moving

		now := s.nowMs()
		var rebalSibs []SiblingKeyPatch
		var rebalKanban []KanbanKeyPatch

		if mode == "kanban" {
			if moving.IsSummary == 1 {
				return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_STATUS_AUTO_DERIVED", "汇总任务不可在看板列直接拖拽流转状态")
			}
			targetSt := cmd.TargetStatus
			if targetSt == "" {
				targetSt = moving.Status
			}
			if targetSt != moving.Status {
				if err := applyLeafTaskStatusTransitionWithOverrides(moving, targetSt, cmd.ProgressPct, cmd.BlockedReason, now, cmd.ActualStartSlotOverride, cmd.ActualEndSlotOverride); err != nil {
					return err
				}
			}
			newKKey, rk, err := computeKanbanInsertionKey(tasks, targetSt, cmd.AfterTaskID, cmd.BeforeTaskID, moving.ID)
			if err != nil {
				return err
			}
			rebalKanban = rk
			moving.KanbanSortKey = newKKey
			if len(rebalKanban) > 0 {
				if _, err := tx.ExecContext(txCtx, `UPDATE phg_tasks SET kanban_sort_key = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, "~"+moving.ID, rc.TenantID, prj.ID, moving.ID); err != nil {
					return err
				}
				if err := applyKanbanRebalanceInTx(txCtx, tx, rc.TenantID, prj.ID, rebalKanban, now); err != nil {
					return err
				}
			}
			if err := updateTaskEditableColsInTx(txCtx, tx, moving); err != nil {
				return err
			}
		} else {
			// WBS reparenting + sibling fractional indexing (D02 §6.1.3).
			var newParentPtr *string
			newDepth := 1
			if cmd.NewParentTaskID != nil && *cmd.NewParentTaskID != "" {
				npID := *cmd.NewParentTaskID
				if npID == moving.ID {
					return errs.New(CodeMoveIntoDescendant, http.StatusUnprocessableEntity, "CANNOT_REPARENT_TO_SELF_OR_DESCENDANT", "禁止将任务挂载到自身或其子孙节点之下")
				}
				npTask, ok := taskByID[npID]
				if !ok {
					return errs.New(CodeCrossProjectReference, http.StatusUnprocessableEntity, "FOREIGN_ENTITY_PROJECT_MISMATCH", "目标父任务不属于当前项目")
				}
				// Walk ancestors of npTask up to root to detect reparenting into own descendant!
				currAnc := npTask.ParentTaskID
				for currAnc != nil && *currAnc != "" {
					if *currAnc == moving.ID {
						return errs.New(CodeMoveIntoDescendant, http.StatusUnprocessableEntity, "CANNOT_REPARENT_TO_SELF_OR_DESCENDANT", "禁止将父任务移入自身子孙节点下")
					}
					ancNode := taskByID[*currAnc]
					if ancNode == nil {
						break
					}
					currAnc = ancNode.ParentTaskID
				}
				newDepth = npTask.WBSDepth + 1
				newParentPtr = &npID
			}

			subHeight, descIDs := computeSubtreeRelativeHeight(tasks, moving.ID)
			if newDepth+subHeight > 5 {
				return errs.New(CodeWBSDepthExceeded, http.StatusUnprocessableEntity, "MAX_WBS_DEPTH_5_EXCEEDED", "移动后子树最大层级深度超过 5 层").
					WithDetail("maxAllowedDepth", 5)
			}

			newSortKey, rs, err := computeSiblingInsertionKey(tasks, newParentPtr, cmd.AfterTaskID, cmd.BeforeTaskID, moving.ID)
			if err != nil {
				return err
			}
			rebalSibs = rs

			beforeMap := cloneTasksValueMap(tasks)
			depthShift := newDepth - moving.WBSDepth
			moving.ParentTaskID = newParentPtr
			moving.WBSDepth = newDepth
			moving.SortKey = newSortKey

			if len(rebalSibs) > 0 {
				if _, err := tx.ExecContext(txCtx, `UPDATE phg_tasks SET sort_key = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, "~"+moving.ID, rc.TenantID, prj.ID, moving.ID); err != nil {
					return err
				}
				if err := applySiblingRebalanceInTx(txCtx, tx, rc.TenantID, prj.ID, rebalSibs, now); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(txCtx,
				`UPDATE phg_tasks SET parent_task_id = ?, wbs_depth = ?, sort_key = ?, updated_at_ms = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				nullableString(newParentPtr), newDepth, newSortKey, now, rc.TenantID, prj.ID, moving.ID); err != nil {
				return err
			}
			if depthShift != 0 && len(descIDs) > 0 {
				for _, dID := range descIDs {
					dt := taskByID[dID]
					dt.WBSDepth += depthShift
					if _, err := tx.ExecContext(txCtx, `UPDATE phg_tasks SET wbs_depth = ?, updated_at_ms = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`,
						dt.WBSDepth, now, rc.TenantID, prj.ID, dID); err != nil {
						return err
					}
				}
			}
			cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
			if err != nil {
				return err
			}
			mut, err := s.recomputeAndPersistInTxWithBaseline(txCtx, tx, rc.TenantID, prj.ID, cal, cmd.BaseRev, beforeMap)
			if err != nil {
				return err
			}
			mut.RebalancedSiblings = rebalSibs
			mut.RebalancedKanban = rebalKanban
			ensureTaskInDelta(mut, tasks, moving.ID)
			delta = mut
			s.emitTaskEvent(txCtx, rc, prj, events.TaskMoved, &movingBefore, *moving, mut, nil)
			return nil
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		// recomputeAndPersistInTx runs ValidateAndSolve + RollupWBS; if reparenting created an implicit WBS cycle
		// or promoted a leaf with illegal SS/FF summary edges, ValidateAndSolve returns an error and rolls back!
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, cmd.BaseRev)
		if err != nil {
			return err
		}
		mut.RebalancedSiblings = rebalSibs
		mut.RebalancedKanban = rebalKanban
		ensureTaskInDelta(mut, tasks, moving.ID)
		delta = mut
		s.emitTaskEvent(txCtx, rc, prj, events.TaskMoved, &movingBefore, *moving, mut, nil)
		return nil
	})
	return delta, err
}

func (s *DomainService) TransitionTaskStatus(ctx context.Context, rc reqctx.RequestContext, cmd TransitionTaskCmd) (*MutationDelta, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	var delta *MutationDelta
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "流转任务状态"); err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突").WithDetail("currentRev", prj.Rev)
		}

		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		taskByID := indexTasksByID(tasks)
		t, ok := taskByID[cmd.TaskID]
		if !ok {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
		}
		if t.IsSummary == 1 {
			return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_STATUS_AUTO_DERIVED", "汇总父任务状态由子任务自动推导，禁止直接变更")
		}

		now := s.nowMs()
		before := *t
		oldStatus := t.Status
		if err := applyLeafTaskStatusTransitionWithOverrides(t, cmd.TargetStatus, cmd.ProgressPct, cmd.BlockedReason, now, cmd.ActualStartSlotOverride, cmd.ActualEndSlotOverride); err != nil {
			return err
		}
		var rebalKanban []KanbanKeyPatch
		if t.Status != oldStatus {
			newKKey, rk, kErr := computeKanbanInsertionKey(tasks, t.Status, "", "", t.ID)
			if kErr != nil {
				return kErr
			}
			rebalKanban = rk
			t.KanbanSortKey = newKKey
			if len(rebalKanban) > 0 {
				if _, err := tx.ExecContext(txCtx, `UPDATE phg_tasks SET kanban_sort_key = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, "~"+t.ID, rc.TenantID, prj.ID, t.ID); err != nil {
					return err
				}
				if err := applyKanbanRebalanceInTx(txCtx, tx, rc.TenantID, prj.ID, rebalKanban, now); err != nil {
					return err
				}
			}
		}
		t.UpdatedAtMs = now
		if err := updateTaskEditableColsInTx(txCtx, tx, t); err != nil {
			return err
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, cmd.BaseRev)
		if err != nil {
			return err
		}
		ensureTaskInDelta(mut, tasks, t.ID)
		mut.RebalancedKanban = rebalKanban
		delta = mut
		s.emitTaskEvent(txCtx, rc, prj, events.TaskStatusChanged, &before, *t, mut, nil)
		return nil
	})
	return delta, err
}

func (s *DomainService) RescheduleTask(ctx context.Context, rc reqctx.RequestContext, cmd RescheduleTaskCmd) (*MutationDelta, error) {
	reqScope := "task:write"
	if cmd.DryRun {
		reqScope = "project:read"
	}
	prj, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, reqScope)
	if err != nil {
		return nil, err
	}
	if cmd.ConstraintStartSlot < -1 || cmd.ConstraintStartSlot >= cpm.MaxSlots {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "约束起始槽越界")
	}
	if cmd.DurationHalfDays != nil && (*cmd.DurationHalfDays < 0 || *cmd.DurationHalfDays > 1460) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "任务工期越界")
	}

	if cmd.DryRun {
		cal, _, err := s.loadCompiledCalendar(ctx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return nil, err
		}
		tasks, err := s.loadTasksRead(ctx, rc.TenantID, prj.ID)
		if err != nil {
			return nil, err
		}
		deps, err := s.loadDepsRead(ctx, rc.TenantID, prj.ID)
		if err != nil {
			return nil, err
		}
		milestones, err := s.loadMilestonesRead(ctx, rc.TenantID, prj.ID)
		if err != nil {
			return nil, err
		}
		beforeSnap := cloneTasksValueMap(tasks)
		var target *Task
		for _, t := range tasks {
			if t.ID == cmd.TaskID {
				target = t
				break
			}
		}
		if target == nil {
			return nil, errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
		}
		if target.IsSummary == 1 {
			return nil, errs.New(cpm.CodeSummaryDirectReschedule, http.StatusUnprocessableEntity, "SUMMARY_TASK_AUTO_ENVELOPED", "禁止对汇总父任务直接设定排期槽位或工期")
		}
		target.ConstraintStartSlot = cmd.ConstraintStartSlot
		if cmd.DurationHalfDays != nil {
			target.DurationHalfDays = *cmd.DurationHalfDays
		}
		ordered := SortTasksPreOrderWBS(tasks)
		solved, err := solveAndRollupTasks(cal, prj.AnchorStartSlot, ordered, deps)
		if err != nil {
			return nil, err
		}
		RecomputeMilestones(milestones, ordered, s.currentEvalSlot())
		riskRep := s.runRiskAuditInternal(prj.ID, prj.Rev, s.currentEvalSlot(), prj.SettingsJSON, cal, ordered, deps, milestones)
		return buildMutationDelta(prj.Rev, ordered, beforeSnap, milestones, solved, riskRep), nil
	}

	var delta *MutationDelta
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		curPrj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(curPrj, "改期"); err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != curPrj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突").WithDetail("currentRev", curPrj.Rev)
		}

		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, curPrj.ID)
		if err != nil {
			return err
		}
		var target *Task
		for _, t := range tasks {
			if t.ID == cmd.TaskID {
				target = t
				break
			}
		}
		if target == nil {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
		}
		if target.IsSummary == 1 {
			return errs.New(cpm.CodeSummaryDirectReschedule, http.StatusUnprocessableEntity, "SUMMARY_TASK_AUTO_ENVELOPED", "禁止对汇总父任务直接改期")
		}

		dur := target.DurationHalfDays
		if cmd.DurationHalfDays != nil {
			dur = *cmd.DurationHalfDays
		}
		if _, err := tx.ExecContext(txCtx,
			`UPDATE phg_tasks SET constraint_start_slot = ?, duration_half_days = ?, updated_at_ms = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			cmd.ConstraintStartSlot, dur, s.nowMs(), rc.TenantID, curPrj.ID, cmd.TaskID); err != nil {
			return err
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, curPrj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTxWithBaseline(txCtx, tx, rc.TenantID, curPrj.ID, cal, cmd.BaseRev, cloneTasksValueMap(tasks))
		if err != nil {
			return err
		}
		delta = mut
		after := *target
		after.ConstraintStartSlot = cmd.ConstraintStartSlot
		after.DurationHalfDays = dur
		s.emitTaskEvent(txCtx, rc, curPrj, events.TaskRescheduled, target, after, mut, nil)
		return nil
	})
	return delta, err
}

func (s *DomainService) DeleteTasks(ctx context.Context, rc reqctx.RequestContext, cmd DeleteTasksCmd) (*MutationDelta, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	if len(cmd.TaskIDs) == 0 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "EMPTY_TASK_IDS", "待删除任务列表不能为空")
	}

	var delta *MutationDelta
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "删除任务"); err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突").WithDetail("currentRev", prj.Rev)
		}

		tasks, err := s.loadTasksInTx(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		taskByID := indexTasksByID(tasks)
		for _, rootID := range cmd.TaskIDs {
			if _, ok := taskByID[rootID]; !ok {
				return errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "待删除任务不存在")
			}
		}

		// Expand full descendant closure to count cascade-deleted nodes (D02 §5.1 & SEC-07 & X-08)!
		toDeleteSet := expandCascadeSubtree(tasks, cmd.TaskIDs)
		sortedDelIDs := make([]string, 0, len(toDeleteSet))
		for tid := range toDeleteSet {
			sortedDelIDs = append(sortedDelIDs, tid)
		}
		slices.Sort(sortedDelIDs)
		paramsHash := hashJSON(sortedDelIDs)

		if len(sortedDelIDs) > 3 {
			if strings.TrimSpace(cmd.ConfirmToken) == "" {
				return errs.NewRetryable(CodeConfirmRequired, http.StatusPreconditionRequired, "CASCADE_DELETE_EXCEEDS_L1_THRESHOLD", "单次或级联删除超过 3 个任务节点，请二次确认后携带确认令牌").
					WithDetail("dryRunSummary", map[string]any{
						"cascadeDeleteCount": len(sortedDelIDs),
						"deletedTaskIds":     sortedDelIDs,
					}).
					WithDetail("paramsHash", paramsHash)
			}
			if s.confirmVerifier != nil {
				if err := s.confirmVerifier.VerifyAndConsume(txCtx, rc, ext.ConfirmVerifyInput{
					Action:     "task.batch_delete",
					TargetID:   prj.ID,
					ParamsHash: paramsHash,
					RawToken:   cmd.ConfirmToken,
				}); err != nil {
					return err
				}
			}
		}

		// Task members cascade away with their task, so capture the audience for task.deleted first.
		deletedMembers, err := s.captureTaskMembersForEvents(txCtx, tx, rc.TenantID, prj.ID)
		if err != nil {
			return err
		}
		// Delete from deepest leaves up to parents so statement-level FK check is 100% happy.
		delNodes := make([]*Task, 0, len(sortedDelIDs))
		for _, tid := range sortedDelIDs {
			delNodes = append(delNodes, taskByID[tid])
		}
		slices.SortFunc(delNodes, func(a, b *Task) int {
			if a.WBSDepth != b.WBSDepth {
				return b.WBSDepth - a.WBSDepth
			}
			return strings.Compare(a.ID, b.ID)
		})
		for _, dn := range delNodes {
			if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`, rc.TenantID, prj.ID, dn.ID); err != nil {
				return err
			}
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, cmd.BaseRev)
		if err != nil {
			return err
		}
		mut.DeletedTaskIDs = sortedDelIDs

		if len(sortedDelIDs) > 3 {
			if _, err := s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
				TenantID:      rc.TenantID,
				ActorID:       rc.ActorID,
				PrincipalType: rc.PrincipalType,
				KeyID:         rc.KeyID,
				Action:        "task.batch_delete",
				RiskLevel:     "L2",
				TargetType:    "project",
				TargetID:      prj.ID,
				RequestID:     rc.RequestID,
				ClientIP:      rc.ClientIP,
				Payload: map[string]any{
					"projectId":        prj.ID,
					"deletedTaskCount": len(sortedDelIDs),
				},
				CreatedAtMs: s.nowMs(),
			}); err != nil {
				return err
			}
		}
		delta = mut
		s.emitTaskDeletedEvents(txCtx, rc, prj, taskByID, cmd.TaskIDs, delNodes, deletedMembers, mut)
		return nil
	})
	return delta, err
}

func (s *DomainService) LinkDependency(ctx context.Context, rc reqctx.RequestContext, cmd LinkDependencyCmd) (*MutationDelta, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	if cmd.PredTaskID == cmd.SuccTaskID {
		return nil, errs.New(cpm.CodeSelfDependency, http.StatusUnprocessableEntity, "TASK_CANNOT_DEPEND_ON_SELF", "任务不能依赖自身")
	}
	if cmd.LagHalfDays < -1460 || cmd.LagHalfDays > 1460 {
		return nil, errs.New(cpm.CodeInvalidLagRange, http.StatusUnprocessableEntity, "LAG_OUT_OF_BOUNDS_1460", "依赖延隔超出 [-1460, 1460] 范围")
	}
	depType := cmd.DepType
	if depType == "" {
		depType = cpm.DepFS
	}

	var delta *MutationDelta
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "新增依赖连线"); err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突").WithDetail("currentRev", prj.Rev)
		}

		// SEC-CPM-05: verify BOTH endpoints strictly belong to (tenant_id, project_id)!
		var endpointCnt int
		if err := tx.QueryRowContext(txCtx,
			`SELECT COUNT(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id IN (?, ?)`,
			rc.TenantID, prj.ID, cmd.PredTaskID, cmd.SuccTaskID).Scan(&endpointCnt); err != nil {
			return err
		}
		if endpointCnt != 2 {
			return errs.New(cpm.CodeCrossProjectDependency, http.StatusUnprocessableEntity, "DEPENDENCY_ENDPOINTS_PROJECT_MISMATCH", "依赖边两端任务必须同属当前项目")
		}

		depID, err := s.idGen.New(id.PrefixDep)
		if err != nil {
			return err
		}
		now := s.nowMs()
		if err := insertDepRowInTx(txCtx, tx, rc.TenantID, prj.ID, cpm.DependencyEdge{
			ID:          depID,
			PredTaskID:  cmd.PredTaskID,
			SuccTaskID:  cmd.SuccTaskID,
			Type:        depType,
			LagHalfDays: cmd.LagHalfDays,
		}, now); err != nil {
			if db.IsUniqueConflict(err) {
				return errs.New(cpm.CodeDuplicateDependency, http.StatusConflict, "DEPENDENCY_PAIR_ALREADY_EXISTS", "这两个任务之间已存在前置依赖边")
			}
			return err
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, cmd.BaseRev)
		if err != nil {
			return err
		}
		newDep := cpm.DependencyEdge{
			ID:          depID,
			PredTaskID:  cmd.PredTaskID,
			SuccTaskID:  cmd.SuccTaskID,
			Type:        depType,
			LagHalfDays: cmd.LagHalfDays,
		}
		if err := s.checkCrossDepCyclesInTx(txCtx, tx, rc.TenantID, prj, []cpm.DependencyEdge{newDep}); err != nil {
			return err
		}
		mut.CreatedID = depID
		mut.ChangedDeps = []cpm.DependencyEdge{newDep}
		delta = mut
		s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type: events.DependencyLinked, TargetType: events.TargetDependency, TargetID: depID,
			Payload: depPayload(depID, cmd.PredTaskID, cmd.SuccTaskID, string(depType), cmd.LagHalfDays, mut),
		})
		return nil
	})
	return delta, err
}

func (s *DomainService) UpdateDependency(ctx context.Context, rc reqctx.RequestContext, cmd UpdateDependencyCmd) (*MutationDelta, error) {
	if _, err := s.requireProjectPerm(ctx, rc, cmd.ProjectID, "task:write"); err != nil {
		return nil, err
	}
	if cmd.LagHalfDays < -1460 || cmd.LagHalfDays > 1460 {
		return nil, errs.New(cpm.CodeInvalidLagRange, http.StatusUnprocessableEntity, "LAG_OUT_OF_BOUNDS_1460", "依赖延隔超出 [-1460, 1460] 范围")
	}

	var delta *MutationDelta
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, cmd.ProjectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "修改依赖"); err != nil {
			return err
		}
		if cmd.BaseRev != nil && *cmd.BaseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突").WithDetail("currentRev", prj.Rev)
		}

		oldDep, err := loadDepRowInTx(txCtx, tx, rc.TenantID, prj.ID, cmd.DepID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx,
			`UPDATE phg_dependencies SET dep_type = ?, lag_half_days = ?, updated_at_ms = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			string(cmd.DepType), cmd.LagHalfDays, s.nowMs(), rc.TenantID, prj.ID, cmd.DepID); err != nil {
			return err
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, cmd.BaseRev)
		if err != nil {
			return err
		}
		delta = mut
		depChanges := map[string]events.Change{}
		if string(oldDep.Type) != string(cmd.DepType) {
			depChanges["depType"] = events.Change{Before: string(oldDep.Type), After: string(cmd.DepType)}
		}
		if oldDep.LagHalfDays != cmd.LagHalfDays {
			depChanges["lagHalfDays"] = events.Change{Before: oldDep.LagHalfDays, After: cmd.LagHalfDays}
		}
		if len(depChanges) > 0 {
			s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
				Type: events.DependencyUpdated, TargetType: events.TargetDependency, TargetID: cmd.DepID, Changes: depChanges,
				Payload: depPayload(cmd.DepID, oldDep.PredTaskID, oldDep.SuccTaskID, string(cmd.DepType), cmd.LagHalfDays, mut),
			})
		}
		return nil
	})
	return delta, err
}

func (s *DomainService) UnlinkDependency(ctx context.Context, rc reqctx.RequestContext, projectID, depID string, baseRev *int64) (*MutationDelta, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "task:write"); err != nil {
		return nil, err
	}
	var delta *MutationDelta
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "删除依赖"); err != nil {
			return err
		}
		if baseRev != nil && *baseRev != prj.Rev {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "版本冲突").WithDetail("currentRev", prj.Rev)
		}

		oldDep, err := loadDepRowInTx(txCtx, tx, rc.TenantID, prj.ID, depID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_dependencies WHERE tenant_id = ? AND project_id = ? AND id = ?`, rc.TenantID, prj.ID, depID); err != nil {
			return err
		}

		cal, _, err := s.loadCompiledCalendarInTx(txCtx, tx, rc.TenantID, prj.CalendarID)
		if err != nil {
			return err
		}
		mut, err := s.recomputeAndPersistInTx(txCtx, tx, rc.TenantID, prj.ID, cal, baseRev)
		if err != nil {
			return err
		}
		mut.DeletedDepIDs = []string{depID}
		delta = mut
		s.publish(txCtx, rc, prj.WorkspaceID, prj.ID, events.Event{
			Type: events.DependencyUnlinked, TargetType: events.TargetDependency, TargetID: depID,
			Payload: depPayload(depID, oldDep.PredTaskID, oldDep.SuccTaskID, string(oldDep.Type), oldDep.LagHalfDays, mut),
		})
		return nil
	})
	return delta, err
}

func (s *DomainService) AuditProjectRisks(ctx context.Context, rc reqctx.RequestContext, projectID string, evalSlot int) (*cpm.RiskAuditReport, error) {
	prj, err := s.requireProjectPerm(ctx, rc, projectID, "project:read")
	if err != nil {
		return nil, err
	}
	if evalSlot <= 0 {
		evalSlot = s.currentEvalSlot()
	}
	cal, _, err := s.loadCompiledCalendar(ctx, rc.TenantID, prj.CalendarID)
	if err != nil {
		return nil, err
	}
	tasks, err := s.loadTasksRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	ordered := SortTasksPreOrderWBS(tasks)
	deps, err := s.loadDepsRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	milestones, err := s.loadMilestonesRead(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	rep := s.runRiskAuditInternal(prj.ID, prj.Rev, evalSlot, prj.SettingsJSON, cal, ordered, deps, milestones)
	return &rep, nil
}

// ============================================================================
// Collab Room Write-Behind & Public Sanitized Portal Projection (D04 & D05)
// ============================================================================

func (s *DomainService) LoadRoomAggregate(ctx context.Context, tenantID, projectID string) (*RoomAggregateState, error) {
	pRow := s.db.QueryRowContext(ctx, `
		SELECT id, workspace_id, calendar_id, code, name, description, status, health_status, health_score,
		       anchor_start_slot, calc_start_slot, calc_end_slot, progress_pct, task_count, critical_task_count,
		       active_baseline_id, template_slug, settings_json, owner_id, rev, completed_at_ms, archived_at_ms,
		       created_at_ms, updated_at_ms
		FROM phg_projects WHERE tenant_id = ? AND id = ?`, tenantID, projectID)
	prj, err := scanProjectSingleRow(pRow, tenantID)
	if err != nil {
		if errors.Is(err, db.ErrNoRows) {
			return nil, errs.New(CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
		}
		return nil, err
	}
	cal, _, err := s.loadCompiledCalendar(ctx, tenantID, prj.CalendarID)
	if err != nil {
		return nil, err
	}
	mlsPtrs, err := s.loadMilestonesRead(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	taskPtrs, err := s.loadTasksRead(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	orderedPtrs := SortTasksPreOrderWBS(taskPtrs)
	deps, err := s.loadDepsRead(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	collabs, err := loadProjectCollaborators(ctx, s.db, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	mlsVals := make([]Milestone, len(mlsPtrs))
	for i, m := range mlsPtrs {
		mlsVals[i] = *m
	}
	taskVals := make([]Task, len(orderedPtrs))
	for i, t := range orderedPtrs {
		taskVals[i] = *t
		taskVals[i].Collaborators = collabs[t.ID]
	}
	return &RoomAggregateState{
		Project:    prj,
		Calendar:   cal,
		Milestones: mlsVals,
		Tasks:      taskVals,
		Deps:       deps,
	}, nil
}

// CommitRoomBatch persists a ProjectRoom Write-Behind batch in the exact 6-step FK-safe order (D04 §4.2):
// 1) UPDATE phg_projects (CAS rev) -> 2) UpsertMilestones -> 3) DeleteDepIDs ->
// 4) UpsertTasks (WBSDepth ASC, ID ASC) -> 5) UpsertDeps -> 6) DeleteTasks (WBSDepth DESC, ID ASC).
func (s *DomainService) CommitRoomBatch(ctx context.Context, batch RoomPersistenceBatch) error {
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		now := s.nowMs()
		healthStatus := batch.HealthStatus
		if healthStatus == "" {
			healthStatus = cpm.HealthOnTrack
		}
		res, err := tx.ExecContext(txCtx, `
			UPDATE phg_projects
			SET rev = ?, health_status = ?, health_score = ?, calc_start_slot = ?, calc_end_slot = ?,
			    progress_pct = ?, task_count = ?, critical_task_count = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND id = ? AND rev = ? AND status NOT IN ('archived', 'completed')`,
			batch.ToRev, healthStatus, batch.HealthScore, batch.CalcStartSlot, batch.CalcEndSlot,
			batch.ProgressPct, batch.TaskCount, batch.CriticalCount, now,
			batch.TenantID, batch.ProjectID, batch.FromRev)
		if err != nil {
			return err
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			return errs.NewRetryable(CodeRevConflict, http.StatusConflict, "OPTIMISTIC_LOCK_MISMATCH", "协同房间刷盘乐观锁版本冲突")
		}

		// Pre-images for domain events (skipped entirely when no bus is configured).
		var pre *roomBatchPreImage
		if s.events != nil {
			if pre, err = s.loadRoomBatchPreImage(txCtx, tx, batch.TenantID, batch.ProjectID); err != nil {
				return err
			}
		}

		// Step 2: UpsertMilestones sorted by ID ASC.
		mlsCopy := slices.Clone(batch.UpsertMilestones)
		slices.SortFunc(mlsCopy, func(a, b Milestone) int { return strings.Compare(a.ID, b.ID) })
		for i := range mlsCopy {
			m := &mlsCopy[i]
			m.TenantID = batch.TenantID
			m.ProjectID = batch.ProjectID
			if m.CreatedAtMs == 0 {
				m.CreatedAtMs = now
			}
			m.UpdatedAtMs = now
			if err := upsertMilestoneRowInTx(txCtx, tx, m); err != nil {
				return err
			}
		}

		// Step 3: DeleteDepIDs sorted by ID ASC.
		delDeps := slices.Clone(batch.DeleteDepIDs)
		slices.Sort(delDeps)
		for _, did := range delDeps {
			if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_dependencies WHERE tenant_id = ? AND project_id = ? AND id = ?`, batch.TenantID, batch.ProjectID, did); err != nil {
				return err
			}
		}

		// Step 4: UpsertTasks sorted by (WBSDepth ASC, ID ASC).
		upTasks := slices.Clone(batch.UpsertTasks)
		slices.SortFunc(upTasks, func(a, b Task) int {
			if a.WBSDepth != b.WBSDepth {
				return a.WBSDepth - b.WBSDepth
			}
			return strings.Compare(a.ID, b.ID)
		})
		for i := range upTasks {
			t := &upTasks[i]
			t.TenantID = batch.TenantID
			t.ProjectID = batch.ProjectID
			if t.CreatedAtMs == 0 {
				t.CreatedAtMs = now
			}
			t.UpdatedAtMs = now
			if err := upsertTaskRowInTx(txCtx, tx, t); err != nil {
				return err
			}
		}

		// Step 5: UpsertDeps sorted by ID ASC.
		upDeps := slices.Clone(batch.UpsertDeps)
		slices.SortFunc(upDeps, func(a, b cpm.DependencyEdge) int { return strings.Compare(a.ID, b.ID) })
		for _, d := range upDeps {
			if err := upsertDepRowInTx(txCtx, tx, batch.TenantID, batch.ProjectID, d, now); err != nil {
				return err
			}
		}

		// Step 6: DeleteTasks sorted by (WBSDepth DESC, ID ASC).
		delTasks := slices.Clone(batch.DeleteTasks)
		slices.SortFunc(delTasks, func(a, b DeletedTaskMeta) int {
			if a.WBSDepth != b.WBSDepth {
				return b.WBSDepth - a.WBSDepth
			}
			return strings.Compare(a.ID, b.ID)
		})
		for _, dt := range delTasks {
			if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`, batch.TenantID, batch.ProjectID, dt.ID); err != nil {
				return err
			}
		}
		if pre != nil {
			s.emitRoomBatchEvents(txCtx, batch, pre, mlsCopy, delDeps, upTasks, upDeps, delTasks)
		}
		return nil
	})
}

// QueryPortalSanitizedProjection executes physical SQL column projection for `/portal/:token` (D02 SEC-08 & D05 §4.3):
// NEVER selects `internal_note`, `blocked_reason`, `deliverable_urls_json`, `settings_json`, or `email`,
// and maps assignees to deterministic anonymous aliases ("研发工程师 A", "研发工程师 B", ...) when hideAssignees == true.
func (s *DomainService) QueryPortalSanitizedProjection(ctx context.Context, tenantID, projectID string, hideAssignees bool) (*PortalRawProjection, error) {
	var pName, healthStatus, calID, wsID string
	var anchorSlot int
	var rev, updatedAtMs int64
	err := s.db.QueryRowContext(ctx, `
		SELECT name, workspace_id, calendar_id, health_status, anchor_start_slot, rev, updated_at_ms
		FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		tenantID, projectID).Scan(&pName, &wsID, &calID, &healthStatus, &anchorSlot, &rev, &updatedAtMs)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New(CodeProjectNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在")
	}
	if err != nil {
		return nil, err
	}

	_, calCfg, err := s.loadCompiledCalendar(ctx, tenantID, calID)
	if err != nil {
		return nil, err
	}

	// Select ONLY non-sensitive columns from phg_milestones (excludes description & deliverable_urls_json).
	mRows, err := s.db.QueryContext(ctx, `
		SELECT id, name, target_slot, predicted_slot, status
		FROM phg_milestones WHERE tenant_id = ? AND project_id = ?
		ORDER BY target_slot ASC, sort_key ASC`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	mlsOut := make([]PortalMilestoneRow, 0)
	for mRows.Next() {
		var pm PortalMilestoneRow
		if err := mRows.Scan(&pm.ID, &pm.Name, &pm.TargetSlot, &pm.PredictedSlot, &pm.Status); err != nil {
			_ = mRows.Close()
			return nil, err
		}
		mlsOut = append(mlsOut, pm)
	}
	_ = mRows.Close()

	// Select ONLY non-sensitive columns from phg_tasks (physically omits internal_note, blocked_reason, deliverable_urls_json & cancelled tasks!).
	tRows, err := s.db.QueryContext(ctx, `
		SELECT id, parent_task_id, milestone_id, wbs_depth, sort_key, is_summary,
		       title, status, assignee_id, duration_half_days, start_slot, end_slot, progress_pct, is_critical
		FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND status <> 'cancelled'`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	var rawTasks []*Task
	for tRows.Next() {
		var t Task
		var pID, mID, aID sql.NullString
		if err := tRows.Scan(&t.ID, &pID, &mID, &t.WBSDepth, &t.SortKey, &t.IsSummary,
			&t.Title, &t.Status, &aID, &t.DurationHalfDays, &t.StartSlot, &t.EndSlot, &t.ProgressPct, &t.IsCritical); err != nil {
			_ = tRows.Close()
			return nil, err
		}
		if pID.Valid {
			s := pID.String
			t.ParentTaskID = &s
		}
		if mID.Valid {
			s := mID.String
			t.MilestoneID = &s
		}
		if aID.Valid {
			s := aID.String
			t.AssigneeID = &s
		}
		rawTasks = append(rawTasks, &t)
	}
	_ = tRows.Close()

	ordered := SortTasksPreOrderWBS(rawTasks)
	wbsCodes := ComputeWBSCodes(ordered)

	var nameMap map[string]string
	if !hideAssignees {
		nameMap = s.loadWorkspaceUserNameMap(ctx, tenantID, wsID)
	}
	aliasByUser := make(map[string]string)
	aliasSeq := 0

	portalTasks := make([]PortalTaskRow, len(ordered))
	mlsWeightedSum := make(map[string]int64)
	mlsWeightTot := make(map[string]int64)

	for i, t := range ordered {
		label := ""
		if t.AssigneeID != nil && *t.AssigneeID != "" {
			uid := *t.AssigneeID
			if hideAssignees {
				if existing, ok := aliasByUser[uid]; ok {
					label = existing
				} else {
					letter := string(rune('A' + (aliasSeq % 26)))
					if aliasSeq >= 26 {
						letter = fmt.Sprintf("%c%d", 'A'+(aliasSeq%26), aliasSeq/26)
					}
					aliasSeq++
					label = "研发工程师 " + letter
					aliasByUser[uid] = label
				}
			} else {
				label = nameMap[uid]
			}
		}
		pStr := ""
		if t.ParentTaskID != nil {
			pStr = *t.ParentTaskID
		}
		mStr := ""
		if t.MilestoneID != nil {
			mStr = *t.MilestoneID
		}
		if t.IsSummary == 0 && t.Status != StatusCancelled && mStr != "" {
			w := int64(max(1, t.DurationHalfDays))
			mlsWeightedSum[mStr] += w * int64(t.ProgressPct)
			mlsWeightTot[mStr] += w
		}
		rawUID := ""
		if t.AssigneeID != nil {
			rawUID = *t.AssigneeID
		}
		portalTasks[i] = PortalTaskRow{
			ID:               t.ID,
			ParentTaskID:     pStr,
			MilestoneID:      mStr,
			WBSCode:          wbsCodes[i],
			Title:            t.Title,
			Status:           t.Status,
			StartSlot:        t.StartSlot,
			EndSlot:          t.EndSlot,
			DurationHalfDays: t.DurationHalfDays,
			ProgressPct:      t.ProgressPct,
			IsCritical:       t.IsCritical,
			AssigneeLabel:    label,
			RawAssigneeID:    rawUID,
			SortKey:          t.SortKey,
		}
	}

	for i := range mlsOut {
		tot := mlsWeightTot[mlsOut[i].ID]
		if tot > 0 {
			mlsOut[i].CompletionPct = int((mlsWeightedSum[mlsOut[i].ID]*2 + tot) / (2 * tot))
		}
	}

	rawDeps, err := s.loadDepsRead(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	visibleTaskSet := make(map[string]struct{}, len(portalTasks))
	for _, pt := range portalTasks {
		visibleTaskSet[pt.ID] = struct{}{}
	}
	deps := make([]cpm.DependencyEdge, 0, len(rawDeps))
	for _, d := range rawDeps {
		if _, okU := visibleTaskSet[d.PredTaskID]; !okU {
			continue
		}
		if _, okV := visibleTaskSet[d.SuccTaskID]; !okV {
			continue
		}
		deps = append(deps, d)
	}
	overrides := calCfg.Overrides
	if overrides == nil {
		overrides = make([]cpm.OverrideRule, 0)
	}
	anchorDate, _ := cpm.SlotToISODate(anchorSlot)
	return &PortalRawProjection{
		ProjectName:     pName,
		AnchorStartDate: anchorDate,
		HealthStatus:    healthStatus,
		Rev:             rev,
		UpdatedAtMs:     updatedAtMs,
		WorkweekMask:    calCfg.WorkweekMask,
		Overrides:       overrides,
		Milestones:      mlsOut,
		Tasks:           portalTasks,
		Dependencies:    deps,
	}, nil
}

// ============================================================================
// Cross-Project Actionable Tasks & Lightweight Task Activity / Comments
// ============================================================================

// ListWorkspaceMyTasks aggregates open non-summary tasks across active projects visible to the caller.
// scope == "mine" (default) returns tasks assigned to rc.ActorID or where rc.ActorID is a collaborator (D09 §4.4);
// scope == "workspace" returns all open tasks across visible projects in the workspace.
func (s *DomainService) ListWorkspaceMyTasks(ctx context.Context, rc reqctx.RequestContext, workspaceID, scope string) ([]MyActionableTaskDTO, error) {
	wsRole, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read", "")
	if err != nil {
		return nil, err
	}
	if rc.IsKeyOrAgent() && rc.BoundWorkspace != "" && rc.BoundWorkspace != workspaceID {
		return nil, errs.New("PHG_AUTH_FORBIDDEN", http.StatusForbidden, "API_KEY_WORKSPACE_MISMATCH", "API 密钥不允许跨工作空间查询待办")
	}

	q := `
		SELECT t.id, t.project_id, p.code, p.name, t.title, t.status, t.priority,
		       COALESCE(t.assignee_id, ''), t.start_slot, t.end_slot, t.duration_half_days,
		       t.progress_pct, t.is_critical, COALESCE(t.blocked_reason, '')
		FROM phg_tasks t
		JOIN phg_projects p ON p.id = t.project_id AND p.tenant_id = t.tenant_id
		WHERE t.tenant_id = ? AND p.workspace_id = ?
		  AND p.status IN ('planning', 'active')
		  AND t.is_summary = 0
		  AND t.status NOT IN ('done', 'cancelled')`
	args := []any{rc.TenantID, workspaceID}

	if rc.PrincipalType != reqctx.PrincipalSystem && wsRole != "owner" && wsRole != "admin" {
		q += ` AND (
			COALESCE(p.visibility, 'workspace') <> 'private'
			OR EXISTS (
				SELECT 1 FROM phg_project_members pm
				WHERE pm.tenant_id = p.tenant_id
				  AND pm.project_id = p.id
				  AND pm.user_id = ?
			)
		)`
		args = append(args, rc.ActorID)
	}

	if strings.TrimSpace(scope) != "workspace" {
		q += ` AND (
			t.assignee_id = ?
			OR EXISTS (
				SELECT 1 FROM phg_task_members tm
				WHERE tm.tenant_id = t.tenant_id
				  AND tm.project_id = t.project_id
				  AND tm.task_id = t.id
				  AND tm.user_id = ?
				  AND tm.role = 'collaborator'
			)
		)`
		args = append(args, rc.ActorID, rc.ActorID)
	}
	if rc.IsKeyOrAgent() && len(rc.AllowedProjects) > 0 {
		placeholders := make([]string, len(rc.AllowedProjects))
		for i, pid := range rc.AllowedProjects {
			placeholders[i] = "?"
			args = append(args, pid)
		}
		q += ` AND t.project_id IN (` + strings.Join(placeholders, ",") + `)`
	}
	q += ` ORDER BY CASE WHEN t.status = 'blocked' THEN 0 ELSE 1 END ASC, t.is_critical DESC, t.end_slot ASC, t.id ASC LIMIT 120`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]MyActionableTaskDTO, 0)
	for rows.Next() {
		var item MyActionableTaskDTO
		var isCrit int
		if err := rows.Scan(
			&item.ID, &item.ProjectID, &item.ProjectCode, &item.ProjectName, &item.Title,
			&item.Status, &item.Priority, &item.AssigneeID, &item.StartSlot, &item.EndSlot,
			&item.DurationHalfDays, &item.ProgressPct, &isCrit, &item.BlockedReason,
		); err != nil {
			return nil, err
		}
		if !rc.IsProjectAllowed(item.ProjectID) {
			continue
		}
		item.IsCritical = isCrit == 1
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListTaskActivity reads immutable task progress comments & status change events from phg_audit_logs.
func (s *DomainService) ListTaskActivity(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) ([]TaskActivityDTO, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "task:read"); err != nil {
		return nil, err
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		rc.TenantID, projectID, taskID).Scan(&exists); err != nil || exists == 0 {
		return nil, errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, a.seq_no, a.action, a.actor_id,
		       COALESCE(u.display_name, '系统成员'), COALESCE(u.avatar_color, '#4F46E5'),
		       a.payload_json, a.created_at_ms
		FROM phg_audit_logs a
		LEFT JOIN phg_users u ON u.id = a.actor_id AND u.tenant_id = a.tenant_id
		WHERE a.tenant_id = ? AND a.target_type = 'task' AND a.target_id = ?
		ORDER BY a.seq_no DESC
		LIMIT 50`, rc.TenantID, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]TaskActivityDTO, 0)
	for rows.Next() {
		var item TaskActivityDTO
		var payloadJSON string
		if err := rows.Scan(&item.ID, &item.SeqNo, &item.Action, &item.ActorID, &item.ActorName, &item.ActorColor, &payloadJSON, &item.CreatedAtMs); err != nil {
			return nil, err
		}
		item.Text = formatTaskActivitySummary(item.Action, payloadJSON)
		out = append(out, item)
	}
	return out, rows.Err()
}

// AddTaskComment appends a lightweight immutable text progress update onto phg_audit_logs for a task.
func (s *DomainService) AddTaskComment(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, text string) (*TaskActivityDTO, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "comment:write"); err != nil {
		return nil, err
	}
	clean := strings.TrimSpace(text)
	if rlen := utf8.RuneCountInString(clean); rlen < 1 || rlen > 1000 {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_COMMENT_LENGTH", "进展动态内容须在 1..1000 字符之间")
	}
	if containsUnsafeMultilineChars(clean) {
		return nil, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "UNSAFE_CONTROL_OR_BIDI_CHAR", "进展动态包含非法控制字符或双向覆盖字符")
	}

	now := s.nowMs()
	var actorName, actorColor string
	_ = s.db.QueryRowContext(ctx, `SELECT display_name, avatar_color FROM phg_users WHERE tenant_id = ? AND id = ?`,
		rc.TenantID, rc.ActorID).Scan(&actorName, &actorColor)
	if actorName == "" {
		actorName = "协作者"
	}
	if actorColor == "" {
		actorColor = "#2563EB"
	}

	var rec *ext.AuditRecord
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "新增进展动态"); err != nil {
			return err
		}
		var taskTitle string
		if err := tx.QueryRowContext(txCtx, `SELECT title FROM phg_tasks WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, projectID, taskID).Scan(&taskTitle); err != nil {
			return errs.New(CodeProjectNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
		}
		var cmtCount int
		if err := tx.QueryRowContext(txCtx, `
			SELECT COUNT(1) FROM phg_audit_logs
			WHERE tenant_id = ? AND target_type = 'task' AND target_id = ? AND action = 'task.comment'`,
			rc.TenantID, taskID).Scan(&cmtCount); err == nil && cmtCount >= 500 {
			return errs.New(CodeInvalidInput, http.StatusConflict, "TASK_COMMENT_CAP_REACHED", "单个任务最多保留 500 条进展动态")
		}
		r, aErr := s.auditLogger.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: rc.PrincipalType,
			KeyID:         rc.KeyID,
			Action:        "task.comment",
			RiskLevel:     "L1",
			TargetType:    "task",
			TargetID:      taskID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId": projectID,
				"text":      clean,
			},
			CreatedAtMs: now,
		})
		rec = r
		if aErr != nil {
			return aErr
		}
		s.publish(txCtx, rc, prj.WorkspaceID, projectID, events.Event{
			Type: events.CommentCreated, TargetType: events.TargetComment, TargetID: r.ID,
			Payload: events.CommentPayload{CommentID: r.ID, TaskID: taskID, TaskTitle: taskTitle, Text: clean},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	dto := &TaskActivityDTO{
		ID:          rec.ID,
		SeqNo:       rec.SeqNo,
		Action:      "task.comment",
		ActorID:     rc.ActorID,
		ActorName:   actorName,
		ActorColor:  actorColor,
		Text:        clean,
		CreatedAtMs: now,
	}
	return dto, nil
}

func formatTaskActivitySummary(action, payloadJSON string) string {
	var mp map[string]any
	_ = json.Unmarshal([]byte(payloadJSON), &mp)
	if action == "task.comment" {
		if txt, ok := mp["text"].(string); ok && txt != "" {
			return txt
		}
	}
	if action == "task.status_change" || action == "task.transition" {
		fromSt, _ := mp["fromStatus"].(string)
		toSt, _ := mp["toStatus"].(string)
		reason, _ := mp["blockedReason"].(string)
		if toSt != "" {
			s := fmt.Sprintf("将状态由 %s 变更为 %s", fromSt, toSt)
			if reason != "" {
				s += "（阻塞原因：" + reason + "）"
			}
			return s
		}
	}
	switch action {
	case "task.create":
		return "创建了该任务节点"
	case "task.update":
		return "更新了任务属性或排期配置"
	case "task.reschedule":
		return "调整了任务计划起止日期或工期"
	case "task.move":
		return "调整了 WBS 层级或排序位置"
	default:
		return "执行了操作 " + action
	}
}
