package portfolio

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// CaptureDailyReportSnapshots scans all active/planning/on_hold projects across tenants and upserts
// today's daily snapshot into phg_report_snapshots (powers CFD & historical trend charts).
func (s *Service) CaptureDailyReportSnapshots(ctx context.Context) (int, error) {
	snapDate := s.currentDateISO()
	rows, err := s.db.QueryContext(ctx, `
		SELECT tenant_id, workspace_id, id
		FROM phg_projects
		WHERE status IN ('planning', 'active', 'on_hold')`)
	if err != nil {
		return 0, err
	}
	type target struct {
		tenantID, workspaceID, projectID string
	}
	var targets []target
	for rows.Next() {
		var t target
		if rows.Scan(&t.tenantID, &t.workspaceID, &t.projectID) == nil {
			targets = append(targets, t)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	captured := 0
	for _, t := range targets {
		if ctx.Err() != nil {
			return captured, ctx.Err()
		}
		if err := s.CaptureProjectSnapshot(ctx, t.tenantID, t.projectID, snapDate); err == nil {
			captured++
		}
	}
	return captured, nil
}

// CaptureProjectSnapshot captures or refreshes one project's daily report snapshot for snapshotDate (YYYY-MM-DD).
func (s *Service) CaptureProjectSnapshot(ctx context.Context, tenantID, projectID, snapshotDate string) error {
	if strings.TrimSpace(snapshotDate) == "" {
		snapshotDate = s.currentDateISO()
	}
	var wsID, activeBslID string
	var calcEndSlot, healthScore int
	err := s.db.QueryRowContext(ctx, `
		SELECT workspace_id, COALESCE(active_baseline_id, ''), calc_end_slot, health_score
		FROM phg_projects
		WHERE tenant_id = ? AND id = ?`, tenantID, projectID).Scan(&wsID, &activeBslID, &calcEndSlot, &healthScore)
	if err != nil {
		return err
	}

	baselineEndSlot := calcEndSlot
	if activeBslID != "" {
		var bEnd int
		if s.db.QueryRowContext(ctx, `SELECT project_end_slot FROM phg_baselines WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			tenantID, projectID, activeBslID).Scan(&bEnd) == nil {
			baselineEndSlot = bEnd
		}
	}

	tRows, err := s.db.QueryContext(ctx, `
		SELECT status, duration_half_days, allocation_pct, progress_pct, planned_hours_override_tenths
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id = ? AND is_summary = 0 AND status <> 'cancelled'`,
		tenantID, projectID)
	if err != nil {
		return err
	}
	var sc StatusCountBreakdown
	var plannedTenths, earnedTenths int64
	for tRows.Next() {
		var status string
		var dur, alloc, pct int
		var override sql.NullInt64
		if tRows.Scan(&status, &dur, &alloc, &pct, &override) != nil {
			continue
		}
		switch status {
		case project.StatusBacklog:
			sc.Backlog++
		case project.StatusTodo:
			sc.Todo++
		case project.StatusInProgress:
			sc.InProgress++
		case project.StatusBlocked:
			sc.Blocked++
		case project.StatusInReview:
			sc.InReview++
		case project.StatusDone:
			sc.Done++
		}
		var ovPtr *int
		if override.Valid {
			v := int(override.Int64)
			ovPtr = &v
		}
		pT := computeTaskPlannedHoursTenths(dur, alloc, ovPtr)
		plannedTenths += pT
		earnedTenths += (pT*int64(pct) + 50) / 100
	}
	_ = tRows.Close()

	// Resiliently read actual logged hours from phg_timesheet_entries if installed.
	var actualTenths int64
	if s.tableExists(ctx, "phg_timesheet_entries") {
		var mins int64
		if s.db.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(minutes), 0)
			FROM phg_timesheet_entries
			WHERE tenant_id = ? AND project_id = ?`,
			tenantID, projectID).Scan(&mins) == nil && mins > 0 {
			actualTenths = (mins*10 + 30) / 60
		}
	}

	now := s.nowMs()
	return s.db.WithTx(ctx, func(txCtx context.Context, tx db.Tx) error {
		var exists int
		if err := tx.QueryRowContext(txCtx, `
			SELECT COUNT(1) FROM phg_report_snapshots
			WHERE tenant_id = ? AND project_id = ? AND snapshot_date = ?`,
			tenantID, projectID, snapshotDate).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			_, err := tx.ExecContext(txCtx, `
				UPDATE phg_report_snapshots
				SET backlog_count = ?, todo_count = ?, in_progress_count = ?, blocked_count = ?,
				    in_review_count = ?, done_count = ?, planned_hours_tenths = ?, earned_hours_tenths = ?,
				    actual_hours_tenths = ?, baseline_end_slot = ?, calc_end_slot = ?, health_score = ?,
				    captured_at_ms = ?
				WHERE tenant_id = ? AND project_id = ? AND snapshot_date = ?`,
				sc.Backlog, sc.Todo, sc.InProgress, sc.Blocked, sc.InReview, sc.Done,
				plannedTenths, earnedTenths, actualTenths, baselineEndSlot, calcEndSlot, healthScore,
				now, tenantID, projectID, snapshotDate,
			)
			return err
		}
		_, err := tx.ExecContext(txCtx, `
			INSERT INTO phg_report_snapshots (
				tenant_id, workspace_id, project_id, snapshot_date,
				backlog_count, todo_count, in_progress_count, blocked_count, in_review_count, done_count,
				planned_hours_tenths, earned_hours_tenths, actual_hours_tenths,
				baseline_end_slot, calc_end_slot, health_score, captured_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			tenantID, wsID, projectID, snapshotDate,
			sc.Backlog, sc.Todo, sc.InProgress, sc.Blocked, sc.InReview, sc.Done,
			plannedTenths, earnedTenths, actualTenths, baselineEndSlot, calcEndSlot, healthScore, now,
		)
		return err
	})
}

// reportTaskRow holds all fields of a leaf task needed for EVM, variance, burndown, and member reports.
type reportTaskRow struct {
	ID                         string
	ProjectID                  string
	Title                      string
	Status                     string
	AssigneeID                 string
	AllocationPct              int
	DurationHalfDays           int
	StartSlot                  int
	EndSlot                    int
	IsCritical                 bool
	ProgressPct                int
	ActualStartSlot            *int
	ActualEndSlot              *int
	PlannedHoursOverrideTenths *int
	CompletedAtMs              *int64
}

type reportMilestoneRow struct {
	ID            string
	ProjectID     string
	ProjectCode   string
	Name          string
	Status        string
	TargetSlot    int
	PredictedSlot int
	AchievedAtMs  *int64
}

// GetProjectReport computes the full Reports Center analytics payload for one project:
// Schedule Variance, Earned Value (SPI + optional CPI), Burndown, CFD, Milestone Attainment,
// Member Completion & On-Time Rates, Timesheet breakdown, and RAID distribution.
func (s *Service) GetProjectReport(ctx context.Context, rc reqctx.RequestContext, projectID, portfolioID string) (*ProjectReportDTO, error) {
	if _, _, err := s.authorizeProject(ctx, rc, projectID, "project:read"); err != nil {
		return nil, err
	}

	var prj projectRow
	var settingsJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, workspace_id, calendar_id, code, name, description, status, health_status, health_score,
		       anchor_start_slot, calc_start_slot, calc_end_slot, progress_pct, task_count, critical_task_count,
		       COALESCE(active_baseline_id, ''), COALESCE(settings_json, '{}'), owner_id, rev, updated_at_ms
		FROM phg_projects
		WHERE tenant_id = ? AND id = ?`, rc.TenantID, projectID).Scan(
		&prj.ID, &prj.WorkspaceID, &prj.CalendarID, &prj.Code, &prj.Name, &prj.Description, &prj.Status,
		&prj.HealthStatus, &prj.HealthScore, &prj.AnchorStartSlot, &prj.CalcStartSlot, &prj.CalcEndSlot,
		&prj.ProgressPct, &prj.TaskCount, &prj.CriticalTaskCount, &prj.ActiveBaselineID,
		&settingsJSON, &prj.OwnerID, &prj.Rev, &prj.UpdatedAtMs,
	)
	if errors.Is(err, db.ErrNoRows) {
		return nil, errs.New("PHG_PRJ_NOT_FOUND", http.StatusNotFound, "PROJECT_NOT_FOUND", "项目不存在或无权访问")
	}
	if err != nil {
		return nil, err
	}

	cal := s.loadCompiledCalendar(ctx, rc.TenantID, prj.CalendarID)
	todaySlot := s.currentEvalSlot()
	todayDate := s.currentDateISO()
	users := s.loadTenantUsers(ctx, rc.TenantID)

	// Resolve optional hourly cost rate (cents/hour) from portfolioId or any linked portfolio with rate > 0.
	costRateCents := s.resolveProjectCostRateCents(ctx, rc.TenantID, prj.WorkspaceID, prj.ID, strings.TrimSpace(portfolioID))

	tasks, err := s.loadReportTasks(ctx, rc.TenantID, []string{prj.ID})
	if err != nil {
		return nil, err
	}
	collabCountByUser := s.loadCollaboratorTaskCounts(ctx, rc.TenantID, []string{prj.ID})
	milestones := s.loadReportMilestones(ctx, rc.TenantID, []projectRow{prj})

	// Load active baseline if configured.
	var bslEndSlot int
	var bslRanges map[string][2]int
	hasActiveBsl := false
	if prj.ActiveBaselineID != "" {
		var snapJSON string
		if s.db.QueryRowContext(ctx, `
			SELECT project_end_slot, snapshot_json FROM phg_baselines
			WHERE tenant_id = ? AND project_id = ? AND id = ?`,
			rc.TenantID, prj.ID, prj.ActiveBaselineID).Scan(&bslEndSlot, &snapJSON) == nil {
			hasActiveBsl = true
			bslRanges = project.ParseBaselineTaskRanges(snapJSON)
		}
	}

	// Timesheet & RAID resilient loaders.
	var totalPlannedHours float64
	for _, t := range tasks {
		totalPlannedHours += float64(computeTaskPlannedHoursTenths(t.DurationHalfDays, t.AllocationPct, t.PlannedHoursOverrideTenths)) / 10.0
	}
	tsSummary := s.queryProjectTimesheetBreakdown(ctx, rc.TenantID, []string{prj.ID}, users, totalPlannedHours)
	tsMemberMins := s.queryProjectTimesheetMinutesByMember(ctx, rc.TenantID, []string{prj.ID})
	raidSummary, _ := s.queryRaidSummary(ctx, rc.TenantID, []string{prj.ID})

	// Compute Status Counts, EVM, Variance, Members, Milestones, CFD, Burndown.
	statusCounts := computeStatusCounts(tasks)
	evm := computeEVM(tasks, map[string]*cpm.BitsetCalendar{prj.ID: cal}, todaySlot, tsSummary.TotalLoggedHours, costRateCents)
	variance := computeScheduleVariance(prj, tasks, cal, hasActiveBsl, bslEndSlot, bslRanges)
	mlsReport := computeMilestoneAttainment(milestones, map[string]*cpm.BitsetCalendar{prj.ID: cal}, todaySlot)
	memberRows := computeMemberReport(tasks, collabCountByUser, tsMemberMins, users, todaySlot)

	histSnaps := s.loadProjectReportSnapshots(ctx, rc.TenantID, prj.ID)
	cfd := buildCFDSeries(histSnaps, todayDate, statusCounts)
	burndown := buildBurndownSeries(tasks, histSnaps, prj.CalcStartSlot, prj.CalcEndSlot, todaySlot, todayDate)

	return &ProjectReportDTO{
		ProjectID:     prj.ID,
		WorkspaceID:   prj.WorkspaceID,
		ProjectCode:   prj.Code,
		ProjectName:   prj.Name,
		ProjectStatus: prj.Status,
		HealthStatus:  prj.HealthStatus,
		HealthScore:   prj.HealthScore,
		ProgressPct:   prj.ProgressPct,
		TaskCount:     statusCounts.Total,
		DoneCount:     statusCounts.Done,
		TodayDate:     todayDate,
		StatusCounts:  statusCounts,
		EVM:           evm,
		Variance:      variance,
		Burndown:      burndown,
		CFD:           cfd,
		Milestones:    mlsReport,
		Members:       memberRows,
		Timesheet:     tsSummary,
		RAID:          raidSummary,
		GeneratedAtMs: s.nowMs(),
	}, nil
}

// GetWorkspaceReport aggregates EVM, CFD, burndown, milestones, members, timesheets, RAID,
// and per-project comparison across all visible workspace projects (or one portfolio).
func (s *Service) GetWorkspaceReport(ctx context.Context, rc reqctx.RequestContext, workspaceID, portfolioID string) (*WorkspaceReportDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	portfolioID = strings.TrimSpace(portfolioID)
	var portfolioName string
	var costRateCents int64
	if portfolioID != "" {
		err := s.db.QueryRowContext(ctx, `
			SELECT name, hourly_cost_rate_cents
			FROM phg_portfolios
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, portfolioID).Scan(&portfolioName, &costRateCents)
		if errors.Is(err, db.ErrNoRows) {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "PORTFOLIO_NOT_FOUND", "项目集不存在或无权访问")
		}
		if err != nil {
			return nil, err
		}
	}

	projects, err := s.loadVisibleWorkspaceProjects(ctx, rc, workspaceID, portfolioID, "")
	if err != nil {
		return nil, err
	}
	todaySlot := s.currentEvalSlot()
	todayDate := s.currentDateISO()
	users := s.loadTenantUsers(ctx, rc.TenantID)

	projectIDs := make([]string, len(projects))
	calByPrj := make(map[string]*cpm.BitsetCalendar, len(projects))
	minStart := todaySlot
	maxEnd := todaySlot + 20
	healthSum := 0
	progSum := 0
	for i, p := range projects {
		projectIDs[i] = p.ID
		calByPrj[p.ID] = s.loadCompiledCalendar(ctx, rc.TenantID, p.CalendarID)
		healthSum += p.HealthScore
		progSum += p.ProgressPct
		if i == 0 || p.CalcStartSlot < minStart {
			minStart = p.CalcStartSlot
		}
		if i == 0 || p.CalcEndSlot > maxEnd {
			maxEnd = p.CalcEndSlot
		}
	}

	tasks, err := s.loadReportTasks(ctx, rc.TenantID, projectIDs)
	if err != nil {
		return nil, err
	}
	collabCountByUser := s.loadCollaboratorTaskCounts(ctx, rc.TenantID, projectIDs)
	milestones := s.loadReportMilestones(ctx, rc.TenantID, projects)
	baselineEndByPrj := s.loadActiveBaselineEndSlots(ctx, rc.TenantID, projects)

	var totalPlannedHours float64
	tasksByPrj := make(map[string][]reportTaskRow, len(projects))
	for _, t := range tasks {
		tasksByPrj[t.ProjectID] = append(tasksByPrj[t.ProjectID], t)
		totalPlannedHours += float64(computeTaskPlannedHoursTenths(t.DurationHalfDays, t.AllocationPct, t.PlannedHoursOverrideTenths)) / 10.0
	}
	mlsByPrj := make(map[string][]reportMilestoneRow, len(projects))
	for _, m := range milestones {
		mlsByPrj[m.ProjectID] = append(mlsByPrj[m.ProjectID], m)
	}

	tsSummary := s.queryProjectTimesheetBreakdown(ctx, rc.TenantID, projectIDs, users, totalPlannedHours)
	tsMemberMins := s.queryProjectTimesheetMinutesByMember(ctx, rc.TenantID, projectIDs)
	tsProjMins, _ := s.queryTimesheetMinutesByProject(ctx, rc.TenantID, workspaceID)
	raidSummary, _ := s.queryRaidSummary(ctx, rc.TenantID, projectIDs)

	statusCounts := computeStatusCounts(tasks)
	evm := computeEVM(tasks, calByPrj, todaySlot, tsSummary.TotalLoggedHours, costRateCents)
	mlsReport := computeMilestoneAttainment(milestones, calByPrj, todaySlot)
	memberRows := computeMemberReport(tasks, collabCountByUser, tsMemberMins, users, todaySlot)

	// Workspace-level variance rollup across all tasks & projects.
	var wsVariance ScheduleVarianceSummary
	var totalSlipHalf int
	var startVarSum, finishVarSum float64
	var startVarCnt, finishVarCnt int
	for _, p := range projects {
		cal := calByPrj[p.ID]
		if bEnd, ok := baselineEndByPrj[p.ID]; ok {
			wsVariance.HasActiveBaseline = true
			totalSlipHalf += cal.SignedWorkingSlotsBetween(bEnd, p.CalcEndSlot)
		}
	}
	wsVariance.BaselineVarianceHalfDays = totalSlipHalf
	wsVariance.BaselineVarianceDays = round1(float64(totalSlipHalf) / 2.0)
	for _, t := range tasks {
		cal := calByPrj[t.ProjectID]
		hasAct := false
		if t.ActualStartSlot != nil {
			hasAct = true
			startVarSum += float64(cal.SignedWorkingSlotsBetween(t.StartSlot, *t.ActualStartSlot)) / 2.0
			startVarCnt++
		}
		if t.ActualEndSlot != nil {
			hasAct = true
			fv := float64(cal.SignedWorkingSlotsBetween(t.EndSlot, *t.ActualEndSlot)) / 2.0
			finishVarSum += fv
			finishVarCnt++
			if t.Status == project.StatusDone {
				if fv <= 0 {
					wsVariance.OnTimeCompletedTasks++
				} else {
					wsVariance.LateCompletedTasks++
				}
			}
		}
		if hasAct {
			wsVariance.TasksWithActualDates++
		}
	}
	if startVarCnt > 0 {
		wsVariance.AvgStartVarianceDays = round1(startVarSum / float64(startVarCnt))
	}
	if finishVarCnt > 0 {
		wsVariance.AvgFinishVarianceDays = round1(finishVarSum / float64(finishVarCnt))
	}
	wsVariance.TaskVariances = []TaskVarianceDetail{}

	// Historical snapshots aggregated across visible projects.
	histSnaps := s.loadAggregatedReportSnapshots(ctx, rc.TenantID, projectIDs)
	cfd := buildCFDSeries(histSnaps, todayDate, statusCounts)
	burndown := buildBurndownSeries(tasks, histSnaps, minStart, maxEnd, todaySlot, todayDate)

	// Per-project comparison rows.
	projRows := make([]WorkspaceReportProjRow, 0, len(projects))
	for _, p := range projects {
		cal := calByPrj[p.ID]
		pTasks := tasksByPrj[p.ID]
		pAC := round2(float64(tsProjMins[p.ID]) / 60.0)
		pRate := costRateCents
		if pRate == 0 {
			pRate = s.resolveProjectCostRateCents(ctx, rc.TenantID, workspaceID, p.ID, "")
		}
		pEVM := computeEVM(pTasks, map[string]*cpm.BitsetCalendar{p.ID: cal}, todaySlot, pAC, pRate)
		pMls := computeMilestoneAttainment(mlsByPrj[p.ID], map[string]*cpm.BitsetCalendar{p.ID: cal}, todaySlot)
		slipDays := 0.0
		if bEnd, ok := baselineEndByPrj[p.ID]; ok {
			slipDays = round1(float64(cal.SignedWorkingSlotsBetween(bEnd, p.CalcEndSlot)) / 2.0)
		}
		projRows = append(projRows, WorkspaceReportProjRow{
			ProjectID:        p.ID,
			Code:             p.Code,
			Name:             p.Name,
			Status:           p.Status,
			HealthStatus:     p.HealthStatus,
			HealthScore:      p.HealthScore,
			ProgressPct:      p.ProgressPct,
			SPI:              pEVM.SPI,
			CPI:              pEVM.CPI,
			PlannedHours:     pEVM.PlannedHours,
			EarnedHours:      pEVM.EVHours,
			ActualHours:      pEVM.ACHours,
			BaselineSlipDays: slipDays,
			MilestoneRatePct: pMls.AttainmentRatePct,
		})
	}

	avgHealth := 100
	avgProg := 0
	if len(projects) > 0 {
		avgHealth = (healthSum*2 + len(projects)) / (2 * len(projects))
		avgProg = (progSum*2 + len(projects)) / (2 * len(projects))
	}

	return &WorkspaceReportDTO{
		WorkspaceID:   workspaceID,
		PortfolioID:   portfolioID,
		PortfolioName: portfolioName,
		ProjectCount:  len(projects),
		AvgHealth:     avgHealth,
		AvgProgress:   avgProg,
		TodayDate:     todayDate,
		StatusCounts:  statusCounts,
		EVM:           evm,
		Variance:      wsVariance,
		Burndown:      burndown,
		CFD:           cfd,
		Milestones:    mlsReport,
		Members:       memberRows,
		Timesheet:     tsSummary,
		RAID:          raidSummary,
		Projects:      projRows,
		GeneratedAtMs: s.nowMs(),
	}, nil
}

// ============================================================================
// Pure Computation Helpers (Earned Value, Schedule Variance, Milestones, Members, CFD, Burndown)
// ============================================================================

func computeStatusCounts(tasks []reportTaskRow) StatusCountBreakdown {
	var sc StatusCountBreakdown
	for _, t := range tasks {
		switch t.Status {
		case project.StatusBacklog:
			sc.Backlog++
		case project.StatusTodo:
			sc.Todo++
		case project.StatusInProgress:
			sc.InProgress++
		case project.StatusBlocked:
			sc.Blocked++
		case project.StatusInReview:
			sc.InReview++
		case project.StatusDone:
			sc.Done++
		}
		sc.Total++
	}
	return sc
}

func computeEVM(
	tasks []reportTaskRow,
	calByPrj map[string]*cpm.BitsetCalendar,
	todaySlot int,
	acHours float64,
	hourlyCostRateCents int64,
) EVMReport {
	var bacTenths, pvTenths, evTenths float64
	defaultCal := cpm.MustCompileDefaultChinaCalendar()

	for _, t := range tasks {
		planned := float64(computeTaskPlannedHoursTenths(t.DurationHalfDays, t.AllocationPct, t.PlannedHoursOverrideTenths))
		bacTenths += planned
		evTenths += planned * float64(t.ProgressPct) / 100.0

		cal := calByPrj[t.ProjectID]
		if cal == nil {
			cal = defaultCal
		}
		if t.EndSlot <= todaySlot {
			pvTenths += planned
		} else if t.StartSlot < todaySlot && t.EndSlot > t.StartSlot {
			totalWork := cal.WorkingSlotsBetween(t.StartSlot, t.EndSlot)
			elapsedWork := cal.WorkingSlotsBetween(t.StartSlot, todaySlot)
			if totalWork <= 0 {
				totalWork = t.EndSlot - t.StartSlot
				elapsedWork = todaySlot - t.StartSlot
			}
			if totalWork > 0 {
				frac := float64(elapsedWork) / float64(totalWork)
				if frac < 0 {
					frac = 0
				}
				if frac > 1 {
					frac = 1
				}
				pvTenths += planned * frac
			}
		}
	}

	plannedHours := round2(bacTenths / 10.0)
	pvHours := round2(pvTenths / 10.0)
	evHours := round2(evTenths / 10.0)
	ac := round2(acHours)

	spi := 1.0
	if pvHours > 0 {
		spi = round2(evHours / pvHours)
	} else if evHours > 0 {
		spi = 1.0
	}

	spiStatus := "on_track"
	switch {
	case spi >= 1.05:
		spiStatus = "ahead"
	case spi >= 0.95:
		spiStatus = "on_track"
	case spi >= 0.85:
		spiStatus = "at_risk"
	default:
		spiStatus = "off_track"
	}

	out := EVMReport{
		PlannedHours:        plannedHours,
		PVHours:             pvHours,
		EVHours:             evHours,
		ACHours:             ac,
		SPI:                 spi,
		SPIStatus:           spiStatus,
		HourlyCostRateCents: hourlyCostRateCents,
		CostEnabled:         hourlyCostRateCents > 0,
	}

	// D09 §7 #5: Cost rate is optional; when hourlyCostRateCents == 0, CPI is omitted (nil)!
	if hourlyCostRateCents > 0 {
		rateYuan := float64(hourlyCostRateCents) / 100.0
		pCost := round2(plannedHours * rateYuan)
		eCost := round2(evHours * rateYuan)
		aCost := round2(ac * rateYuan)
		out.PlannedCostCny = &pCost
		out.EarnedCostCny = &eCost
		out.ActualCostCny = &aCost
		if ac > 0 {
			cpiVal := round2(evHours / ac)
			out.CPI = &cpiVal
		}
	}
	return out
}

func computeScheduleVariance(
	prj projectRow,
	tasks []reportTaskRow,
	cal *cpm.BitsetCalendar,
	hasActiveBsl bool,
	bslEndSlot int,
	bslRanges map[string][2]int,
) ScheduleVarianceSummary {
	out := ScheduleVarianceSummary{
		HasActiveBaseline: hasActiveBsl,
		CurrentEndDate:    endSlotToInclusiveDateISO(prj.CalcEndSlot, prj.CalcStartSlot),
		TaskVariances:     make([]TaskVarianceDetail, 0),
	}
	if hasActiveBsl {
		out.BaselineEndDate = endSlotToInclusiveDateISO(bslEndSlot, prj.CalcStartSlot)
		slip := cal.SignedWorkingSlotsBetween(bslEndSlot, prj.CalcEndSlot)
		out.BaselineVarianceHalfDays = slip
		out.BaselineVarianceDays = round1(float64(slip) / 2.0)
	}

	var startVarSum, finishVarSum float64
	var startVarCnt, finishVarCnt int

	for _, t := range tasks {
		row := TaskVarianceDetail{
			TaskID:           t.ID,
			Title:            t.Title,
			Status:           t.Status,
			IsCritical:       t.IsCritical,
			PlannedStartDate: slotToDateISO(t.StartSlot),
			PlannedEndDate:   endSlotToInclusiveDateISO(t.EndSlot, t.StartSlot),
		}
		hasAct := false
		if t.ActualStartSlot != nil {
			hasAct = true
			row.ActualStartDate = slotToDateISO(*t.ActualStartSlot)
			sv := round1(float64(cal.SignedWorkingSlotsBetween(t.StartSlot, *t.ActualStartSlot)) / 2.0)
			row.StartVarianceDays = &sv
			startVarSum += sv
			startVarCnt++
		}
		if t.ActualEndSlot != nil {
			hasAct = true
			row.ActualEndDate = endSlotToInclusiveDateISO(*t.ActualEndSlot, t.StartSlot)
			fv := round1(float64(cal.SignedWorkingSlotsBetween(t.EndSlot, *t.ActualEndSlot)) / 2.0)
			row.FinishVarianceDays = &fv
			finishVarSum += fv
			finishVarCnt++
			if t.Status == project.StatusDone {
				if fv <= 0 {
					out.OnTimeCompletedTasks++
				} else {
					out.LateCompletedTasks++
				}
			}
		}
		if hasAct {
			out.TasksWithActualDates++
		}
		if bRange, ok := bslRanges[t.ID]; ok {
			slip := round1(float64(cal.SignedWorkingSlotsBetween(bRange[1], t.EndSlot)) / 2.0)
			row.BaselineSlipDays = &slip
		}
		if hasAct || (row.BaselineSlipDays != nil && *row.BaselineSlipDays != 0) || t.IsCritical {
			out.TaskVariances = append(out.TaskVariances, row)
		}
	}

	if startVarCnt > 0 {
		out.AvgStartVarianceDays = round1(startVarSum / float64(startVarCnt))
	}
	if finishVarCnt > 0 {
		out.AvgFinishVarianceDays = round1(finishVarSum / float64(finishVarCnt))
	}

	// Sort most-delayed tasks first for instant attention.
	sort.Slice(out.TaskVariances, func(i, j int) bool {
		score := func(v TaskVarianceDetail) float64 {
			if v.FinishVarianceDays != nil {
				return math.Abs(*v.FinishVarianceDays)
			}
			if v.BaselineSlipDays != nil {
				return math.Abs(*v.BaselineSlipDays)
			}
			if v.StartVarianceDays != nil {
				return math.Abs(*v.StartVarianceDays)
			}
			return 0
		}
		si, sj := score(out.TaskVariances[i]), score(out.TaskVariances[j])
		if si != sj {
			return si > sj
		}
		return out.TaskVariances[i].TaskID < out.TaskVariances[j].TaskID
	})
	if len(out.TaskVariances) > 40 {
		out.TaskVariances = out.TaskVariances[:40]
	}
	return out
}

func computeMilestoneAttainment(
	milestones []reportMilestoneRow,
	calByPrj map[string]*cpm.BitsetCalendar,
	todaySlot int,
) MilestoneAttainmentReport {
	rep := MilestoneAttainmentReport{
		Total: len(milestones),
		Items: make([]MilestoneAttainmentItem, 0, len(milestones)),
	}
	if len(milestones) == 0 {
		rep.AttainmentRatePct = 100
		rep.CompletionRatePct = 0
		return rep
	}
	defaultCal := cpm.MustCompileDefaultChinaCalendar()

	for _, m := range milestones {
		cal := calByPrj[m.ProjectID]
		if cal == nil {
			cal = defaultCal
		}
		slipHalf := cal.SignedWorkingSlotsBetween(m.TargetSlot, m.PredictedSlot)
		outcome := "upcoming"

		switch m.Status {
		case project.MilestoneAchieved:
			achievedSlot := m.PredictedSlot
			if m.AchievedAtMs != nil && *m.AchievedAtMs > 0 {
				achievedSlot = msToCSTSlot(*m.AchievedAtMs)
			}
			if achievedSlot <= m.TargetSlot {
				outcome = "achieved_on_time"
				rep.AchievedOnTime++
			} else {
				outcome = "achieved_late"
				rep.AchievedLate++
			}
		case project.MilestoneOverdue:
			outcome = "overdue"
			rep.Overdue++
		case project.MilestoneAtRisk:
			outcome = "at_risk"
			rep.AtRisk++
		default:
			if todaySlot > m.TargetSlot {
				outcome = "overdue"
				rep.Overdue++
			} else if m.PredictedSlot > m.TargetSlot {
				outcome = "at_risk"
				rep.AtRisk++
			} else {
				outcome = "upcoming"
				rep.Upcoming++
			}
		}

		rep.Items = append(rep.Items, MilestoneAttainmentItem{
			ID:            m.ID,
			ProjectID:     m.ProjectID,
			ProjectCode:   m.ProjectCode,
			Name:          m.Name,
			Status:        m.Status,
			Outcome:       outcome,
			TargetDate:    slotToDateISO(m.TargetSlot),
			PredictedDate: slotToDateISO(m.PredictedSlot),
			SlipDays:      round1(float64(slipHalf) / 2.0),
		})
	}

	achievedTotal := rep.AchievedOnTime + rep.AchievedLate
	rep.CompletionRatePct = (achievedTotal*200 + rep.Total) / (2 * rep.Total)

	// Attainment rate: on-time achieved over (achieved + overdue); if none due/achieved yet, reflect healthy ratio.
	dueOrAchieved := achievedTotal + rep.Overdue
	if dueOrAchieved > 0 {
		rep.AttainmentRatePct = (rep.AchievedOnTime*200 + dueOrAchieved) / (2 * dueOrAchieved)
	} else {
		healthy := rep.Total - rep.AtRisk
		rep.AttainmentRatePct = (healthy*200 + rep.Total) / (2 * rep.Total)
	}
	return rep
}

func computeMemberReport(
	tasks []reportTaskRow,
	collabCounts map[string]int,
	loggedMinsByUser map[string]int64,
	users map[string]userInfo,
	todaySlot int,
) []MemberReportRow {
	type acc struct {
		total, done, inProg, blocked, overdue, onTimeDone int
		plannedTenths                                     int64
	}
	byUser := make(map[string]*acc)
	ensure := func(uid string) *acc {
		a, ok := byUser[uid]
		if !ok {
			a = &acc{}
			byUser[uid] = a
		}
		return a
	}

	for _, t := range tasks {
		uid := t.AssigneeID
		if uid == "" {
			continue
		}
		a := ensure(uid)
		a.total++
		a.plannedTenths += computeTaskPlannedHoursTenths(t.DurationHalfDays, t.AllocationPct, t.PlannedHoursOverrideTenths)
		switch t.Status {
		case project.StatusDone:
			a.done++
			onTime := true
			if t.ActualEndSlot != nil {
				onTime = *t.ActualEndSlot <= t.EndSlot
			} else if t.CompletedAtMs != nil && *t.CompletedAtMs > 0 {
				onTime = msToCSTSlot(*t.CompletedAtMs) <= t.EndSlot
			}
			if onTime {
				a.onTimeDone++
			}
		case project.StatusInProgress, project.StatusInReview:
			a.inProg++
			if t.EndSlot < todaySlot {
				a.overdue++
			}
		case project.StatusBlocked:
			a.blocked++
			if t.EndSlot < todaySlot {
				a.overdue++
			}
		default:
			if t.EndSlot < todaySlot {
				a.overdue++
			}
		}
	}
	for uid := range collabCounts {
		ensure(uid)
	}
	for uid := range loggedMinsByUser {
		ensure(uid)
	}

	rows := make([]MemberReportRow, 0, len(byUser))
	for uid, a := range byUser {
		u := users[uid]
		name := u.Name
		if name == "" {
			name = uid
		}
		color := u.AvatarColor
		if color == "" {
			color = "#4F46E5"
		}
		compPct := 0
		if a.total > 0 {
			compPct = (a.done*200 + a.total) / (2 * a.total)
		}
		onTimePct := 100
		if a.done > 0 {
			onTimePct = (a.onTimeDone*200 + a.done) / (2 * a.done)
		} else if a.overdue > 0 {
			onTimePct = 0
		}
		rows = append(rows, MemberReportRow{
			UserID:            uid,
			UserName:          name,
			AvatarColor:       color,
			TotalTasks:        a.total,
			DoneTasks:         a.done,
			InProgressTasks:   a.inProg,
			BlockedTasks:      a.blocked,
			OverdueTasks:      a.overdue,
			CollaboratorTasks: collabCounts[uid],
			CompletionRatePct: compPct,
			OnTimeDoneTasks:   a.onTimeDone,
			OnTimeRatePct:     onTimePct,
			PlannedHours:      round1(float64(a.plannedTenths) / 10.0),
			LoggedHours:       round1(float64(loggedMinsByUser[uid]) / 60.0),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].TotalTasks != rows[j].TotalTasks {
			return rows[i].TotalTasks > rows[j].TotalTasks
		}
		return rows[i].UserName < rows[j].UserName
	})
	return rows
}

type snapshotRow struct {
	date          string
	backlog       int
	todo          int
	inProgress    int
	blocked       int
	inReview      int
	done          int
	plannedTenths int64
	earnedTenths  int64
	actualTenths  int64
}

func buildCFDSeries(hist []snapshotRow, todayDate string, live StatusCountBreakdown) []CFDPoint {
	byDate := make(map[string]CFDPoint, len(hist)+1)
	for _, h := range hist {
		tot := h.backlog + h.todo + h.inProgress + h.blocked + h.inReview + h.done
		byDate[h.date] = CFDPoint{
			Date:       h.date,
			Backlog:    h.backlog,
			Todo:       h.todo,
			InProgress: h.inProgress,
			Blocked:    h.blocked,
			InReview:   h.inReview,
			Done:       h.done,
			Total:      tot,
		}
	}
	// Always overlay today's live state so the latest CFD point is immediately up to date.
	byDate[todayDate] = CFDPoint{
		Date:       todayDate,
		Backlog:    live.Backlog,
		Todo:       live.Todo,
		InProgress: live.InProgress,
		Blocked:    live.Blocked,
		InReview:   live.InReview,
		Done:       live.Done,
		Total:      live.Total,
	}

	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	out := make([]CFDPoint, 0, len(dates))
	for _, d := range dates {
		out = append(out, byDate[d])
	}
	if len(out) > 60 {
		out = out[len(out)-60:]
	}
	return out
}

func buildBurndownSeries(
	tasks []reportTaskRow,
	hist []snapshotRow,
	startSlot, endSlot, todaySlot int,
	todayDate string,
) []BurndownPoint {
	totalTasks := float64(len(tasks))
	var totalHours float64
	var currentDoneHours float64
	var currentDoneTasks float64
	for _, t := range tasks {
		ph := float64(computeTaskPlannedHoursTenths(t.DurationHalfDays, t.AllocationPct, t.PlannedHoursOverrideTenths)) / 10.0
		totalHours += ph
		currentDoneHours += ph * float64(t.ProgressPct) / 100.0
		if t.Status == project.StatusDone {
			currentDoneTasks++
		}
	}
	totalHours = round1(totalHours)

	startDay := startSlot >> 1
	endDay := endSlot >> 1
	todayDay := todaySlot >> 1
	if endDay <= startDay {
		endDay = startDay + 14
	}

	// Build up to 16 evenly spaced sample days covering [startDay .. max(endDay, todayDay)].
	horizonEnd := endDay
	if todayDay > horizonEnd && todayDay-endDay <= 60 {
		horizonEnd = todayDay
	}
	spanDays := horizonEnd - startDay
	if spanDays < 1 {
		spanDays = 1
	}
	step := 1
	if spanDays > 15 {
		step = int(math.Ceil(float64(spanDays) / 15.0))
	}

	daySet := make(map[int]struct{})
	for d := startDay; d <= horizonEnd; d += step {
		daySet[d] = struct{}{}
	}
	daySet[startDay] = struct{}{}
	daySet[endDay] = struct{}{}
	if todayDay >= startDay && todayDay <= horizonEnd {
		daySet[todayDay] = struct{}{}
	}

	histByDate := make(map[string]snapshotRow, len(hist))
	for _, h := range hist {
		histByDate[h.date] = h
	}

	sampleDays := make([]int, 0, len(daySet))
	for d := range daySet {
		sampleDays = append(sampleDays, d)
	}
	sort.Ints(sampleDays)

	idealSpan := float64(max(1, endDay-startDay))
	points := make([]BurndownPoint, 0, len(sampleDays))

	for _, d := range sampleDays {
		iso := cpm.FormatDayIdxISODate(d)
		frac := float64(d-startDay) / idealSpan
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		idealTasks := round1(totalTasks * (1.0 - frac))
		idealHours := round1(totalHours * (1.0 - frac))

		pt := BurndownPoint{
			Date:                iso,
			IdealRemainingTasks: idealTasks,
			IdealRemainingHours: idealHours,
		}

		if d <= todayDay {
			if iso == todayDate {
				remT := round1(totalTasks - currentDoneTasks)
				remH := round1(math.Max(0, totalHours-currentDoneHours))
				pt.ActualRemainingTasks = &remT
				pt.ActualRemainingHours = &remH
			} else if h, ok := histByDate[iso]; ok {
				tot := float64(h.backlog + h.todo + h.inProgress + h.blocked + h.inReview + h.done)
				remT := round1(math.Max(0, tot-float64(h.done)))
				remH := round1(math.Max(0, float64(h.plannedTenths-h.earnedTenths)/10.0))
				pt.ActualRemainingTasks = &remT
				pt.ActualRemainingHours = &remH
			} else {
				// Reconstruct historical remaining work from tasks completed on or before day d.
				dayEndSlot := (d + 1) * 2
				doneByDay := 0.0
				doneHoursByDay := 0.0
				for _, t := range tasks {
					if t.Status != project.StatusDone {
						continue
					}
					compSlot := t.EndSlot
					if t.ActualEndSlot != nil {
						compSlot = *t.ActualEndSlot
					} else if t.CompletedAtMs != nil && *t.CompletedAtMs > 0 {
						compSlot = msToCSTSlot(*t.CompletedAtMs)
					}
					if compSlot <= dayEndSlot {
						doneByDay++
						doneHoursByDay += float64(computeTaskPlannedHoursTenths(t.DurationHalfDays, t.AllocationPct, t.PlannedHoursOverrideTenths)) / 10.0
					}
				}
				remT := round1(math.Max(0, totalTasks-doneByDay))
				remH := round1(math.Max(0, totalHours-doneHoursByDay))
				pt.ActualRemainingTasks = &remT
				pt.ActualRemainingHours = &remH
			}
		}
		points = append(points, pt)
	}
	return points
}

// ============================================================================
// Report DB Loaders
// ============================================================================

func (s *Service) resolveProjectCostRateCents(ctx context.Context, tenantID, workspaceID, projectID, explicitPortfolioID string) int64 {
	if explicitPortfolioID != "" {
		var rate int64
		if s.db.QueryRowContext(ctx, `
			SELECT hourly_cost_rate_cents FROM phg_portfolios
			WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			tenantID, workspaceID, explicitPortfolioID).Scan(&rate) == nil {
			return rate
		}
	}
	var rate int64
	if s.db.QueryRowContext(ctx, `
		SELECT pf.hourly_cost_rate_cents
		FROM phg_portfolio_projects pp
		JOIN phg_portfolios pf ON pf.id = pp.portfolio_id AND pf.tenant_id = pp.tenant_id
		WHERE pp.tenant_id = ? AND pp.project_id = ? AND pf.hourly_cost_rate_cents > 0
		ORDER BY pf.updated_at_ms DESC LIMIT 1`,
		tenantID, projectID).Scan(&rate) == nil {
		return rate
	}
	return 0
}

func (s *Service) loadReportTasks(ctx context.Context, tenantID string, projectIDs []string) ([]reportTaskRow, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(projectIDs))
	args := make([]any, 0, 1+len(projectIDs))
	args = append(args, tenantID)
	for i, pid := range projectIDs {
		placeholders[i] = "?"
		args = append(args, pid)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, title, status, COALESCE(assignee_id, ''), allocation_pct,
		       duration_half_days, start_slot, end_slot, is_critical, progress_pct,
		       actual_start_slot, actual_end_slot, planned_hours_override_tenths, completed_at_ms
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		  AND is_summary = 0 AND status <> 'cancelled'`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []reportTaskRow
	for rows.Next() {
		var t reportTaskRow
		var isCrit int
		var actStart, actEnd, ovTenths, compAt sql.NullInt64
		if err := rows.Scan(
			&t.ID, &t.ProjectID, &t.Title, &t.Status, &t.AssigneeID, &t.AllocationPct,
			&t.DurationHalfDays, &t.StartSlot, &t.EndSlot, &isCrit, &t.ProgressPct,
			&actStart, &actEnd, &ovTenths, &compAt,
		); err != nil {
			return nil, err
		}
		t.IsCritical = isCrit == 1
		if actStart.Valid {
			v := int(actStart.Int64)
			t.ActualStartSlot = &v
		}
		if actEnd.Valid {
			v := int(actEnd.Int64)
			t.ActualEndSlot = &v
		}
		if ovTenths.Valid {
			v := int(ovTenths.Int64)
			t.PlannedHoursOverrideTenths = &v
		}
		if compAt.Valid {
			v := compAt.Int64
			t.CompletedAtMs = &v
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Service) loadCollaboratorTaskCounts(ctx context.Context, tenantID string, projectIDs []string) map[string]int {
	out := make(map[string]int)
	if len(projectIDs) == 0 {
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
		SELECT user_id, COUNT(DISTINCT task_id)
		FROM phg_task_members
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`) AND role = 'collaborator'
		GROUP BY user_id`, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid string
		var cnt int
		if rows.Scan(&uid, &cnt) == nil {
			out[uid] = cnt
		}
	}
	return out
}

func (s *Service) loadReportMilestones(ctx context.Context, tenantID string, projects []projectRow) []reportMilestoneRow {
	if len(projects) == 0 {
		return nil
	}
	codeByID := make(map[string]string, len(projects))
	placeholders := make([]string, len(projects))
	args := make([]any, 0, 1+len(projects))
	args = append(args, tenantID)
	for i, p := range projects {
		codeByID[p.ID] = p.Code
		placeholders[i] = "?"
		args = append(args, p.ID)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, name, status, target_slot, predicted_slot, achieved_at_ms
		FROM phg_milestones
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY target_slot ASC, sort_key COLLATE "C" ASC`, args...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []reportMilestoneRow
	for rows.Next() {
		var m reportMilestoneRow
		var ach sql.NullInt64
		if rows.Scan(&m.ID, &m.ProjectID, &m.Name, &m.Status, &m.TargetSlot, &m.PredictedSlot, &ach) == nil {
			m.ProjectCode = codeByID[m.ProjectID]
			if ach.Valid {
				v := ach.Int64
				m.AchievedAtMs = &v
			}
			out = append(out, m)
		}
	}
	return out
}

func (s *Service) loadProjectReportSnapshots(ctx context.Context, tenantID, projectID string) []snapshotRow {
	rows, err := s.db.QueryContext(ctx, `
		SELECT snapshot_date, backlog_count, todo_count, in_progress_count, blocked_count,
		       in_review_count, done_count, planned_hours_tenths, earned_hours_tenths, actual_hours_tenths
		FROM phg_report_snapshots
		WHERE tenant_id = ? AND project_id = ?
		ORDER BY snapshot_date ASC`, tenantID, projectID)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []snapshotRow
	for rows.Next() {
		var r snapshotRow
		if rows.Scan(&r.date, &r.backlog, &r.todo, &r.inProgress, &r.blocked, &r.inReview,
			&r.done, &r.plannedTenths, &r.earnedTenths, &r.actualTenths) == nil {
			out = append(out, r)
		}
	}
	return out
}

func (s *Service) loadAggregatedReportSnapshots(ctx context.Context, tenantID string, projectIDs []string) []snapshotRow {
	if len(projectIDs) == 0 {
		return nil
	}
	placeholders := make([]string, len(projectIDs))
	args := make([]any, 0, 1+len(projectIDs))
	args = append(args, tenantID)
	for i, pid := range projectIDs {
		placeholders[i] = "?"
		args = append(args, pid)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT snapshot_date,
		       COALESCE(SUM(backlog_count), 0), COALESCE(SUM(todo_count), 0),
		       COALESCE(SUM(in_progress_count), 0), COALESCE(SUM(blocked_count), 0),
		       COALESCE(SUM(in_review_count), 0), COALESCE(SUM(done_count), 0),
		       COALESCE(SUM(planned_hours_tenths), 0), COALESCE(SUM(earned_hours_tenths), 0),
		       COALESCE(SUM(actual_hours_tenths), 0)
		FROM phg_report_snapshots
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		GROUP BY snapshot_date
		ORDER BY snapshot_date ASC`, args...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []snapshotRow
	for rows.Next() {
		var r snapshotRow
		if rows.Scan(&r.date, &r.backlog, &r.todo, &r.inProgress, &r.blocked, &r.inReview,
			&r.done, &r.plannedTenths, &r.earnedTenths, &r.actualTenths) == nil {
			out = append(out, r)
		}
	}
	return out
}

func msToCSTSlot(ms int64) int {
	cstSec := ms/1000 + 8*3600
	dayIdx := int(cstSec/86400) - 18262
	if dayIdx < 0 {
		return 0
	}
	if dayIdx >= cpm.MaxDays {
		return cpm.MaxSlots - 1
	}
	if (cstSec % 86400) >= 12*3600 {
		return dayIdx*2 + 1
	}
	return dayIdx * 2
}
