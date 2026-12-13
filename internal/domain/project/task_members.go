package project

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// MaxCollaboratorsPerTask bounds the collaborator set so snapshot rows stay small.
const MaxCollaboratorsPerTask = 20

// TaskCollaboratorsResult is returned by collaborator mutations. NewRev is the bumped project rev that
// callers broadcast to collab rooms (collaborators are part of the snapshot).
type TaskCollaboratorsResult struct {
	TaskID        string             `json:"taskId"`
	Collaborators []TaskCollaborator `json:"collaborators"`
	NewRev        int64              `json:"newRev"`
}

// ============================================================================
// v10 shared-field validation
// ============================================================================

func validateItemType(t string) error {
	if ItemTypeToCode(t) < 0 {
		return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_ITEM_TYPE", "事项类型仅支持 需求/任务/缺陷/子任务")
	}
	return nil
}

func validateActualSlots(start, end *int) error {
	for _, p := range []*int{start, end} {
		if p != nil && (*p < 0 || *p >= cpm.MaxSlots) {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "实际开始/完成槽位越界")
		}
	}
	if start != nil && end != nil && *end < *start {
		return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "ACTUAL_END_BEFORE_START", "实际完成时间不能早于实际开始时间")
	}
	return nil
}

func validatePlannedHoursTenths(p *int) error {
	if p != nil && (*p < 0 || *p > MaxPlannedHoursOverrideTenths) {
		return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "计划工时须在 0..9999.9 小时之间")
	}
	return nil
}

// ============================================================================
// phg_task_members storage
// ============================================================================

// loadProjectCollaborators returns collaborators per task id, each list in insertion order.
func loadProjectCollaborators(ctx context.Context, q db.Tx, tenantID, projectID string) (map[string][]TaskCollaborator, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT task_id, user_id, allocation_pct FROM phg_task_members
		WHERE tenant_id = ? AND project_id = ? AND role = 'collaborator'
		ORDER BY task_id, created_at_ms, user_id`, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string][]TaskCollaborator)
	for rows.Next() {
		var taskID string
		var c TaskCollaborator
		if err := rows.Scan(&taskID, &c.UserID, &c.AllocationPct); err != nil {
			return nil, err
		}
		out[taskID] = append(out[taskID], c)
	}
	return out, rows.Err()
}

func loadTaskCollaborators(ctx context.Context, q db.Tx, tenantID, taskID string) ([]TaskCollaborator, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT user_id, allocation_pct FROM phg_task_members
		WHERE tenant_id = ? AND task_id = ? AND role = 'collaborator'
		ORDER BY created_at_ms, user_id`, tenantID, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]TaskCollaborator, 0)
	for rows.Next() {
		var c TaskCollaborator
		if err := rows.Scan(&c.UserID, &c.AllocationPct); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func loadTaskWatcherIDs(ctx context.Context, q db.Tx, tenantID, taskID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT user_id FROM phg_task_members
		WHERE tenant_id = ? AND task_id = ? AND role = 'watcher'
		ORDER BY created_at_ms, user_id`, tenantID, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0)
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

// loadProjectMemberIDsByTask returns user ids per task for one role (used to snapshot audiences of
// tasks about to be deleted, since the FK cascade removes their rows).
func loadProjectMemberIDsByTask(ctx context.Context, q db.Tx, tenantID, projectID, role string) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT task_id, user_id FROM phg_task_members
		WHERE tenant_id = ? AND project_id = ? AND role = ?
		ORDER BY task_id, created_at_ms, user_id`, tenantID, projectID, role)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string][]string)
	for rows.Next() {
		var tid, uid string
		if err := rows.Scan(&tid, &uid); err != nil {
			return nil, err
		}
		out[tid] = append(out[tid], uid)
	}
	return out, rows.Err()
}

// validateCollaboratorSetInTx checks every collaborator is an active workspace member, has a 1..100
// allocation, appears once, is not the task's owner, and that the set fits MaxCollaboratorsPerTask.
func (s *DomainService) validateCollaboratorSetInTx(ctx context.Context, tx db.Tx, tenantID, workspaceID string, t *Task, list []TaskCollaborator) error {
	if len(list) > 0 && t.IsSummary == 1 {
		return errs.New(CodeSummaryImmutableField, http.StatusUnprocessableEntity, "SUMMARY_COLLABORATOR_FORBIDDEN", "汇总父任务不可添加协作者，请在子任务上分配")
	}
	if len(list) > MaxCollaboratorsPerTask {
		return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TOO_MANY_COLLABORATORS", "单个任务最多 20 名协作者")
	}
	seen := make(map[string]bool, len(list))
	for _, c := range list {
		if c.AllocationPct < 1 || c.AllocationPct > 100 {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_FIELD_RANGE", "协作者投入比例须在 1..100% 之间")
		}
		if seen[c.UserID] {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "DUPLICATE_COLLABORATOR", "协作者不能重复添加")
		}
		seen[c.UserID] = true
		if t.AssigneeID != nil && *t.AssigneeID == c.UserID {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "COLLABORATOR_IS_ASSIGNEE", "任务负责人无需再添加为协作者")
		}
		if ok, err := s.existsWorkspaceMemberInTx(ctx, tx, tenantID, workspaceID, c.UserID); err != nil {
			return err
		} else if !ok {
			return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_COLLABORATOR", "协作者必须是当前工作空间的活跃成员")
		}
	}
	return nil
}

// writeTaskCollaboratorsInTx turns the stored set `before` into `after` with minimal row changes so
// unchanged collaborators keep their insertion order.
func writeTaskCollaboratorsInTx(ctx context.Context, tx db.Tx, tenantID, projectID, taskID string, before, after []TaskCollaborator, nowMs int64) error {
	afterPct := make(map[string]int, len(after))
	for _, c := range after {
		afterPct[c.UserID] = c.AllocationPct
	}
	beforePct := make(map[string]int, len(before))
	for _, c := range before {
		beforePct[c.UserID] = c.AllocationPct
		if _, keep := afterPct[c.UserID]; !keep {
			if _, err := tx.ExecContext(ctx, `DELETE FROM phg_task_members WHERE tenant_id = ? AND task_id = ? AND user_id = ? AND role = 'collaborator'`,
				tenantID, taskID, c.UserID); err != nil {
				return err
			}
		}
	}
	for i, c := range after {
		prev, existed := beforePct[c.UserID]
		switch {
		case !existed:
			// i keeps insertion order stable for rows written within the same millisecond.
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO phg_task_members (tenant_id, project_id, task_id, user_id, role, allocation_pct, created_at_ms)
				VALUES (?, ?, ?, ?, 'collaborator', ?, ?)`,
				tenantID, projectID, taskID, c.UserID, c.AllocationPct, nowMs+int64(i)); err != nil {
				return err
			}
		case prev != c.AllocationPct:
			if _, err := tx.ExecContext(ctx, `UPDATE phg_task_members SET allocation_pct = ? WHERE tenant_id = ? AND task_id = ? AND user_id = ? AND role = 'collaborator'`,
				c.AllocationPct, tenantID, taskID, c.UserID); err != nil {
				return err
			}
		}
	}
	return nil
}

func collaboratorsEqual(a, b []TaskCollaborator) bool {
	return slices.Equal(a, b)
}

// ============================================================================
// Service methods (data API exposed over HTTP by the taskcollab module)
// ============================================================================

// SetTaskCollaborator adds userID as a collaborator or updates their allocation (1..100%).
func (s *DomainService) SetTaskCollaborator(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string, allocationPct int) (*TaskCollaboratorsResult, error) {
	userID = strings.TrimSpace(userID)
	return s.mutateTaskCollaborators(ctx, rc, projectID, taskID, func(cur []TaskCollaborator) []TaskCollaborator {
		next := slices.Clone(cur)
		for i := range next {
			if next[i].UserID == userID {
				next[i].AllocationPct = allocationPct
				return next
			}
		}
		return append(next, TaskCollaborator{UserID: userID, AllocationPct: allocationPct})
	})
}

// RemoveTaskCollaborator removes userID from the collaborators (no-op when absent).
func (s *DomainService) RemoveTaskCollaborator(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string) (*TaskCollaboratorsResult, error) {
	userID = strings.TrimSpace(userID)
	return s.mutateTaskCollaborators(ctx, rc, projectID, taskID, func(cur []TaskCollaborator) []TaskCollaborator {
		return slices.DeleteFunc(slices.Clone(cur), func(c TaskCollaborator) bool { return c.UserID == userID })
	})
}

func (s *DomainService) mutateTaskCollaborators(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string, apply func([]TaskCollaborator) []TaskCollaborator) (*TaskCollaboratorsResult, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "task:write"); err != nil {
		return nil, err
	}
	var out *TaskCollaboratorsResult
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		if err := requireProjectWritable(prj, "调整协作者"); err != nil {
			return err
		}
		t, err := s.loadTaskInTx(txCtx, tx, rc.TenantID, projectID, taskID)
		if err != nil {
			return err
		}
		before, err := loadTaskCollaborators(txCtx, tx, rc.TenantID, taskID)
		if err != nil {
			return err
		}
		after := apply(before)
		if collaboratorsEqual(before, after) {
			out = &TaskCollaboratorsResult{TaskID: taskID, Collaborators: before, NewRev: prj.Rev}
			return nil
		}
		if err := s.validateCollaboratorSetInTx(txCtx, tx, rc.TenantID, prj.WorkspaceID, t, after); err != nil {
			return err
		}
		now := s.nowMs()
		if err := writeTaskCollaboratorsInTx(txCtx, tx, rc.TenantID, projectID, taskID, before, after, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `UPDATE phg_tasks SET updated_at_ms = ? WHERE tenant_id = ? AND project_id = ? AND id = ?`, now, rc.TenantID, projectID, taskID); err != nil {
			return err
		}
		if err := s.bumpProjectRevInTx(txCtx, tx, rc.TenantID, projectID, prj.Rev, now); err != nil {
			return err
		}
		out = &TaskCollaboratorsResult{TaskID: taskID, Collaborators: after, NewRev: prj.Rev + 1}
		t.Collaborators = after
		s.emitTaskEvent(txCtx, rc, prj, events.TaskUpdated, t, *t, &MutationDelta{NewRev: prj.Rev + 1}, map[string]events.Change{
			events.TaskFieldCollaborators: {Before: before, After: after},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AddTaskWatcher subscribes userID to the task's notifications. Any project reader may watch a task
// themselves; adding someone else requires task:write. Watchers are not in the snapshot (no rev bump).
func (s *DomainService) AddTaskWatcher(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string) ([]string, error) {
	return s.mutateTaskWatchers(ctx, rc, projectID, taskID, strings.TrimSpace(userID), true)
}

// RemoveTaskWatcher unsubscribes userID (self with task:read, others with task:write).
func (s *DomainService) RemoveTaskWatcher(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string) ([]string, error) {
	return s.mutateTaskWatchers(ctx, rc, projectID, taskID, strings.TrimSpace(userID), false)
}

func (s *DomainService) mutateTaskWatchers(ctx context.Context, rc reqctx.RequestContext, projectID, taskID, userID string, add bool) ([]string, error) {
	scope := "task:write"
	if userID == rc.ActorID {
		scope = "task:read"
	}
	if _, err := s.requireProjectPerm(ctx, rc, projectID, scope); err != nil {
		return nil, err
	}
	var out []string
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		prj, err := s.loadProjectInTx(txCtx, tx, rc.TenantID, projectID)
		if err != nil {
			return err
		}
		t, err := s.loadTaskInTx(txCtx, tx, rc.TenantID, projectID, taskID)
		if err != nil {
			return err
		}
		before, err := loadTaskWatcherIDs(txCtx, tx, rc.TenantID, taskID)
		if err != nil {
			return err
		}
		present := slices.Contains(before, userID)
		if add == present {
			out = before
			return nil
		}
		if add {
			if ok, mErr := s.existsWorkspaceMemberInTx(txCtx, tx, rc.TenantID, prj.WorkspaceID, userID); mErr != nil {
				return mErr
			} else if !ok {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_WATCHER", "关注人必须是当前工作空间的活跃成员")
			}
			if len(before) >= 100 {
				return errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "TOO_MANY_WATCHERS", "单个任务最多 100 名关注人")
			}
			if _, err := tx.ExecContext(txCtx, `
				INSERT INTO phg_task_members (tenant_id, project_id, task_id, user_id, role, allocation_pct, created_at_ms)
				VALUES (?, ?, ?, ?, 'watcher', 0, ?)`, rc.TenantID, projectID, taskID, userID, s.nowMs()); err != nil {
				return err
			}
			out = append(slices.Clone(before), userID)
		} else {
			if _, err := tx.ExecContext(txCtx, `DELETE FROM phg_task_members WHERE tenant_id = ? AND task_id = ? AND user_id = ? AND role = 'watcher'`,
				rc.TenantID, taskID, userID); err != nil {
				return err
			}
			out = slices.DeleteFunc(slices.Clone(before), func(u string) bool { return u == userID })
		}
		s.emitTaskEvent(txCtx, rc, prj, events.TaskUpdated, t, *t, &MutationDelta{NewRev: prj.Rev}, map[string]events.Change{
			events.TaskFieldWatchers: {Before: before, After: out},
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListTaskWatchers returns the watcher user ids of a task in subscription order.
func (s *DomainService) ListTaskWatchers(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) ([]string, error) {
	if _, err := s.requireProjectPerm(ctx, rc, projectID, "task:read"); err != nil {
		return nil, err
	}
	if _, err := s.loadTaskInTx(ctx, s.db, rc.TenantID, projectID, taskID); err != nil {
		return nil, err
	}
	return loadTaskWatcherIDs(ctx, s.db, rc.TenantID, taskID)
}

// loadTaskInTx loads one task of the project (404 when it does not belong to it).
func (s *DomainService) loadTaskInTx(ctx context.Context, tx db.Tx, tenantID, projectID, taskID string) (*Task, error) {
	rows, err := tx.QueryContext(ctx, selectTasksSQL+` AND id = ? LIMIT 1`, tenantID, projectID, taskID)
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
