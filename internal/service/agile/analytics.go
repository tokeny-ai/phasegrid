package agile

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

type snapshotRow struct {
	Date            string
	TotalPoints     int
	CompletedPoints int
	RemainingPoints int
	TotalTasks      int
	CompletedTasks  int
	RemainingTasks  int
	CapturedAtMs    int64
}

// upsertSnapshotRow inserts or updates a daily snapshot row identically across SQLite and MySQL 8.0.
func (s *Service) upsertSnapshotRow(ctx context.Context, tx db.Tx, tenantID, projectID, sprintID, snapshotDate string, st sprintStats, capturedAtMs int64) error {
	var exists int
	err := tx.QueryRowContext(ctx, `
		SELECT 1 FROM phg_sprint_snapshots
		WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND snapshot_date = ?`,
		tenantID, projectID, sprintID, snapshotDate,
	).Scan(&exists)
	if errors.Is(err, db.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO phg_sprint_snapshots (
				tenant_id, project_id, sprint_id, snapshot_date,
				total_points, completed_points, remaining_points,
				total_tasks, completed_tasks, remaining_tasks,
				captured_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tenantID, projectID, sprintID, snapshotDate,
			st.TotalPoints, st.CompletedPoints, st.RemainingPoints,
			st.TotalTasks, st.CompletedTasks, st.RemainingTasks,
			capturedAtMs,
		)
		return err
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE phg_sprint_snapshots
		SET total_points = ?, completed_points = ?, remaining_points = ?,
		    total_tasks = ?, completed_tasks = ?, remaining_tasks = ?,
		    captured_at_ms = ?
		WHERE tenant_id = ? AND project_id = ? AND sprint_id = ? AND snapshot_date = ?`,
		st.TotalPoints, st.CompletedPoints, st.RemainingPoints,
		st.TotalTasks, st.CompletedTasks, st.RemainingTasks,
		capturedAtMs, tenantID, projectID, sprintID, snapshotDate,
	)
	return err
}

// CaptureDailySnapshots scans all active sprints across all tenants and upserts today's daily snapshot.
// Invoked periodically by the lease-protected background job `agile.sprint_snapshot`.
func (s *Service) CaptureDailySnapshots(ctx context.Context) (int, error) {
	type activeTarget struct {
		sprintID  string
		tenantID  string
		projectID string
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, tenant_id, project_id
		FROM phg_sprints
		WHERE status = ?`,
		StatusActive,
	)
	if err != nil {
		return 0, err
	}
	var targets []activeTarget
	for rows.Next() {
		var t activeTarget
		if err := rows.Scan(&t.sprintID, &t.tenantID, &t.projectID); err != nil {
			_ = rows.Close()
			return 0, err
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(targets) == 0 {
		return 0, nil
	}

	now := s.nowMs()
	today := currentDateCST(now)
	captured := 0
	for _, target := range targets {
		err := s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
			// Re-verify still active inside tx to avoid overwriting a sprint that just closed.
			var status string
			if err := tx.QueryRowContext(txCtx,
				`SELECT status FROM phg_sprints WHERE tenant_id = ? AND project_id = ? AND id = ?`,
				target.tenantID, target.projectID, target.sprintID,
			).Scan(&status); err != nil {
				if errors.Is(err, db.ErrNoRows) {
					return nil
				}
				return err
			}
			if status != StatusActive {
				return nil
			}
			st, err := s.computeLiveSprintStats(txCtx, tx, target.tenantID, target.projectID, target.sprintID)
			if err != nil {
				return err
			}
			if err := s.upsertSnapshotRow(txCtx, tx, target.tenantID, target.projectID, target.sprintID, today, st, now); err != nil {
				return err
			}
			captured++
			return nil
		})
		if err != nil {
			return captured, err
		}
	}
	return captured, nil
}

// GetBurndown returns the ideal burndown curve across start_date..end_date and the actual daily
// story-point and task-count series (including a live point for today when the sprint is active).
func (s *Service) GetBurndown(ctx context.Context, rc reqctx.RequestContext, projectID, sprintID string) (*BurndownDTO, error) {
	if _, err := s.loadProjectWorkspace(ctx, s.db, rc.TenantID, projectID); err != nil {
		return nil, err
	}
	sp, err := s.loadSprintRow(ctx, s.db, rc.TenantID, projectID, sprintID)
	if err != nil {
		return nil, err
	}

	// Load recorded daily snapshots ordered chronologically.
	rows, err := s.db.QueryContext(ctx, `
		SELECT snapshot_date, total_points, completed_points, remaining_points,
		       total_tasks, completed_tasks, remaining_tasks, captured_at_ms
		FROM phg_sprint_snapshots
		WHERE tenant_id = ? AND project_id = ? AND sprint_id = ?
		ORDER BY snapshot_date ASC`,
		rc.TenantID, projectID, sp.ID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	snaps := make([]snapshotRow, 0)
	snapByDate := make(map[string]snapshotRow)
	for rows.Next() {
		var r snapshotRow
		if err := rows.Scan(
			&r.Date, &r.TotalPoints, &r.CompletedPoints, &r.RemainingPoints,
			&r.TotalTasks, &r.CompletedTasks, &r.RemainingTasks, &r.CapturedAtMs,
		); err != nil {
			return nil, err
		}
		snaps = append(snaps, r)
		snapByDate[r.Date] = r
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()

	liveStats, err := s.computeLiveSprintStats(ctx, s.db, rc.TenantID, projectID, sp.ID)
	if err != nil {
		return nil, err
	}
	if sp.Status == StatusClosed && len(snaps) > 0 {
		last := snaps[len(snaps)-1]
		applySprintStats(sp, sprintStats{
			TotalPoints:     last.TotalPoints,
			CompletedPoints: last.CompletedPoints,
			RemainingPoints: last.RemainingPoints,
			TotalTasks:      last.TotalTasks,
			CompletedTasks:  last.CompletedTasks,
			RemainingTasks:  last.RemainingTasks,
		})
	} else {
		applySprintStats(sp, liveStats)
	}

	today := s.todayISO()
	startT, err := parseISODate(sp.StartDate)
	if err != nil {
		return nil, err
	}
	endT, err := parseISODate(sp.EndDate)
	if err != nil {
		return nil, err
	}

	var dates []string
	for cur := startT; !cur.After(endT) && len(dates) < MaxSprintDays; cur = cur.AddDate(0, 0, 1) {
		dates = append(dates, cur.Format("2006-01-02"))
	}
	if len(dates) == 0 {
		dates = []string{sp.StartDate}
	}

	// Determine day-0 initial scope for the ideal line.
	initialPoints := liveStats.TotalPoints
	initialTasks := liveStats.TotalTasks
	if len(snaps) > 0 {
		if snaps[0].TotalPoints > 0 || liveStats.TotalPoints == 0 {
			initialPoints = snaps[0].TotalPoints
		}
		if snaps[0].TotalTasks > 0 || liveStats.TotalTasks == 0 {
			initialTasks = snaps[0].TotalTasks
		}
	}
	if initialPoints == 0 && sp.CapacityPoints > 0 && sp.Status == StatusPlanning {
		initialPoints = sp.CapacityPoints
	}

	// Cutoff date for carrying forward historical snapshots.
	cutoffDate := today
	if sp.Status == StatusClosed && sp.ClosedAtMs > 0 {
		closedDate := currentDateCST(sp.ClosedAtMs)
		if closedDate < cutoffDate {
			cutoffDate = closedDate
		}
	}

	// Pre-seed carry-forward if an earlier snapshot exists before start_date (e.g. started before start_date).
	var lastKnown *snapshotRow
	for i := range snaps {
		if snaps[i].Date < dates[0] {
			cp := snaps[i]
			lastKnown = &cp
		}
	}

	series := make([]BurndownPointDTO, 0, len(dates)+1)
	n := len(dates)
	liveIncluded := false

	for i, d := range dates {
		var idealPts, idealTasks float64
		if n == 1 {
			idealPts = float64(initialPoints)
			idealTasks = float64(initialTasks)
		} else {
			ratio := float64(n-1-i) / float64(n-1)
			idealPts = round2(float64(initialPoints) * ratio)
			idealTasks = round2(float64(initialTasks) * ratio)
		}

		pt := BurndownPointDTO{
			Date:        d,
			IdealPoints: idealPts,
			IdealTasks:  idealTasks,
			IsToday:     d == today,
		}

		if sp.Status == StatusActive && d == today {
			setActualPoint(&pt, liveStats)
			pt.IsLive = true
			liveIncluded = true
			cp := snapshotRow{
				Date:            d,
				TotalPoints:     liveStats.TotalPoints,
				CompletedPoints: liveStats.CompletedPoints,
				RemainingPoints: liveStats.RemainingPoints,
				TotalTasks:      liveStats.TotalTasks,
				CompletedTasks:  liveStats.CompletedTasks,
				RemainingTasks:  liveStats.RemainingTasks,
			}
			lastKnown = &cp
		} else if snap, ok := snapByDate[d]; ok {
			setActualPoint(&pt, sprintStats{
				TotalPoints:     snap.TotalPoints,
				CompletedPoints: snap.CompletedPoints,
				RemainingPoints: snap.RemainingPoints,
				TotalTasks:      snap.TotalTasks,
				CompletedTasks:  snap.CompletedTasks,
				RemainingTasks:  snap.RemainingTasks,
			})
			cp := snap
			lastKnown = &cp
		} else if sp.Status != StatusPlanning && d <= cutoffDate && lastKnown != nil {
			// Carry forward last observed snapshot across gaps (e.g. server down on a weekend).
			setActualPoint(&pt, sprintStats{
				TotalPoints:     lastKnown.TotalPoints,
				CompletedPoints: lastKnown.CompletedPoints,
				RemainingPoints: lastKnown.RemainingPoints,
				TotalTasks:      lastKnown.TotalTasks,
				CompletedTasks:  lastKnown.CompletedTasks,
				RemainingTasks:  lastKnown.RemainingTasks,
			})
		}
		series = append(series, pt)
	}

	// If an active sprint has run past its planned end_date, append today's live point so overdue work stays visible.
	if sp.Status == StatusActive && !liveIncluded {
		if today > dates[len(dates)-1] {
			pt := BurndownPointDTO{
				Date:        today,
				IdealPoints: 0,
				IdealTasks:  0,
				IsToday:     true,
				IsLive:      true,
			}
			setActualPoint(&pt, liveStats)
			series = append(series, pt)
		} else if today < dates[0] && len(series) > 0 && series[0].ActualPoints == nil {
			// Sprint started ahead of its nominal start_date: surface live progress on day 0.
			setActualPoint(&series[0], liveStats)
			series[0].IsLive = true
		}
	}

	currentPts := sp.RemainingPoints
	currentTasks := sp.RemainingTasks
	if sp.Status == StatusActive {
		currentPts = liveStats.RemainingPoints
		currentTasks = liveStats.RemainingTasks
	}

	return &BurndownDTO{
		Sprint:        *sp,
		Today:         today,
		InitialPoints: initialPoints,
		InitialTasks:  initialTasks,
		CurrentPoints: currentPts,
		CurrentTasks:  currentTasks,
		Series:        series,
	}, nil
}

// GetVelocity returns up to the last 6 closed sprints (chronological) plus any currently active sprint,
// along with average completed points and tasks across the closed sprints.
func (s *Service) GetVelocity(ctx context.Context, rc reqctx.RequestContext, projectID string) (*VelocityDTO, error) {
	if _, err := s.loadProjectWorkspace(ctx, s.db, rc.TenantID, projectID); err != nil {
		return nil, err
	}

	// Fetch last 6 closed sprints (newest first, then reverse into chronological order).
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, status, start_date, end_date, capacity_points
		FROM phg_sprints
		WHERE tenant_id = ? AND project_id = ? AND status = ?
		ORDER BY closed_at_ms DESC, end_date DESC, created_at_ms DESC
		LIMIT 6`,
		rc.TenantID, projectID, StatusClosed,
	)
	if err != nil {
		return nil, err
	}
	closedSprints := make([]VelocitySprintDTO, 0, 6)
	for rows.Next() {
		var v VelocitySprintDTO
		if err := rows.Scan(&v.SprintID, &v.Name, &v.Status, &v.StartDate, &v.EndDate, &v.CapacityPoints); err != nil {
			_ = rows.Close()
			return nil, err
		}
		closedSprints = append(closedSprints, v)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	slices.Reverse(closedSprints)

	snapMap, err := s.loadLatestSnapshotStatsBySprint(ctx, s.db, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}
	liveMap, err := s.loadAllOpenSprintStats(ctx, s.db, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}

	totalClosedPts := 0
	totalClosedTasks := 0
	for i := range closedSprints {
		v := &closedSprints[i]
		if st, ok := snapMap[v.SprintID]; ok {
			v.CommittedPoints = st.TotalPoints
			v.CompletedPoints = st.CompletedPoints
			v.CommittedTasks = st.TotalTasks
			v.CompletedTasks = st.CompletedTasks
		} else if st, ok := liveMap[v.SprintID]; ok {
			v.CommittedPoints = st.TotalPoints
			v.CompletedPoints = st.CompletedPoints
			v.CommittedTasks = st.TotalTasks
			v.CompletedTasks = st.CompletedTasks
		}
		totalClosedPts += v.CompletedPoints
		totalClosedTasks += v.CompletedTasks
	}

	avgPts := 0.0
	avgTasks := 0.0
	closedCount := len(closedSprints)
	if closedCount > 0 {
		avgPts = round1(float64(totalClosedPts) / float64(closedCount))
		avgTasks = round1(float64(totalClosedTasks) / float64(closedCount))
	}

	// Append currently active sprint (if any) so teams can compare in-flight progress against average velocity.
	result := make([]VelocitySprintDTO, 0, len(closedSprints)+1)
	result = append(result, closedSprints...)

	var act VelocitySprintDTO
	err = s.db.QueryRowContext(ctx, `
		SELECT id, name, status, start_date, end_date, capacity_points
		FROM phg_sprints
		WHERE tenant_id = ? AND project_id = ? AND status = ?
		LIMIT 1`,
		rc.TenantID, projectID, StatusActive,
	).Scan(&act.SprintID, &act.Name, &act.Status, &act.StartDate, &act.EndDate, &act.CapacityPoints)
	if err == nil {
		if st, ok := liveMap[act.SprintID]; ok {
			act.CommittedPoints = st.TotalPoints
			act.CompletedPoints = st.CompletedPoints
			act.CommittedTasks = st.TotalTasks
			act.CompletedTasks = st.CompletedTasks
		}
		result = append(result, act)
	} else if !errors.Is(err, db.ErrNoRows) {
		return nil, err
	}

	return &VelocityDTO{
		ProjectID:         projectID,
		Sprints:           result,
		AveragePoints:     avgPts,
		AverageTasks:      avgTasks,
		ClosedSprintCount: closedCount,
	}, nil
}

func setActualPoint(pt *BurndownPointDTO, st sprintStats) {
	ap := st.RemainingPoints
	at := st.RemainingTasks
	tp := st.TotalPoints
	cp := st.CompletedPoints
	tt := st.TotalTasks
	ct := st.CompletedTasks
	pt.ActualPoints = &ap
	pt.ActualTasks = &at
	pt.TotalPoints = &tp
	pt.CompletedPoints = &cp
	pt.TotalTasks = &tt
	pt.CompletedTasks = &ct
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
