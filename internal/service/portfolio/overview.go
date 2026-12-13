package portfolio

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/db"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// GetPortfolioOverview aggregates visible projects in a workspace (or portfolio) with health,
// progress, baseline variance, milestones, RAID summary, and planned vs logged hours.
func (s *Service) GetPortfolioOverview(ctx context.Context, rc reqctx.RequestContext, workspaceID string, q OverviewQuery) (*PortfolioOverviewDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}

	portfolioID := strings.TrimSpace(q.PortfolioID)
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

	projects, err := s.loadVisibleWorkspaceProjects(ctx, rc, workspaceID, portfolioID, strings.TrimSpace(q.Status))
	if err != nil {
		return nil, err
	}

	users := s.loadTenantUsers(ctx, rc.TenantID)
	foldersMap := s.loadWorkspaceFolders(ctx, rc.TenantID, workspaceID)

	// Build folder & owner option lists before applying folder/owner filters so pickers stay complete.
	folderOptMap := make(map[string]FilterOptionDTO)
	for fid, fname := range foldersMap {
		folderOptMap[fid] = FilterOptionDTO{ID: fid, Label: fname}
	}
	ownerOptMap := make(map[string]FilterOptionDTO)
	for _, p := range projects {
		if _, ok := ownerOptMap[p.OwnerID]; !ok {
			u := users[p.OwnerID]
			lbl := u.Name
			if lbl == "" {
				lbl = p.OwnerID
			}
			ownerOptMap[p.OwnerID] = FilterOptionDTO{ID: p.OwnerID, Label: lbl, AvatarColor: u.AvatarColor}
		}
	}

	folderFilter := strings.TrimSpace(q.FolderID)
	ownerFilter := strings.TrimSpace(q.OwnerID)
	filtered := make([]projectRow, 0, len(projects))
	for _, p := range projects {
		if folderFilter != "" && p.FolderID != folderFilter {
			continue
		}
		if ownerFilter != "" && p.OwnerID != ownerFilter {
			continue
		}
		filtered = append(filtered, p)
	}

	projectIDs := make([]string, len(filtered))
	for i, p := range filtered {
		projectIDs[i] = p.ID
	}

	// Bulk-load active baseline end slots, milestones, planned hours, timesheet hours, RAID items, portfolio memberships.
	baselineEndByPrj := s.loadActiveBaselineEndSlots(ctx, rc.TenantID, filtered)
	milestonesByPrj := s.loadMilestonesByProjects(ctx, rc.TenantID, projectIDs)
	plannedHoursByPrj := s.loadPlannedHoursByProjects(ctx, rc.TenantID, projectIDs)
	loggedMinsByPrj, _ := s.queryTimesheetMinutesByProject(ctx, rc.TenantID, workspaceID)
	_, raidByPrj := s.queryRaidSummary(ctx, rc.TenantID, projectIDs)
	portfoliosByPrj := s.loadPortfolioIDsByProjects(ctx, rc.TenantID, workspaceID)

	visibleCrossDeps, _ := s.queryCrossDeps(ctx, rc, workspaceID, "")
	crossDepCount := len(visibleCrossDeps)

	cards := make([]PortfolioProjectCard, 0, len(filtered))
	var summary PortfolioSummaryMetrics
	summary.TotalCrossDeps = crossDepCount
	healthSum := 0
	progressSum := 0

	for _, p := range filtered {
		cal := s.loadCompiledCalendar(ctx, rc.TenantID, p.CalendarID)
		owner := users[p.OwnerID]
		ownerName := owner.Name
		if ownerName == "" {
			ownerName = p.OwnerID
		}
		ownerColor := owner.AvatarColor
		if ownerColor == "" {
			ownerColor = "#4F46E5"
		}

		card := PortfolioProjectCard{
			ProjectID:          p.ID,
			Code:               p.Code,
			Name:               p.Name,
			Description:        p.Description,
			Status:             p.Status,
			HealthStatus:       p.HealthStatus,
			HealthScore:        p.HealthScore,
			ProgressPct:        p.ProgressPct,
			OwnerID:            p.OwnerID,
			OwnerName:          ownerName,
			OwnerAvatarColor:   ownerColor,
			FolderID:           p.FolderID,
			FolderName:         foldersMap[p.FolderID],
			TaskCount:          p.TaskCount,
			CriticalTaskCount:  p.CriticalTaskCount,
			CalcStartSlot:      p.CalcStartSlot,
			CalcEndSlot:        p.CalcEndSlot,
			StartDate:          slotToDateISO(p.CalcStartSlot),
			EndDate:            endSlotToInclusiveDateISO(p.CalcEndSlot, p.CalcStartSlot),
			UpcomingMilestones: []MilestoneBriefDTO{},
			PlannedHours:       round1(float64(plannedHoursByPrj[p.ID]) / 10.0),
			LoggedHours:        round1(float64(loggedMinsByPrj[p.ID]) / 60.0),
			PortfolioIDs:       portfoliosByPrj[p.ID],
			UpdatedAtMs:        p.UpdatedAtMs,
		}

		if bslEnd, ok := baselineEndByPrj[p.ID]; ok {
			card.HasActiveBaseline = true
			card.BaselineEndSlot = bslEnd
			card.BaselineEndDate = endSlotToInclusiveDateISO(bslEnd, p.CalcStartSlot)
			slip := cal.SignedWorkingSlotsBetween(bslEnd, p.CalcEndSlot)
			card.BaselineSlipHalfDays = slip
			card.BaselineSlipDays = round1(float64(slip) / 2.0)
		}

		mlsList := milestonesByPrj[p.ID]
		card.MilestonesTotal = len(mlsList)
		for _, m := range mlsList {
			switch m.Status {
			case project.MilestoneAchieved:
				card.MilestonesAchieved++
			case project.MilestoneOverdue:
				card.MilestonesOverdue++
			case project.MilestoneAtRisk:
				card.MilestonesAtRisk++
			}
			if m.Status != project.MilestoneAchieved && len(card.UpcomingMilestones) < 3 {
				card.UpcomingMilestones = append(card.UpcomingMilestones, m)
			}
		}

		raids := raidByPrj[p.ID]
		card.OpenRaidCount = len(raids)
		for _, r := range raids {
			if r.Level == "critical" || r.Level == "high" {
				card.HighRaidCount++
			}
		}
		if len(raids) > 3 {
			card.TopRaids = raids[:3]
		} else if len(raids) > 0 {
			card.TopRaids = raids
		}

		// Accumulate summary totals
		summary.TotalProjects++
		if p.Status == project.ProjectActive || p.Status == project.ProjectPlanning || p.Status == project.ProjectOnHold {
			summary.ActiveProjects++
		}
		switch p.HealthStatus {
		case "on_track":
			summary.OnTrackCount++
		case "at_risk":
			summary.AtRiskCount++
		case "off_track":
			summary.OffTrackCount++
		}
		healthSum += p.HealthScore
		progressSum += p.ProgressPct
		summary.TotalMilestones += card.MilestonesTotal
		summary.AchievedMilestones += card.MilestonesAchieved
		summary.OverdueMilestones += card.MilestonesOverdue
		summary.AtRiskMilestones += card.MilestonesAtRisk
		summary.TotalOpenRaids += card.OpenRaidCount
		summary.TotalHighRaids += card.HighRaidCount
		summary.TotalPlannedHours += card.PlannedHours
		summary.TotalLoggedHours += card.LoggedHours

		cards = append(cards, card)
	}

	if summary.TotalProjects > 0 {
		summary.AvgHealthScore = (healthSum*2 + summary.TotalProjects) / (2 * summary.TotalProjects)
		summary.AvgProgressPct = (progressSum*2 + summary.TotalProjects) / (2 * summary.TotalProjects)
	} else {
		summary.AvgHealthScore = 100
	}
	summary.TotalPlannedHours = round1(summary.TotalPlannedHours)
	summary.TotalLoggedHours = round1(summary.TotalLoggedHours)

	folders := make([]FilterOptionDTO, 0, len(folderOptMap))
	for _, f := range folderOptMap {
		folders = append(folders, f)
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].Label < folders[j].Label })

	owners := make([]FilterOptionDTO, 0, len(ownerOptMap))
	for _, o := range ownerOptMap {
		owners = append(owners, o)
	}
	sort.Slice(owners, func(i, j int) bool { return owners[i].Label < owners[j].Label })

	return &PortfolioOverviewDTO{
		WorkspaceID:         workspaceID,
		PortfolioID:         portfolioID,
		PortfolioName:       portfolioName,
		HourlyCostRateCents: costRateCents,
		Summary:             summary,
		Projects:            cards,
		Folders:             folders,
		Owners:              owners,
		GeneratedAtMs:       s.nowMs(),
	}, nil
}

// GetCrossProjectGantt returns a read-only cross-project timeline with summary bars,
// expandable milestones, critical-path leaf tasks, and cross-project dependency links.
func (s *Service) GetCrossProjectGantt(ctx context.Context, rc reqctx.RequestContext, workspaceID, portfolioID string) (*CrossProjectGanttDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	portfolioID = strings.TrimSpace(portfolioID)
	if portfolioID != "" {
		var cnt int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_portfolios WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, portfolioID).Scan(&cnt); err != nil || cnt == 0 {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "PORTFOLIO_NOT_FOUND", "项目集不存在或无权访问")
		}
	}

	projects, err := s.loadVisibleWorkspaceProjects(ctx, rc, workspaceID, portfolioID, "")
	if err != nil {
		return nil, err
	}
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].CalcStartSlot != projects[j].CalcStartSlot {
			return projects[i].CalcStartSlot < projects[j].CalcStartSlot
		}
		return projects[i].Code < projects[j].Code
	})

	todaySlot := s.currentEvalSlot()
	users := s.loadTenantUsers(ctx, rc.TenantID)
	projectIDs := make([]string, len(projects))
	projSet := make(map[string]struct{}, len(projects))
	for i, p := range projects {
		projectIDs[i] = p.ID
		projSet[p.ID] = struct{}{}
	}

	baselineEndByPrj := s.loadActiveBaselineEndSlots(ctx, rc.TenantID, projects)
	milestonesByPrj := s.loadMilestonesByProjects(ctx, rc.TenantID, projectIDs)
	critTasksByPrj := s.loadCriticalTasksByProjects(ctx, rc.TenantID, projectIDs, users)

	minSlot := todaySlot - 14
	maxSlot := todaySlot + 60
	if len(projects) > 0 {
		first := true
		for _, p := range projects {
			if first || p.CalcStartSlot < minSlot {
				minSlot = p.CalcStartSlot
			}
			if first || p.CalcEndSlot > maxSlot {
				maxSlot = p.CalcEndSlot
			}
			first = false
			for _, m := range milestonesByPrj[p.ID] {
				if m.TargetSlot < minSlot {
					minSlot = m.TargetSlot
				}
				if m.TargetSlot > maxSlot {
					maxSlot = m.TargetSlot
				}
				if m.PredictedSlot > maxSlot {
					maxSlot = m.PredictedSlot
				}
			}
		}
		// Pad 4 half-days on each end for crisp SVG rendering.
		if minSlot >= 4 {
			minSlot -= 4
		}
		maxSlot += 6
		if maxSlot <= minSlot+10 {
			maxSlot = minSlot + 20
		}
	}

	rows := make([]CrossGanttProjectRow, 0, len(projects))
	for _, p := range projects {
		ownerName := p.OwnerID
		if u, ok := users[p.OwnerID]; ok && u.Name != "" {
			ownerName = u.Name
		}
		mls := milestonesByPrj[p.ID]
		if mls == nil {
			mls = []MilestoneBriefDTO{}
		}
		crits := critTasksByPrj[p.ID]
		if crits == nil {
			crits = []CrossGanttTaskItem{}
		}
		row := CrossGanttProjectRow{
			ProjectID:         p.ID,
			Code:              p.Code,
			Name:              p.Name,
			Status:            p.Status,
			HealthStatus:      p.HealthStatus,
			HealthScore:       p.HealthScore,
			ProgressPct:       p.ProgressPct,
			OwnerID:           p.OwnerID,
			OwnerName:         ownerName,
			StartSlot:         p.CalcStartSlot,
			EndSlot:           p.CalcEndSlot,
			StartDate:         slotToDateISO(p.CalcStartSlot),
			EndDate:           endSlotToInclusiveDateISO(p.CalcEndSlot, p.CalcStartSlot),
			TaskCount:         p.TaskCount,
			CriticalTaskCount: p.CriticalTaskCount,
			Milestones:        mls,
			CriticalTasks:     crits,
		}
		if bslEnd, ok := baselineEndByPrj[p.ID]; ok {
			row.BaselineEndSlot = bslEnd
			row.BaselineEndDate = endSlotToInclusiveDateISO(bslEnd, p.CalcStartSlot)
		}
		rows = append(rows, row)
	}

	allCrossDeps, _ := s.ListWorkspaceCrossDeps(ctx, rc, workspaceID, "")
	visibleCrossDeps := make([]CrossDependencyDTO, 0, len(allCrossDeps))
	for _, cd := range allCrossDeps {
		_, predIn := projSet[cd.PredProjectID]
		_, succIn := projSet[cd.SuccProjectID]
		if predIn && succIn {
			visibleCrossDeps = append(visibleCrossDeps, cd)
		}
	}

	return &CrossProjectGanttDTO{
		WorkspaceID:       workspaceID,
		PortfolioID:       portfolioID,
		MinSlot:           minSlot,
		MaxSlot:           maxSlot,
		TodaySlot:         todaySlot,
		MinDate:           slotToDateISO(minSlot),
		MaxDate:           slotToDateISO(maxSlot),
		TodayDate:         slotToDateISO(todaySlot),
		Projects:          rows,
		CrossDependencies: visibleCrossDeps,
	}, nil
}

func (s *Service) loadActiveBaselineEndSlots(ctx context.Context, tenantID string, projects []projectRow) map[string]int {
	out := make(map[string]int)
	bslIDs := make([]string, 0)
	bslToPrj := make(map[string]string)
	for _, p := range projects {
		if p.ActiveBaselineID != "" {
			bslIDs = append(bslIDs, p.ActiveBaselineID)
			bslToPrj[p.ActiveBaselineID] = p.ID
		}
	}
	if len(bslIDs) == 0 {
		return out
	}
	placeholders := make([]string, len(bslIDs))
	args := make([]any, 0, 1+len(bslIDs))
	args = append(args, tenantID)
	for i, bid := range bslIDs {
		placeholders[i] = "?"
		args = append(args, bid)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, project_end_slot
		FROM phg_baselines
		WHERE tenant_id = ? AND id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var bid, pid string
		var endSlot int
		if rows.Scan(&bid, &pid, &endSlot) == nil {
			if bslToPrj[bid] == pid {
				out[pid] = endSlot
			}
		}
	}
	return out
}

func (s *Service) loadMilestonesByProjects(ctx context.Context, tenantID string, projectIDs []string) map[string][]MilestoneBriefDTO {
	out := make(map[string][]MilestoneBriefDTO)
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
		SELECT id, project_id, name, status, target_slot, predicted_slot
		FROM phg_milestones
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY target_slot ASC, sort_key COLLATE "C" ASC`, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pid string
		var m MilestoneBriefDTO
		if rows.Scan(&m.ID, &pid, &m.Name, &m.Status, &m.TargetSlot, &m.PredictedSlot) == nil {
			m.TargetDate = slotToDateISO(m.TargetSlot)
			m.PredictedDate = slotToDateISO(m.PredictedSlot)
			m.SlipHalfDays = m.PredictedSlot - m.TargetSlot
			out[pid] = append(out[pid], m)
		}
	}
	return out
}

func (s *Service) loadPlannedHoursByProjects(ctx context.Context, tenantID string, projectIDs []string) map[string]int64 {
	out := make(map[string]int64)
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
		SELECT project_id, duration_half_days, allocation_pct, planned_hours_override_tenths
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		  AND is_summary = 0 AND status <> 'cancelled'`, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pid string
		var dur, alloc int
		var override sql.NullInt64
		if rows.Scan(&pid, &dur, &alloc, &override) == nil {
			var ovPtr *int
			if override.Valid {
				v := int(override.Int64)
				ovPtr = &v
			}
			out[pid] += computeTaskPlannedHoursTenths(dur, alloc, ovPtr)
		}
	}
	return out
}

func (s *Service) loadCriticalTasksByProjects(ctx context.Context, tenantID string, projectIDs []string, users map[string]userInfo) map[string][]CrossGanttTaskItem {
	out := make(map[string][]CrossGanttTaskItem)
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
		SELECT id, project_id, title, status, progress_pct, start_slot, end_slot, duration_half_days, COALESCE(assignee_id, '')
		FROM phg_tasks
		WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
		  AND is_summary = 0 AND is_critical = 1 AND status <> 'cancelled'
		ORDER BY start_slot ASC, sort_key COLLATE "C" ASC`, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pid string
		var item CrossGanttTaskItem
		if rows.Scan(&item.ID, &pid, &item.Title, &item.Status, &item.ProgressPct,
			&item.StartSlot, &item.EndSlot, &item.DurationHalfDays, &item.AssigneeID) == nil {
			item.StartDate = slotToDateISO(item.StartSlot)
			item.EndDate = endSlotToInclusiveDateISO(item.EndSlot, item.StartSlot)
			if item.AssigneeID != "" {
				if u, ok := users[item.AssigneeID]; ok && u.Name != "" {
					item.AssigneeName = u.Name
				} else {
					item.AssigneeName = item.AssigneeID
				}
			}
			if len(out[pid]) < 60 {
				out[pid] = append(out[pid], item)
			}
		}
	}
	return out
}

func (s *Service) loadPortfolioIDsByProjects(ctx context.Context, tenantID, workspaceID string) map[string][]string {
	out := make(map[string][]string)
	rows, err := s.db.QueryContext(ctx, `
		SELECT pp.project_id, pp.portfolio_id
		FROM phg_portfolio_projects pp
		JOIN phg_portfolios pf ON pf.id = pp.portfolio_id AND pf.tenant_id = pp.tenant_id
		WHERE pp.tenant_id = ? AND pf.workspace_id = ?
		ORDER BY pf.created_at_ms ASC`, tenantID, workspaceID)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pid, pfid string
		if rows.Scan(&pid, &pfid) == nil {
			out[pid] = append(out[pid], pfid)
		}
	}
	return out
}
