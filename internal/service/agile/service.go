package agile

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/events"
	"github.com/tokeny-ai/phasegrid/internal/platform/ext"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// Config wires dependencies into the Agile & Sprints service.
type Config struct {
	DB      *db.DBBundle
	Events  *events.Bus
	Audit   ext.AuditLogger
	NowFunc func() int64
}

// Service implements Sprint lifecycle, Backlog/Sprint item management, Bug metadata,
// daily burndown snapshots, burndown curves, and team velocity metrics.
type Service struct {
	db      *db.DBBundle
	events  *events.Bus
	audit   ext.AuditLogger
	nowFunc func() int64
}

// NewService constructs an Agile Service with safe defaults for optional seams.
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
	}
}

func (s *Service) nowMs() int64 {
	return s.nowFunc()
}

func (s *Service) todayISO() string {
	return currentDateCST(s.nowMs())
}

// authorizeProject verifies the project belongs to tenantID and returns its workspace_id.
// When requireWritable is true, archived and completed projects are rejected with 409 Conflict.
func (s *Service) authorizeProject(ctx context.Context, q db.Tx, tenantID, projectID string, requireWritable bool) (string, error) {
	if tenantID == "" {
		return "", errs.New("PHG_AUTH_UNAUTHORIZED", http.StatusUnauthorized, "MISSING_TENANT", "缺少有效租户身份")
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return "", errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_PROJECT_ID", "缺少项目标识")
	}
	var wsID, status string
	err := q.QueryRowContext(ctx,
		`SELECT workspace_id, status FROM phg_projects WHERE tenant_id = ? AND id = ?`,
		tenantID, pid,
	).Scan(&wsID, &status)
	if errors.Is(err, db.ErrNoRows) {
		return "", errs.New(CodeNotFound, http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
	}
	if err != nil {
		return "", err
	}
	if requireWritable {
		if status == "archived" {
			return "", errs.New("PHG_PRJ_ARCHIVED_READONLY", http.StatusConflict, "PROJECT_IS_ARCHIVED", "项目已归档，无法修改迭代数据")
		}
		if status == "completed" {
			return "", errs.New("PHG_PRJ_COMPLETED_READONLY", http.StatusConflict, "PROJECT_IS_COMPLETED", "已结项项目为只读，无法修改迭代数据")
		}
	}
	return wsID, nil
}

// loadProjectWorkspace verifies the project belongs to rc.TenantID and returns its workspace_id.
func (s *Service) loadProjectWorkspace(ctx context.Context, q db.Tx, tenantID, projectID string) (string, error) {
	return s.authorizeProject(ctx, q, tenantID, projectID, false)
}

func (s *Service) loadSprintRow(ctx context.Context, q db.Tx, tenantID, projectID, sprintID string) (*SprintDTO, error) {
	sid := strings.TrimSpace(sprintID)
	if sid == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_SPRINT_ID", "缺少迭代标识")
	}
	var sp SprintDTO
	err := q.QueryRowContext(ctx, `
		SELECT id, workspace_id, project_id, name, goal, start_date, end_date, status,
		       capacity_points, started_at_ms, closed_at_ms, created_by, created_at_ms, updated_at_ms
		FROM phg_sprints
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, sid,
	).Scan(
		&sp.ID, &sp.WorkspaceID, &sp.ProjectID, &sp.Name, &sp.Goal,
		&sp.StartDate, &sp.EndDate, &sp.Status, &sp.CapacityPoints,
		&sp.StartedAtMs, &sp.ClosedAtMs, &sp.CreatedBy, &sp.CreatedAtMs, &sp.UpdatedAtMs,
	)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "SPRINT_NOT_FOUND", "迭代不存在")
	}
	if err != nil {
		return nil, err
	}
	return &sp, nil
}

// ============================================================================
// Sprint Lifecycle (CRUD + Start + Close)
// ============================================================================

// ListSprints returns all sprints in a project ordered by active -> planning -> closed, enriched with stats.
func (s *Service) ListSprints(ctx context.Context, rc reqctx.RequestContext, projectID string) ([]SprintDTO, error) {
	if _, err := s.loadProjectWorkspace(ctx, s.db, rc.TenantID, projectID); err != nil {
		return nil, err
	}
	return s.listSprintsWithStats(ctx, s.db, rc.TenantID, projectID)
}

func (s *Service) listSprintsWithStats(ctx context.Context, q db.Tx, tenantID, projectID string) ([]SprintDTO, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, workspace_id, project_id, name, goal, start_date, end_date, status,
		       capacity_points, started_at_ms, closed_at_ms, created_by, created_at_ms, updated_at_ms
		FROM phg_sprints
		WHERE tenant_id = ? AND project_id = ?
		ORDER BY
		    CASE status WHEN 'active' THEN 0 WHEN 'planning' THEN 1 ELSE 2 END ASC,
		    CASE WHEN status = 'closed' THEN -closed_at_ms ELSE 0 END ASC,
		    start_date ASC,
		    created_at_ms ASC`,
		tenantID, projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sprints := make([]SprintDTO, 0)
	for rows.Next() {
		var sp SprintDTO
		if err := rows.Scan(
			&sp.ID, &sp.WorkspaceID, &sp.ProjectID, &sp.Name, &sp.Goal,
			&sp.StartDate, &sp.EndDate, &sp.Status, &sp.CapacityPoints,
			&sp.StartedAtMs, &sp.ClosedAtMs, &sp.CreatedBy, &sp.CreatedAtMs, &sp.UpdatedAtMs,
		); err != nil {
			return nil, err
		}
		sprints = append(sprints, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()
	if len(sprints) == 0 {
		return sprints, nil
	}

	// Load live stats for open sprints in one aggregate query.
	liveMap, err := s.loadAllOpenSprintStats(ctx, q, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	// Load final snapshot stats for closed sprints.
	snapMap, err := s.loadLatestSnapshotStatsBySprint(ctx, q, tenantID, projectID)
	if err != nil {
		return nil, err
	}

	for i := range sprints {
		sp := &sprints[i]
		if sp.Status == StatusClosed {
			if st, ok := snapMap[sp.ID]; ok {
				applySprintStats(sp, st)
			} else if st, ok := liveMap[sp.ID]; ok {
				applySprintStats(sp, st)
			}
		} else if st, ok := liveMap[sp.ID]; ok {
			applySprintStats(sp, st)
		}
	}
	return sprints, nil
}

func applySprintStats(sp *SprintDTO, st sprintStats) {
	sp.TotalPoints = st.TotalPoints
	sp.CompletedPoints = st.CompletedPoints
	sp.RemainingPoints = st.RemainingPoints
	sp.TotalTasks = st.TotalTasks
	sp.CompletedTasks = st.CompletedTasks
	sp.RemainingTasks = st.RemainingTasks
}

func (s *Service) loadAllOpenSprintStats(ctx context.Context, q db.Tx, tenantID, projectID string) (map[string]sprintStats, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT si.sprint_id,
		       COALESCE(SUM(CASE WHEN t.status <> 'cancelled' THEN si.story_points ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN t.status = 'done' THEN si.story_points ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN t.status <> 'cancelled' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN t.status = 'done' THEN 1 ELSE 0 END), 0)
		FROM phg_sprint_items si
		JOIN phg_tasks t ON t.id = si.task_id AND t.tenant_id = si.tenant_id AND t.project_id = si.project_id
		WHERE si.tenant_id = ? AND si.project_id = ? AND si.sprint_id <> '' AND si.removed_at_ms = 0
		GROUP BY si.sprint_id`,
		tenantID, projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]sprintStats)
	for rows.Next() {
		var sid string
		var st sprintStats
		if err := rows.Scan(&sid, &st.TotalPoints, &st.CompletedPoints, &st.TotalTasks, &st.CompletedTasks); err != nil {
			return nil, err
		}
		st.RemainingPoints = max(0, st.TotalPoints-st.CompletedPoints)
		st.RemainingTasks = max(0, st.TotalTasks-st.CompletedTasks)
		out[sid] = st
	}
	return out, rows.Err()
}

func (s *Service) computeLiveSprintStats(ctx context.Context, q db.Tx, tenantID, projectID, sprintID string) (sprintStats, error) {
	var st sprintStats
	err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN t.status <> 'cancelled' THEN si.story_points ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN t.status = 'done' THEN si.story_points ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN t.status <> 'cancelled' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN t.status = 'done' THEN 1 ELSE 0 END), 0)
		FROM phg_sprint_items si
		JOIN phg_tasks t ON t.id = si.task_id AND t.tenant_id = si.tenant_id AND t.project_id = si.project_id
		WHERE si.tenant_id = ? AND si.project_id = ? AND si.sprint_id = ? AND si.removed_at_ms = 0`,
		tenantID, projectID, sprintID,
	).Scan(&st.TotalPoints, &st.CompletedPoints, &st.TotalTasks, &st.CompletedTasks)
	if err != nil {
		return sprintStats{}, err
	}
	st.RemainingPoints = max(0, st.TotalPoints-st.CompletedPoints)
	st.RemainingTasks = max(0, st.TotalTasks-st.CompletedTasks)
	return st, nil
}

func (s *Service) loadLatestSnapshotStatsBySprint(ctx context.Context, q db.Tx, tenantID, projectID string) (map[string]sprintStats, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT sprint_id, snapshot_date, total_points, completed_points, remaining_points,
		       total_tasks, completed_tasks, remaining_tasks
		FROM phg_sprint_snapshots
		WHERE tenant_id = ? AND project_id = ?
		ORDER BY sprint_id ASC, snapshot_date ASC`,
		tenantID, projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]sprintStats)
	for rows.Next() {
		var sid, snapDate string
		var st sprintStats
		if err := rows.Scan(&sid, &snapDate, &st.TotalPoints, &st.CompletedPoints, &st.RemainingPoints,
			&st.TotalTasks, &st.CompletedTasks, &st.RemainingTasks); err != nil {
			return nil, err
		}
		// Ordered ascending by snapshot_date, so the final row per sprint wins.
		out[sid] = st
	}
	return out, rows.Err()
}

// CreateSprint creates a sprint in planning status.
func (s *Service) CreateSprint(ctx context.Context, rc reqctx.RequestContext, projectID string, cmd CreateSprintCmd) (*SprintDTO, error) {
	name, err := validateSprintName(cmd.Name)
	if err != nil {
		return nil, err
	}
	goal, err := validateSprintGoal(cmd.Goal)
	if err != nil {
		return nil, err
	}
	startDate, endDate, err := validateDateRange(cmd.StartDate, cmd.EndDate)
	if err != nil {
		return nil, err
	}
	if err := validateCapacity(cmd.CapacityPoints); err != nil {
		return nil, err
	}

	var created SprintDTO
	err = s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		wsID, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true)
		if err != nil {
			return err
		}
		now := s.nowMs()
		id := newID(prefixSprint)
		if _, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_sprints (
				id, tenant_id, workspace_id, project_id, name, goal,
				start_date, end_date, status, capacity_points,
				started_at_ms, closed_at_ms, created_by, created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, ?)`,
			id, rc.TenantID, wsID, projectID, name, goal,
			startDate, endDate, StatusPlanning, cmd.CapacityPoints,
			rc.ActorID, now, now,
		); err != nil {
			return err
		}
		created = SprintDTO{
			ID:             id,
			WorkspaceID:    wsID,
			ProjectID:      projectID,
			Name:           name,
			Goal:           goal,
			StartDate:      startDate,
			EndDate:        endDate,
			Status:         StatusPlanning,
			CapacityPoints: cmd.CapacityPoints,
			CreatedBy:      rc.ActorID,
			CreatedAtMs:    now,
			UpdatedAtMs:    now,
		}
		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			KeyID:         rc.KeyID,
			Action:        "agile.sprint.create",
			RiskLevel:     "L1",
			TargetType:    events.TargetSprint,
			TargetID:      id,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":      projectID,
				"name":           name,
				"startDate":      startDate,
				"endDate":        endDate,
				"capacityPoints": cmd.CapacityPoints,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// UpdateSprint updates a planning or active sprint's metadata.
func (s *Service) UpdateSprint(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID string, cmd UpdateSprintCmd) (*SprintDTO, error) {
	var updated SprintDTO
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		sp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, sprintID)
		if err != nil {
			return err
		}
		if sp.Status == StatusClosed {
			return errs.New(CodeConflict, http.StatusConflict, "SPRINT_CLOSED_IMMUTABLE", "已结束的迭代不支持修改")
		}
		if cmd.Name != nil {
			v, err := validateSprintName(*cmd.Name)
			if err != nil {
				return err
			}
			sp.Name = v
		}
		if cmd.Goal != nil {
			v, err := validateSprintGoal(*cmd.Goal)
			if err != nil {
				return err
			}
			sp.Goal = v
		}
		if cmd.StartDate != nil {
			sp.StartDate = strings.TrimSpace(*cmd.StartDate)
		}
		if cmd.EndDate != nil {
			sp.EndDate = strings.TrimSpace(*cmd.EndDate)
		}
		if cmd.StartDate != nil || cmd.EndDate != nil {
			sd, ed, err := validateDateRange(sp.StartDate, sp.EndDate)
			if err != nil {
				return err
			}
			sp.StartDate = sd
			sp.EndDate = ed
		}
		if cmd.CapacityPoints != nil {
			if err := validateCapacity(*cmd.CapacityPoints); err != nil {
				return err
			}
			sp.CapacityPoints = *cmd.CapacityPoints
		}

		now := s.nowMs()
		sp.UpdatedAtMs = now
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_sprints
			SET name = ?, goal = ?, start_date = ?, end_date = ?, capacity_points = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			sp.Name, sp.Goal, sp.StartDate, sp.EndDate, sp.CapacityPoints, now,
			rc.TenantID, projectID, sp.ID,
		); err != nil {
			return err
		}
		st, err := s.computeLiveSprintStats(txCtx, tx, rc.TenantID, projectID, sp.ID)
		if err != nil {
			return err
		}
		applySprintStats(sp, st)
		updated = *sp

		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			KeyID:         rc.KeyID,
			Action:        "agile.sprint.update",
			RiskLevel:     "L1",
			TargetType:    events.TargetSprint,
			TargetID:      sp.ID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":      projectID,
				"name":           sp.Name,
				"startDate":      sp.StartDate,
				"endDate":        sp.EndDate,
				"capacityPoints": sp.CapacityPoints,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// DeleteSprint deletes a sprint only if it is in planning status, preserving task story points/bug metadata in backlog.
func (s *Service) DeleteSprint(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID string) error {
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		sp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, sprintID)
		if err != nil {
			return err
		}
		if sp.Status != StatusPlanning {
			return errs.New(CodeConflict, http.StatusConflict, "ONLY_PLANNING_SPRINT_DELETABLE", "仅规划中的迭代支持删除")
		}
		now := s.nowMs()

		// Copy each item's story points / bug metadata, empty values included, into its backlog row (sprint_id = '')
		// before deletion, so the backlog copy is never staler than the sprint row.
		rows, err := tx.QueryContext(txCtx, `
			SELECT task_id, story_points, bug_severity, bug_repro_steps, bug_found_version
			FROM phg_sprint_items
			WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND removed_at_ms = 0`,
			rc.TenantID, projectID, sp.ID,
		)
		if err != nil {
			return err
		}
		type itemCarry struct {
			taskID string
			meta   itemMeta
		}
		var carry []itemCarry
		for rows.Next() {
			var c itemCarry
			if err := rows.Scan(&c.taskID, &c.meta.StoryPoints, &c.meta.BugSeverity, &c.meta.BugReproSteps, &c.meta.BugFoundVersion); err != nil {
				_ = rows.Close()
				return err
			}
			carry = append(carry, c)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, c := range carry {
			if err := s.upsertSprintItemRow(txCtx, tx, rc.TenantID, projectID, "", c.taskID, c.meta, now); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(txCtx, `
			DELETE FROM phg_sprint_items
			WHERE tenant_id = ? AND project_id = ? AND sprint_id = ?`,
			rc.TenantID, projectID, sp.ID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			DELETE FROM phg_sprints
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, projectID, sp.ID,
		); err != nil {
			return err
		}

		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			KeyID:         rc.KeyID,
			Action:        "agile.sprint.delete",
			RiskLevel:     "L2",
			TargetType:    events.TargetSprint,
			TargetID:      sp.ID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId": projectID,
				"name":      sp.Name,
			},
			CreatedAtMs: now,
		})
		return err
	})
}

// StartSprint activates a planning sprint (enforcing <= 1 active sprint per project), captures day-0 snapshot,
// and publishes sprint.started after commit.
func (s *Service) StartSprint(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID string) (*SprintDTO, error) {
	var started SprintDTO
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.lockProjectInTx(txCtx, tx, rc.TenantID, projectID); err != nil {
			return err
		}
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		sp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, sprintID)
		if err != nil {
			return err
		}
		if sp.Status != StatusPlanning {
			return errs.New(CodeConflict, http.StatusConflict, "SPRINT_NOT_PLANNING", "仅规划中的迭代可以启动")
		}
		var activeID, activeName string
		err = tx.QueryRowContext(txCtx, `
			SELECT id, name FROM phg_sprints
			WHERE tenant_id = ? AND project_id = ? AND status = ?
			LIMIT 1`,
			rc.TenantID, projectID, StatusActive,
		).Scan(&activeID, &activeName)
		if err == nil {
			return errs.New(CodeConflict, http.StatusConflict, "ACTIVE_SPRINT_EXISTS", "当前项目已有进行中的迭代，请先结束后再启动新迭代").
				WithDetail("activeSprintId", activeID).
				WithDetail("activeSprintName", activeName)
		}
		if !errors.Is(err, db.ErrNoRows) {
			return err
		}

		now := s.nowMs()
		sp.Status = StatusActive
		sp.StartedAtMs = now
		sp.UpdatedAtMs = now
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_sprints
			SET status = ?, started_at_ms = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			StatusActive, now, now, rc.TenantID, projectID, sp.ID,
		); err != nil {
			return err
		}

		st, err := s.computeLiveSprintStats(txCtx, tx, rc.TenantID, projectID, sp.ID)
		if err != nil {
			return err
		}
		applySprintStats(sp, st)

		// Capture initial day-0 snapshot immediately (prefer today; if sprint starts in future, also anchor on today).
		snapDate := currentDateCST(now)
		if err := s.upsertSnapshotRow(txCtx, tx, rc.TenantID, projectID, sp.ID, snapDate, st, now); err != nil {
			return err
		}
		started = *sp

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			KeyID:         rc.KeyID,
			Action:        "agile.sprint.start",
			RiskLevel:     "L2",
			TargetType:    events.TargetSprint,
			TargetID:      sp.ID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":   projectID,
				"name":        sp.Name,
				"totalPoints": st.TotalPoints,
				"totalTasks":  st.TotalTasks,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.SprintStarted,
			TenantID:      rc.TenantID,
			WorkspaceID:   sp.WorkspaceID,
			ProjectID:     sp.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			TargetType:    events.TargetSprint,
			TargetID:      sp.ID,
			Payload: events.SprintPayload{
				SprintID:        sp.ID,
				Name:            sp.Name,
				Goal:            sp.Goal,
				StartDate:       sp.StartDate,
				EndDate:         sp.EndDate,
				Status:          sp.Status,
				CapacityPoints:  sp.CapacityPoints,
				TotalPoints:     st.TotalPoints,
				CompletedPoints: st.CompletedPoints,
				RemainingPoints: st.RemainingPoints,
				TotalTasks:      st.TotalTasks,
				CompletedTasks:  st.CompletedTasks,
				RemainingTasks:  st.RemainingTasks,
			},
			AtMs: now,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &started, nil
}

// CloseSprint closes an active sprint, captures its final snapshot before rolling over unfinished items,
// moves non-done non-cancelled items to backlog or a planning nextSprintId, and publishes sprint.closed.
func (s *Service) CloseSprint(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID string, cmd CloseSprintCmd) (*CloseSprintResult, error) {
	action := strings.TrimSpace(cmd.UnfinishedAction)
	if action == "" {
		action = UnfinishedActionBacklog
	}
	if action != UnfinishedActionBacklog && action != UnfinishedActionNextSprint {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "INVALID_UNFINISHED_ACTION", "未完成项处理方式无效，仅支持 backlog 或 next_sprint")
	}
	nextSprintID := strings.TrimSpace(cmd.NextSprintID)
	if action == UnfinishedActionNextSprint {
		if nextSprintID == "" {
			return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_NEXT_SPRINT_ID", "移入下个迭代时必须指定目标迭代")
		}
		if nextSprintID == strings.TrimSpace(sprintID) {
			return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "NEXT_SPRINT_SAME_AS_CURRENT", "目标迭代不能与当前迭代相同")
		}
	} else {
		nextSprintID = ""
	}

	var result CloseSprintResult
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		sp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, sprintID)
		if err != nil {
			return err
		}
		if sp.Status != StatusActive {
			return errs.New(CodeConflict, http.StatusConflict, "SPRINT_NOT_ACTIVE", "仅进行中的迭代支持结束")
		}
		if action == UnfinishedActionNextSprint {
			nextSp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, nextSprintID)
			if err != nil {
				return errs.New(CodeInvalidInput, http.StatusBadRequest, "NEXT_SPRINT_NOT_FOUND", "目标迭代不存在或不属于当前项目")
			}
			if nextSp.Status != StatusPlanning {
				return errs.New(CodeConflict, http.StatusConflict, "NEXT_SPRINT_NOT_PLANNING", "只能将未完成工作项移入规划中的迭代")
			}
		}

		now := s.nowMs()
		snapDate := currentDateCST(now)

		// Capture final snapshot BEFORE rolling over unfinished items so committed/completed/remaining metrics stay accurate.
		finalStats, err := s.computeLiveSprintStats(txCtx, tx, rc.TenantID, projectID, sp.ID)
		if err != nil {
			return err
		}
		if err := s.upsertSnapshotRow(txCtx, tx, rc.TenantID, projectID, sp.ID, snapDate, finalStats, now); err != nil {
			return err
		}

		// Find all unfinished (non-done, non-cancelled) active items in this sprint.
		rows, err := tx.QueryContext(txCtx, `
			SELECT si.task_id, si.story_points, si.bug_severity, si.bug_repro_steps, si.bug_found_version
			FROM phg_sprint_items si
			JOIN phg_tasks t ON t.id = si.task_id AND t.tenant_id = si.tenant_id AND t.project_id = si.project_id
			WHERE si.tenant_id = ? AND si.project_id = ? AND si.sprint_id = ?
			  AND si.removed_at_ms = 0
			  AND t.status NOT IN ('done', 'cancelled')`,
			rc.TenantID, projectID, sp.ID,
		)
		if err != nil {
			return err
		}
		type unfinishedRow struct {
			taskID string
			meta   itemMeta
		}
		var unfinished []unfinishedRow
		for rows.Next() {
			var u unfinishedRow
			if err := rows.Scan(&u.taskID, &u.meta.StoryPoints, &u.meta.BugSeverity, &u.meta.BugReproSteps, &u.meta.BugFoundVersion); err != nil {
				_ = rows.Close()
				return err
			}
			unfinished = append(unfinished, u)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		movedIDs := make([]string, 0, len(unfinished))
		for _, u := range unfinished {
			movedIDs = append(movedIDs, u.taskID)
			if _, err := tx.ExecContext(txCtx, `
				UPDATE phg_sprint_items
				SET removed_at_ms = ?
				WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND task_id = ?`,
				now, rc.TenantID, projectID, sp.ID, u.taskID,
			); err != nil {
				return err
			}
			if action == UnfinishedActionNextSprint {
				if err := s.upsertSprintItemRow(txCtx, tx, rc.TenantID, projectID, nextSprintID, u.taskID, u.meta, now); err != nil {
					return err
				}
			} else {
				if err := s.upsertSprintItemRow(txCtx, tx, rc.TenantID, projectID, "", u.taskID, u.meta, now); err != nil {
					return err
				}
			}
		}

		sp.Status = StatusClosed
		sp.ClosedAtMs = now
		sp.UpdatedAtMs = now
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_sprints
			SET status = ?, closed_at_ms = ?, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			StatusClosed, now, now, rc.TenantID, projectID, sp.ID,
		); err != nil {
			return err
		}
		applySprintStats(sp, finalStats)

		if _, err := s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			KeyID:         rc.KeyID,
			Action:        "agile.sprint.close",
			RiskLevel:     "L2",
			TargetType:    events.TargetSprint,
			TargetID:      sp.ID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":        projectID,
				"name":             sp.Name,
				"unfinishedAction": action,
				"nextSprintId":     nextSprintID,
				"movedCount":       len(movedIDs),
				"completedPoints":  finalStats.CompletedPoints,
				"totalPoints":      finalStats.TotalPoints,
			},
			CreatedAtMs: now,
		}); err != nil {
			return err
		}

		s.events.Publish(txCtx, events.Event{
			Type:          events.SprintClosed,
			TenantID:      rc.TenantID,
			WorkspaceID:   sp.WorkspaceID,
			ProjectID:     sp.ProjectID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			TargetType:    events.TargetSprint,
			TargetID:      sp.ID,
			Payload: events.SprintPayload{
				SprintID:         sp.ID,
				Name:             sp.Name,
				Goal:             sp.Goal,
				StartDate:        sp.StartDate,
				EndDate:          sp.EndDate,
				Status:           sp.Status,
				CapacityPoints:   sp.CapacityPoints,
				TotalPoints:      finalStats.TotalPoints,
				CompletedPoints:  finalStats.CompletedPoints,
				RemainingPoints:  finalStats.RemainingPoints,
				TotalTasks:       finalStats.TotalTasks,
				CompletedTasks:   finalStats.CompletedTasks,
				RemainingTasks:   finalStats.RemainingTasks,
				UnfinishedAction: action,
				NextSprintID:     nextSprintID,
				MovedTaskCount:   len(movedIDs),
			},
			AtMs: now,
		})

		result = CloseSprintResult{
			Sprint:           *sp,
			UnfinishedAction: action,
			NextSprintID:     nextSprintID,
			MovedTaskIDs:     movedIDs,
			MovedCount:       len(movedIDs),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// RevertSprintToPlanning reverts an active sprint back to planning status, clearing started_at_ms
// and deleting its burndown snapshots while keeping all phg_sprint_items intact.
func (s *Service) RevertSprintToPlanning(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID string) (*SprintDTO, error) {
	var reverted SprintDTO
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.lockProjectInTx(txCtx, tx, rc.TenantID, projectID); err != nil {
			return err
		}
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		sp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, sprintID)
		if err != nil {
			return err
		}
		if sp.Status != StatusActive {
			return errs.New(CodeConflict, http.StatusConflict, "SPRINT_NOT_ACTIVE", "仅进行中的迭代支持撤回至规划中")
		}

		now := s.nowMs()
		sp.Status = StatusPlanning
		sp.StartedAtMs = 0
		sp.UpdatedAtMs = now
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_sprints
			SET status = ?, started_at_ms = 0, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			StatusPlanning, now, rc.TenantID, projectID, sp.ID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(txCtx, `
			DELETE FROM phg_sprint_snapshots
			WHERE tenant_id = ? AND project_id = ? AND sprint_id = ?`,
			rc.TenantID, projectID, sp.ID,
		); err != nil {
			return err
		}

		st, err := s.computeLiveSprintStats(txCtx, tx, rc.TenantID, projectID, sp.ID)
		if err != nil {
			return err
		}
		applySprintStats(sp, st)
		reverted = *sp

		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			KeyID:         rc.KeyID,
			Action:        "agile.sprint.revert",
			RiskLevel:     "L2",
			TargetType:    events.TargetSprint,
			TargetID:      sp.ID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":  projectID,
				"name":       sp.Name,
				"totalTasks": st.TotalTasks,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &reverted, nil
}

// ReopenSprint reopens a closed sprint back to active (enforcing <= 1 active sprint per project),
// optionally restoring unfinished items that were rolled over at close time.
func (s *Service) ReopenSprint(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID string, cmd ReopenSprintCmd) (*ReopenSprintResult, error) {
	var result ReopenSprintResult
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if err := s.lockProjectInTx(txCtx, tx, rc.TenantID, projectID); err != nil {
			return err
		}
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		sp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, sprintID)
		if err != nil {
			return err
		}
		if sp.Status != StatusClosed {
			return errs.New(CodeConflict, http.StatusConflict, "SPRINT_NOT_CLOSED", "仅已结束的迭代支持重新打开")
		}
		var activeID, activeName string
		err = tx.QueryRowContext(txCtx, `
			SELECT id, name FROM phg_sprints
			WHERE tenant_id = ? AND project_id = ? AND status = ? AND id <> ?
			LIMIT 1`,
			rc.TenantID, projectID, StatusActive, sp.ID,
		).Scan(&activeID, &activeName)
		if err == nil {
			return errs.New(CodeConflict, http.StatusConflict, "ACTIVE_SPRINT_EXISTS", "当前项目已有进行中的迭代，请先结束后再重开历史迭代").
				WithDetail("activeSprintId", activeID).
				WithDetail("activeSprintName", activeName)
		}
		if !errors.Is(err, db.ErrNoRows) {
			return err
		}

		oldClosedAt := sp.ClosedAtMs
		now := s.nowMs()
		sp.Status = StatusActive
		sp.ClosedAtMs = 0
		sp.UpdatedAtMs = now
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_sprints
			SET status = ?, closed_at_ms = 0, updated_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			StatusActive, now, rc.TenantID, projectID, sp.ID,
		); err != nil {
			return err
		}

		restoredCount := 0
		if cmd.RestoreRollover && oldClosedAt > 0 {
			rows, err := tx.QueryContext(txCtx, `
				SELECT si.task_id
				FROM phg_sprint_items si
				JOIN phg_tasks t ON t.id = si.task_id AND t.tenant_id = si.tenant_id AND t.project_id = si.project_id
				WHERE si.tenant_id = ? AND si.project_id = ? AND si.sprint_id = ? AND si.removed_at_ms = ?`,
				rc.TenantID, projectID, sp.ID, oldClosedAt,
			)
			if err != nil {
				return err
			}
			var candidates []string
			for rows.Next() {
				var tid string
				if err := rows.Scan(&tid); err != nil {
					_ = rows.Close()
					return err
				}
				candidates = append(candidates, tid)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				return err
			}

			for _, tid := range candidates {
				var lockedCnt int
				if err := tx.QueryRowContext(txCtx, `
					SELECT COUNT(1)
					FROM phg_sprint_items si
					JOIN phg_sprints sp2 ON sp2.id = si.sprint_id AND sp2.tenant_id = si.tenant_id AND sp2.project_id = si.project_id
					WHERE si.tenant_id = ? AND si.project_id = ? AND si.task_id = ?
					  AND si.sprint_id <> '' AND si.sprint_id <> ? AND si.removed_at_ms = 0
					  AND sp2.status IN ('active', 'closed')`,
					rc.TenantID, projectID, tid, sp.ID,
				).Scan(&lockedCnt); err != nil {
					return err
				}
				if lockedCnt > 0 {
					continue
				}
				// Soft-remove from any planning sprint it was rolled over into.
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_sprint_items
					SET removed_at_ms = ?
					WHERE tenant_id = ? AND project_id = ? AND task_id = ?
					  AND sprint_id <> '' AND sprint_id <> ? AND removed_at_ms = 0
					  AND sprint_id IN (
					      SELECT id FROM phg_sprints
					      WHERE tenant_id = ? AND project_id = ? AND status = 'planning'
					  )`,
					now, rc.TenantID, projectID, tid, sp.ID, rc.TenantID, projectID,
				); err != nil {
					return err
				}
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_sprint_items
					SET removed_at_ms = 0
					WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND task_id = ?`,
					rc.TenantID, projectID, sp.ID, tid,
				); err != nil {
					return err
				}
				restoredCount++
			}
		}

		st, err := s.computeLiveSprintStats(txCtx, tx, rc.TenantID, projectID, sp.ID)
		if err != nil {
			return err
		}
		applySprintStats(sp, st)
		result = ReopenSprintResult{
			Sprint:        *sp,
			RestoredCount: restoredCount,
		}

		_, err = s.audit.AppendInTx(txCtx, tx, ext.AuditEntry{
			TenantID:      rc.TenantID,
			ActorID:       rc.ActorID,
			PrincipalType: string(rc.PrincipalType),
			KeyID:         rc.KeyID,
			Action:        "agile.sprint.reopen",
			RiskLevel:     "L2",
			TargetType:    events.TargetSprint,
			TargetID:      sp.ID,
			RequestID:     rc.RequestID,
			ClientIP:      rc.ClientIP,
			Payload: map[string]any{
				"projectId":       projectID,
				"name":            sp.Name,
				"restoreRollover": cmd.RestoreRollover,
				"restoredCount":   restoredCount,
			},
			CreatedAtMs: now,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// ============================================================================
// Sprint Board, Backlog Pool & Sprint Items
// ============================================================================

// GetSprintBoard returns all project sprints, items grouped by sprint (for planning + selected board),
// and the project's backlog pool (leaf tasks not currently in any active/planning sprint).
func (s *Service) GetSprintBoard(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID string) (*SprintBoardDTO, error) {
	if _, err := s.loadProjectWorkspace(ctx, s.db, rc.TenantID, projectID); err != nil {
		return nil, err
	}
	sprints, err := s.listSprintsWithStats(ctx, s.db, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}

	reqSprintID := strings.TrimSpace(sprintID)
	activeSprintID := ""
	selectedSprintID := ""
	sprintByID := make(map[string]SprintDTO, len(sprints))
	for _, sp := range sprints {
		sprintByID[sp.ID] = sp
		if sp.Status == StatusActive && activeSprintID == "" {
			activeSprintID = sp.ID
		}
	}
	if reqSprintID != "" {
		if _, ok := sprintByID[reqSprintID]; !ok {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "SPRINT_NOT_FOUND", "指定的迭代不存在")
		}
		selectedSprintID = reqSprintID
	} else if activeSprintID != "" {
		selectedSprintID = activeSprintID
	} else if len(sprints) > 0 {
		selectedSprintID = sprints[0].ID
	}

	// Collect items for all active & planning sprints, plus selectedSprintID if it is closed.
	sprintItems := make(map[string][]SprintItemDTO)
	for _, sp := range sprints {
		if sp.Status != StatusClosed || sp.ID == selectedSprintID {
			sprintItems[sp.ID] = make([]SprintItemDTO, 0)
		}
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT si.sprint_id, si.task_id, t.title, t.status, t.priority, t.item_type,
		       COALESCE(t.assignee_id, ''), COALESCE(u.display_name, ''), COALESCE(u.avatar_color, ''),
		       t.progress_pct, t.start_slot, t.end_slot,
		       si.story_points, si.bug_severity, si.bug_repro_steps, si.bug_found_version, si.added_at_ms
		FROM phg_sprint_items si
		JOIN phg_sprints sp ON sp.id = si.sprint_id AND sp.tenant_id = si.tenant_id AND sp.project_id = si.project_id
		JOIN phg_tasks t ON t.id = si.task_id AND t.tenant_id = si.tenant_id AND t.project_id = si.project_id
		LEFT JOIN phg_users u ON u.id = t.assignee_id AND u.tenant_id = t.tenant_id
		WHERE si.tenant_id = ? AND si.project_id = ? AND si.removed_at_ms = 0
		  AND (sp.status IN ('planning', 'active') OR sp.id = ?)
		ORDER BY t.sort_key COLLATE "C" ASC, si.added_at_ms ASC`,
		rc.TenantID, projectID, selectedSprintID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var it SprintItemDTO
		if err := rows.Scan(
			&it.SprintID, &it.TaskID, &it.Title, &it.Status, &it.Priority, &it.ItemType,
			&it.AssigneeID, &it.AssigneeName, &it.AssigneeColor,
			&it.ProgressPct, &it.StartSlot, &it.EndSlot,
			&it.StoryPoints, &it.BugSeverity, &it.BugReproSteps, &it.BugFoundVersion, &it.AddedAtMs,
		); err != nil {
			return nil, err
		}
		sprintItems[it.SprintID] = append(sprintItems[it.SprintID], it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()

	selectedItems := make([]SprintItemDTO, 0)
	if selectedSprintID != "" {
		if items, ok := sprintItems[selectedSprintID]; ok {
			selectedItems = items
		}
	}

	// Backlog pool: leaf tasks (non-summary, non-cancelled) not currently active in any planning/active sprint,
	// and not already delivered ('done') in a closed sprint.
	bRows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.title, t.status, t.priority, t.item_type,
		       COALESCE(t.assignee_id, ''), COALESCE(u.display_name, ''), COALESCE(u.avatar_color, ''),
		       t.progress_pct, t.start_slot, t.end_slot,
		       COALESCE(bm.story_points, 0), COALESCE(bm.bug_severity, ''),
		       COALESCE(bm.bug_repro_steps, ''), COALESCE(bm.bug_found_version, '')
		FROM phg_tasks t
		LEFT JOIN phg_users u ON u.id = t.assignee_id AND u.tenant_id = t.tenant_id
		LEFT JOIN phg_sprint_items bm
		       ON bm.tenant_id = t.tenant_id AND bm.project_id = t.project_id
		      AND bm.task_id = t.id AND bm.sprint_id = ''
		WHERE t.tenant_id = ? AND t.project_id = ?
		  AND t.is_summary = 0 AND t.status <> 'cancelled'
		  AND NOT EXISTS (
		      SELECT 1 FROM phg_sprint_items si
		      JOIN phg_sprints sp ON sp.id = si.sprint_id AND sp.tenant_id = si.tenant_id AND sp.project_id = si.project_id
		      WHERE si.tenant_id = t.tenant_id AND si.project_id = t.project_id
		        AND si.task_id = t.id AND si.removed_at_ms = 0
		        AND (sp.status IN ('planning', 'active') OR (sp.status = 'closed' AND t.status = 'done'))
		  )
		ORDER BY t.sort_key COLLATE "C" ASC`,
		rc.TenantID, projectID,
	)
	if err != nil {
		return nil, err
	}
	defer bRows.Close()

	backlog := make([]SprintItemDTO, 0)
	for bRows.Next() {
		var it SprintItemDTO
		if err := bRows.Scan(
			&it.TaskID, &it.Title, &it.Status, &it.Priority, &it.ItemType,
			&it.AssigneeID, &it.AssigneeName, &it.AssigneeColor,
			&it.ProgressPct, &it.StartSlot, &it.EndSlot,
			&it.StoryPoints, &it.BugSeverity, &it.BugReproSteps, &it.BugFoundVersion,
		); err != nil {
			return nil, err
		}
		backlog = append(backlog, it)
	}
	if err := bRows.Err(); err != nil {
		return nil, err
	}

	return &SprintBoardDTO{
		ProjectID:        projectID,
		SelectedSprintID: selectedSprintID,
		ActiveSprintID:   activeSprintID,
		Sprints:          sprints,
		SprintItems:      sprintItems,
		SelectedItems:    selectedItems,
		Backlog:          backlog,
	}, nil
}

// AddSprintItem adds or updates a leaf task inside a planning/active sprint. If the task currently sits in
// another open sprint, it is cleanly moved out of the previous sprint into sprintID.
func (s *Service) AddSprintItem(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID, taskID string, cmd UpsertSprintItemCmd) (*SprintItemDTO, error) {
	var out SprintItemDTO
	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		sp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, sprintID)
		if err != nil {
			return err
		}
		if sp.Status == StatusClosed {
			return errs.New(CodeConflict, http.StatusConflict, "SPRINT_CLOSED_IMMUTABLE", "已结束的迭代不能调整工作项")
		}
		tid := strings.TrimSpace(taskID)
		if tid == "" {
			return errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_TASK_ID", "缺少任务标识")
		}
		isSummary, err := s.verifyTaskInProject(txCtx, tx, rc.TenantID, projectID, tid)
		if err != nil {
			return err
		}
		if isSummary {
			return errs.New(CodeInvalidInput, http.StatusBadRequest, "SUMMARY_TASK_NOT_ALLOWED", "汇总任务不能加入迭代，请添加具体工作项或子任务")
		}

		// Start from existing metadata so callers updating only sprint assignment or only storyPoints preserve other fields.
		meta, err := s.loadLatestTaskMeta(txCtx, tx, rc.TenantID, projectID, tid)
		if err != nil {
			return err
		}
		if err := applyMetaPatch(&meta, cmd.StoryPoints, cmd.BugSeverity, cmd.BugReproSteps, cmd.BugFoundVersion); err != nil {
			return err
		}

		now := s.nowMs()
		// Cleanly move out of any other open sprint so a task belongs to at most one planning/active sprint.
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_sprint_items
			SET removed_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND task_id = ?
			  AND sprint_id <> '' AND sprint_id <> ? AND removed_at_ms = 0
			  AND sprint_id IN (
			      SELECT id FROM phg_sprints
			      WHERE tenant_id = ? AND project_id = ? AND status IN ('planning', 'active')
			  )`,
			now, rc.TenantID, projectID, tid, sp.ID, rc.TenantID, projectID,
		); err != nil {
			return err
		}

		if err := s.upsertSprintItemRow(txCtx, tx, rc.TenantID, projectID, sp.ID, tid, meta, now); err != nil {
			return err
		}
		// Always refresh the backlog mirror row, even to empty values: a stale copy would bring a cleared
		// estimate or bug field back once the task leaves the sprint (loadLatestTaskMeta falls back to it).
		if err := s.upsertSprintItemRow(txCtx, tx, rc.TenantID, projectID, "", tid, meta, now); err != nil {
			return err
		}

		item, err := s.loadSprintItemDTO(txCtx, tx, rc.TenantID, projectID, sp.ID, tid)
		if err != nil {
			return err
		}
		out = *item
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// RemoveSprintItem removes a task from a planning/active sprint back to the backlog pool.
func (s *Service) RemoveSprintItem(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID, taskID string) error {
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		sp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, sprintID)
		if err != nil {
			return err
		}
		if sp.Status == StatusClosed {
			return errs.New(CodeConflict, http.StatusConflict, "SPRINT_CLOSED_IMMUTABLE", "已结束的迭代不能移除工作项")
		}
		tid := strings.TrimSpace(taskID)
		if tid == "" {
			return errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_TASK_ID", "缺少任务标识")
		}

		var meta itemMeta
		err = tx.QueryRowContext(txCtx, `
			SELECT story_points, bug_severity, bug_repro_steps, bug_found_version
			FROM phg_sprint_items
			WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND task_id = ? AND removed_at_ms = 0`,
			rc.TenantID, projectID, sp.ID, tid,
		).Scan(&meta.StoryPoints, &meta.BugSeverity, &meta.BugReproSteps, &meta.BugFoundVersion)
		if errors.Is(err, db.ErrNoRows) {
			return errs.New(CodeNotFound, http.StatusNotFound, "SPRINT_ITEM_NOT_FOUND", "该工作项不在当前迭代中")
		}
		if err != nil {
			return err
		}

		now := s.nowMs()
		if _, err := tx.ExecContext(txCtx, `
			UPDATE phg_sprint_items
			SET removed_at_ms = ?
			WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND task_id = ?`,
			now, rc.TenantID, projectID, sp.ID, tid,
		); err != nil {
			return err
		}
		if err := s.upsertSprintItemRow(txCtx, tx, rc.TenantID, projectID, "", tid, meta, now); err != nil {
			return err
		}
		return nil
	})
}

// GetTaskAgileMeta returns a task's sprint assignment, story points, bug metadata, and available sprints.
func (s *Service) GetTaskAgileMeta(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string) (*TaskAgileMetaDTO, error) {
	if _, err := s.loadProjectWorkspace(ctx, s.db, rc.TenantID, projectID); err != nil {
		return nil, err
	}
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_TASK_ID", "缺少任务标识")
	}
	var itemType, taskStatus string
	var isSummaryInt int
	err := s.db.QueryRowContext(ctx, `
		SELECT item_type, is_summary, status
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		rc.TenantID, projectID, tid,
	).Scan(&itemType, &isSummaryInt, &taskStatus)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
	}
	if err != nil {
		return nil, err
	}

	dto := &TaskAgileMetaDTO{
		ProjectID:         projectID,
		TaskID:            tid,
		ItemType:          itemType,
		IsSummary:         isSummaryInt == 1,
		CanReassignSprint: true,
		AvailableSprints:  make([]SprintDTO, 0),
	}

	// Prefer active/planning sprint membership; otherwise check delivered closed sprint, then backlog meta.
	var spID, spName, spStatus string
	var meta itemMeta
	err = s.db.QueryRowContext(ctx, `
		SELECT sp.id, sp.name, sp.status,
		       si.story_points, si.bug_severity, si.bug_repro_steps, si.bug_found_version
		FROM phg_sprint_items si
		JOIN phg_sprints sp ON sp.id = si.sprint_id AND sp.tenant_id = si.tenant_id AND sp.project_id = si.project_id
		WHERE si.tenant_id = ? AND si.project_id = ? AND si.task_id = ? AND si.removed_at_ms = 0
		ORDER BY CASE sp.status WHEN 'active' THEN 0 WHEN 'planning' THEN 1 ELSE 2 END ASC,
		         si.added_at_ms DESC
		LIMIT 1`,
		rc.TenantID, projectID, tid,
	).Scan(&spID, &spName, &spStatus, &meta.StoryPoints, &meta.BugSeverity, &meta.BugReproSteps, &meta.BugFoundVersion)
	if err == nil {
		dto.SprintID = spID
		dto.SprintName = spName
		dto.SprintStatus = spStatus
		dto.CanReassignSprint = spStatus != StatusClosed || taskStatus != "done"
		dto.StoryPoints = meta.StoryPoints
		dto.BugSeverity = meta.BugSeverity
		dto.BugReproSteps = meta.BugReproSteps
		dto.BugFoundVersion = meta.BugFoundVersion
	} else if errors.Is(err, db.ErrNoRows) {
		m, mErr := s.loadLatestTaskMeta(ctx, s.db, rc.TenantID, projectID, tid)
		if mErr != nil {
			return nil, mErr
		}
		dto.StoryPoints = m.StoryPoints
		dto.BugSeverity = m.BugSeverity
		dto.BugReproSteps = m.BugReproSteps
		dto.BugFoundVersion = m.BugFoundVersion
	} else {
		return nil, err
	}

	allSprints, err := s.listSprintsWithStats(ctx, s.db, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	for _, sp := range allSprints {
		if sp.Status != StatusClosed || sp.ID == dto.SprintID {
			dto.AvailableSprints = append(dto.AvailableSprints, sp)
		}
	}
	return dto, nil
}

// UpdateTaskAgileMeta updates a task's sprint assignment, story points, and/or bug fields from Task Detail.
func (s *Service) UpdateTaskAgileMeta(ctx context.Context, rc reqctx.RequestContext, projectID, taskID string, cmd UpdateTaskAgileMetaCmd) (*TaskAgileMetaDTO, error) {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return nil, errs.New(CodeInvalidInput, http.StatusBadRequest, "MISSING_TASK_ID", "缺少任务标识")
	}

	err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		if _, err := s.authorizeProject(txCtx, tx, rc.TenantID, projectID, true); err != nil {
			return err
		}
		isSummary, taskStatus, err := s.verifyTaskInProjectWithStatus(txCtx, tx, rc.TenantID, projectID, tid)
		if err != nil {
			return err
		}
		meta, err := s.loadLatestTaskMeta(txCtx, tx, rc.TenantID, projectID, tid)
		if err != nil {
			return err
		}
		if err := applyMetaPatch(&meta, cmd.StoryPoints, cmd.BugSeverity, cmd.BugReproSteps, cmd.BugFoundVersion); err != nil {
			return err
		}

		now := s.nowMs()

		// Find current active sprint membership across all sprint statuses (matching GetTaskAgileMeta precedence).
		var currentSprintID, currentSprintStatus string
		err = tx.QueryRowContext(txCtx, `
			SELECT si.sprint_id, sp.status
			FROM phg_sprint_items si
			JOIN phg_sprints sp ON sp.id = si.sprint_id AND sp.tenant_id = si.tenant_id AND sp.project_id = si.project_id
			WHERE si.tenant_id = ? AND si.project_id = ? AND si.task_id = ?
			  AND si.removed_at_ms = 0
			ORDER BY CASE sp.status WHEN 'active' THEN 0 WHEN 'planning' THEN 1 ELSE 2 END ASC,
			         si.added_at_ms DESC
			LIMIT 1`,
			rc.TenantID, projectID, tid,
		).Scan(&currentSprintID, &currentSprintStatus)
		if err != nil && !errors.Is(err, db.ErrNoRows) {
			return err
		}

		targetSprintID := currentSprintID
		if cmd.SprintID != nil {
			targetSprintID = strings.TrimSpace(*cmd.SprintID)
		}
		changingSprint := targetSprintID != currentSprintID
		if changingSprint {
			// Moving a done task out of a closed sprint is forbidden; reopened (non-done) tasks may be reassigned.
			if currentSprintStatus == StatusClosed && taskStatus == "done" {
				return errs.New(CodeConflict, http.StatusConflict, "SPRINT_CLOSED_IMMUTABLE", "已结束迭代中的已完成任务不可更改所属迭代，请先重开任务后再调整")
			}
			if targetSprintID != "" {
				if isSummary {
					return errs.New(CodeInvalidInput, http.StatusBadRequest, "SUMMARY_TASK_NOT_ALLOWED", "汇总任务不能分配到迭代")
				}
				targetSp, err := s.loadSprintRow(txCtx, tx, rc.TenantID, projectID, targetSprintID)
				if err != nil {
					return err
				}
				if targetSp.Status == StatusClosed {
					return errs.New(CodeConflict, http.StatusConflict, "SPRINT_CLOSED_IMMUTABLE", "不能将工作项分配到已结束的迭代")
				}
			}
			// Soft-remove from previous sprint (open sprint, or closed sprint for a reopened task).
			if currentSprintID != "" {
				if _, err := tx.ExecContext(txCtx, `
					UPDATE phg_sprint_items
					SET removed_at_ms = ?
					WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND task_id = ?`,
					now, rc.TenantID, projectID, currentSprintID, tid,
				); err != nil {
					return err
				}
			}
		}

		if targetSprintID != "" {
			if err := s.upsertSprintItemRow(txCtx, tx, rc.TenantID, projectID, targetSprintID, tid, meta, now); err != nil {
				return err
			}
		}
		// Always persist task-level backlog mirror row so clearing sprint assignment retains story points & bug fields.
		if err := s.upsertSprintItemRow(txCtx, tx, rc.TenantID, projectID, "", tid, meta, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetTaskAgileMeta(ctx, rc, projectID, tid)
}

func (s *Service) verifyTaskInProject(ctx context.Context, q db.Tx, tenantID, projectID, taskID string) (bool, error) {
	isSummary, _, err := s.verifyTaskInProjectWithStatus(ctx, q, tenantID, projectID, taskID)
	return isSummary, err
}

func (s *Service) verifyTaskInProjectWithStatus(ctx context.Context, q db.Tx, tenantID, projectID, taskID string) (bool, string, error) {
	var isSummaryInt int
	var status string
	err := q.QueryRowContext(ctx, `
		SELECT is_summary, status FROM phg_tasks
		WHERE tenant_id = ? AND project_id = ? AND id = ?`,
		tenantID, projectID, taskID,
	).Scan(&isSummaryInt, &status)
	if errors.Is(err, db.ErrNoRows) {
		return false, "", errs.New(CodeNotFound, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在或不属于当前项目")
	}
	if err != nil {
		return false, "", err
	}
	return isSummaryInt == 1, status, nil
}

func (s *Service) loadLatestTaskMeta(ctx context.Context, q db.Tx, tenantID, projectID, taskID string) (itemMeta, error) {
	var m itemMeta
	// First check active open-sprint row, then active closed-sprint row, then backlog sentinel (''), then most recent historical row.
	err := q.QueryRowContext(ctx, `
		SELECT si.story_points, si.bug_severity, si.bug_repro_steps, si.bug_found_version
		FROM phg_sprint_items si
		LEFT JOIN phg_sprints sp ON sp.id = si.sprint_id AND sp.tenant_id = si.tenant_id AND sp.project_id = si.project_id
		WHERE si.tenant_id = ? AND si.project_id = ? AND si.task_id = ?
		ORDER BY
		    CASE
		        WHEN si.sprint_id <> '' AND si.removed_at_ms = 0 AND sp.status IN ('active', 'planning') THEN 0
		        WHEN si.sprint_id <> '' AND si.removed_at_ms = 0 AND sp.status = 'closed' THEN 1
		        WHEN si.sprint_id = '' THEN 2
		        ELSE 3
		    END ASC,
		    si.added_at_ms DESC
		LIMIT 1`,
		tenantID, projectID, taskID,
	).Scan(&m.StoryPoints, &m.BugSeverity, &m.BugReproSteps, &m.BugFoundVersion)
	if errors.Is(err, db.ErrNoRows) {
		return itemMeta{}, nil
	}
	if err != nil {
		return itemMeta{}, err
	}
	return m, nil
}

func applyMetaPatch(meta *itemMeta, storyPoints *int, bugSeverity, bugReproSteps, bugFoundVersion *string) error {
	if storyPoints != nil {
		if err := validateStoryPoints(*storyPoints); err != nil {
			return err
		}
		meta.StoryPoints = *storyPoints
	}
	if bugSeverity != nil {
		v, err := validateBugSeverity(*bugSeverity)
		if err != nil {
			return err
		}
		meta.BugSeverity = v
	}
	if bugReproSteps != nil {
		v, err := validateBugReproSteps(*bugReproSteps)
		if err != nil {
			return err
		}
		meta.BugReproSteps = v
	}
	if bugFoundVersion != nil {
		v, err := validateBugFoundVersion(*bugFoundVersion)
		if err != nil {
			return err
		}
		meta.BugFoundVersion = v
	}
	return nil
}

// lockProjectInTx serializes per-project checks on MySQL. "At most one active sprint" is a plain SELECT, and
// under REPEATABLE READ two concurrent starts would both see none and both activate. It must run before any
// plain read in the transaction so the snapshot is taken after the lock. SQLite write transactions already
// hold the database lock from the start.
func (s *Service) lockProjectInTx(ctx context.Context, tx db.Tx, tenantID, projectID string) error {
	if s.db.Driver() != "mysql" {
		return nil
	}
	var locked string
	err := tx.QueryRowContext(ctx, `SELECT id FROM phg_projects WHERE tenant_id = ? AND id = ? FOR UPDATE`, tenantID, projectID).Scan(&locked)
	if err != nil && !errors.Is(err, db.ErrNoRows) {
		return err
	}
	return nil
}

// upsertSprintItemRow inserts or reactivates a phg_sprint_items row cleanly across both SQLite and MySQL.
func (s *Service) upsertSprintItemRow(ctx context.Context, tx db.Tx, tenantID, projectID, sprintID, taskID string, meta itemMeta, nowMs int64) error {
	var existingRemoved int64
	err := tx.QueryRowContext(ctx, `
		SELECT removed_at_ms FROM phg_sprint_items
		WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND task_id = ?`,
		tenantID, projectID, sprintID, taskID,
	).Scan(&existingRemoved)
	if errors.Is(err, db.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO phg_sprint_items (
				tenant_id, project_id, sprint_id, task_id,
				story_points, bug_severity, bug_repro_steps, bug_found_version,
				added_at_ms, removed_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			tenantID, projectID, sprintID, taskID,
			meta.StoryPoints, meta.BugSeverity, meta.BugReproSteps, meta.BugFoundVersion,
			nowMs,
		)
		return err
	}
	if err != nil {
		return err
	}
	// Preserve original added_at_ms if already active; refresh added_at_ms if re-adding a previously removed item.
	if existingRemoved > 0 {
		_, err = tx.ExecContext(ctx, `
			UPDATE phg_sprint_items
			SET story_points = ?, bug_severity = ?, bug_repro_steps = ?, bug_found_version = ?,
			    added_at_ms = ?, removed_at_ms = 0
			WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND task_id = ?`,
			meta.StoryPoints, meta.BugSeverity, meta.BugReproSteps, meta.BugFoundVersion,
			nowMs, tenantID, projectID, sprintID, taskID,
		)
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE phg_sprint_items
		SET story_points = ?, bug_severity = ?, bug_repro_steps = ?, bug_found_version = ?
		WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND task_id = ?`,
		meta.StoryPoints, meta.BugSeverity, meta.BugReproSteps, meta.BugFoundVersion,
		tenantID, projectID, sprintID, taskID,
	)
	return err
}

func (s *Service) loadSprintItemDTO(ctx context.Context, q db.Tx, tenantID, projectID, sprintID, taskID string) (*SprintItemDTO, error) {
	var it SprintItemDTO
	err := q.QueryRowContext(ctx, `
		SELECT si.sprint_id, si.task_id, t.title, t.status, t.priority, t.item_type,
		       COALESCE(t.assignee_id, ''), COALESCE(u.display_name, ''), COALESCE(u.avatar_color, ''),
		       t.progress_pct, t.start_slot, t.end_slot,
		       si.story_points, si.bug_severity, si.bug_repro_steps, si.bug_found_version, si.added_at_ms
		FROM phg_sprint_items si
		JOIN phg_tasks t ON t.id = si.task_id AND t.tenant_id = si.tenant_id AND t.project_id = si.project_id
		LEFT JOIN phg_users u ON u.id = t.assignee_id AND u.tenant_id = t.tenant_id
		WHERE si.tenant_id = ? AND si.project_id = ? AND si.sprint_id = ? AND si.task_id = ?`,
		tenantID, projectID, sprintID, taskID,
	).Scan(
		&it.SprintID, &it.TaskID, &it.Title, &it.Status, &it.Priority, &it.ItemType,
		&it.AssigneeID, &it.AssigneeName, &it.AssigneeColor,
		&it.ProgressPct, &it.StartSlot, &it.EndSlot,
		&it.StoryPoints, &it.BugSeverity, &it.BugReproSteps, &it.BugFoundVersion, &it.AddedAtMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.New(CodeNotFound, http.StatusNotFound, "SPRINT_ITEM_NOT_FOUND", "工作项不存在")
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}
