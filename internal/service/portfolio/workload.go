package portfolio

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

// GetCrossProjectWorkload builds a per-member weekly resource heatmap across ALL active workspace
// projects, combining both primary assignee allocation_pct AND phg_task_members collaborators!
// Overloaded weeks (> 100%) are flagged with the exact list of colliding cross-project tasks.
func (s *Service) GetCrossProjectWorkload(
	ctx context.Context,
	rc reqctx.RequestContext,
	workspaceID string,
	weeks int,
	startDate string,
	portfolioID string,
) (*CrossProjectWorkloadDTO, error) {
	if _, err := s.authorizeWorkspace(ctx, rc, workspaceID, "project:read"); err != nil {
		return nil, err
	}
	if weeks <= 0 {
		weeks = 8
	}
	if weeks > 26 {
		weeks = 26
	}
	portfolioID = strings.TrimSpace(portfolioID)
	if portfolioID != "" {
		var cnt int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM phg_portfolios WHERE tenant_id = ? AND workspace_id = ? AND id = ?`,
			rc.TenantID, workspaceID, portfolioID).Scan(&cnt); err != nil || cnt == 0 {
			return nil, errs.New(CodeNotFound, http.StatusNotFound, "PORTFOLIO_NOT_FOUND", "项目集不存在或无权访问")
		}
	}

	mondayDayIdx, err := s.resolveMondayDayIdx(startDate)
	if err != nil {
		return nil, err
	}

	buckets := make([]WorkloadWeekBucket, weeks)
	for i := 0; i < weeks; i++ {
		wStartDay := mondayDayIdx + i*7
		wEndDay := wStartDay + 6
		wsISO := cpm.FormatDayIdxISODate(wStartDay)
		weISO := cpm.FormatDayIdxISODate(wEndDay)
		buckets[i] = WorkloadWeekBucket{
			WeekStart: wsISO,
			WeekEnd:   weISO,
			Label:     fmt.Sprintf("%s~%s", wsISO[5:], weISO[5:]),
			StartSlot: wStartDay * 2,
			EndSlot:   (wStartDay + 7) * 2,
		}
	}
	winStartSlot := buckets[0].StartSlot
	winEndSlot := buckets[weeks-1].EndSlot
	winLen := winEndSlot - winStartSlot

	const warnThresholdPct = 100

	// Load all visible active projects (exclude completed & archived).
	allProjects, err := s.loadVisibleWorkspaceProjects(ctx, rc, workspaceID, portfolioID, "")
	if err != nil {
		return nil, err
	}
	activeProjects := make([]projectRow, 0, len(allProjects))
	projByID := make(map[string]projectRow, len(allProjects))
	calByPrj := make(map[string]*cpm.BitsetCalendar, len(allProjects))
	for _, p := range allProjects {
		if p.Status == project.ProjectCompleted || p.Status == project.ProjectArchived {
			continue
		}
		activeProjects = append(activeProjects, p)
		projByID[p.ID] = p
		calByPrj[p.ID] = s.loadCompiledCalendar(ctx, rc.TenantID, p.CalendarID)
	}

	users := s.loadTenantUsers(ctx, rc.TenantID)

	// Pre-populate workspace members so everyone appears cleanly (even at 0% load).
	memberSet := make(map[string]struct{})
	if mRows, mErr := s.db.QueryContext(ctx, `
		SELECT user_id FROM phg_workspace_members
		WHERE tenant_id = ? AND workspace_id = ?`, rc.TenantID, workspaceID); mErr == nil {
		for mRows.Next() {
			var uid string
			if mRows.Scan(&uid) == nil && uid != "" {
				memberSet[uid] = struct{}{}
			}
		}
		_ = mRows.Close()
	}

	type allocItem struct {
		userID string
		task   WorkloadTaskAllocation
		cal    *cpm.BitsetCalendar
	}
	var allocs []allocItem

	if len(activeProjects) > 0 {
		placeholders := make([]string, len(activeProjects))
		args := make([]any, 0, 3+len(activeProjects))
		args = append(args, rc.TenantID)
		for i, p := range activeProjects {
			placeholders[i] = "?"
			args = append(args, p.ID)
		}
		args = append(args, winEndSlot, winStartSlot)

		// 1. Load overlapping leaf tasks (primary assignee).
		type taskSnap struct {
			id, projectID, title, assigneeID string
			allocPct, startSlot, endSlot     int
		}
		tasksByID := make(map[string]taskSnap)
		tRows, tErr := s.db.QueryContext(ctx, `
			SELECT id, project_id, title, COALESCE(assignee_id, ''), allocation_pct, start_slot, end_slot
			FROM phg_tasks
			WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
			  AND is_summary = 0
			  AND status NOT IN ('done', 'cancelled')
			  AND duration_half_days > 0
			  AND start_slot < ? AND end_slot > ?`, args...)
		if tErr != nil {
			return nil, tErr
		}
		for tRows.Next() {
			var ts taskSnap
			if err := tRows.Scan(&ts.id, &ts.projectID, &ts.title, &ts.assigneeID, &ts.allocPct, &ts.startSlot, &ts.endSlot); err != nil {
				_ = tRows.Close()
				return nil, err
			}
			tasksByID[ts.id] = ts
			if ts.assigneeID != "" {
				prj := projByID[ts.projectID]
				pct := ts.allocPct
				if pct <= 0 {
					pct = 100
				}
				memberSet[ts.assigneeID] = struct{}{}
				allocs = append(allocs, allocItem{
					userID: ts.assigneeID,
					cal:    calByPrj[ts.projectID],
					task: WorkloadTaskAllocation{
						ProjectID:     prj.ID,
						ProjectCode:   prj.Code,
						ProjectName:   prj.Name,
						TaskID:        ts.id,
						TaskTitle:     ts.title,
						Role:          "assignee",
						AllocationPct: pct,
						StartSlot:     ts.startSlot,
						EndSlot:       ts.endSlot,
						StartDate:     slotToDateISO(ts.startSlot),
						EndDate:       endSlotToInclusiveDateISO(ts.endSlot, ts.startSlot),
					},
				})
			}
		}
		_ = tRows.Close()

		// 2. Load collaborators from phg_task_members (role='collaborator') for those projects.
		if len(tasksByID) > 0 {
			cArgs := make([]any, 0, 1+len(activeProjects))
			cArgs = append(cArgs, rc.TenantID)
			for _, p := range activeProjects {
				cArgs = append(cArgs, p.ID)
			}
			cRows, cErr := s.db.QueryContext(ctx, `
				SELECT task_id, user_id, allocation_pct
				FROM phg_task_members
				WHERE tenant_id = ? AND project_id IN (`+strings.Join(placeholders, ",")+`)
				  AND role = 'collaborator'`, cArgs...)
			if cErr == nil {
				for cRows.Next() {
					var tid, uid string
					var pct int
					if cRows.Scan(&tid, &uid, &pct) != nil || uid == "" || pct <= 0 {
						continue
					}
					ts, exists := tasksByID[tid]
					if !exists || ts.assigneeID == uid {
						// Task not active/overlapping or user is already counted as primary assignee.
						continue
					}
					prj := projByID[ts.projectID]
					memberSet[uid] = struct{}{}
					allocs = append(allocs, allocItem{
						userID: uid,
						cal:    calByPrj[ts.projectID],
						task: WorkloadTaskAllocation{
							ProjectID:     prj.ID,
							ProjectCode:   prj.Code,
							ProjectName:   prj.Name,
							TaskID:        ts.id,
							TaskTitle:     ts.title,
							Role:          "collaborator",
							AllocationPct: pct,
							StartSlot:     ts.startSlot,
							EndSlot:       ts.endSlot,
							StartDate:     slotToDateISO(ts.startSlot),
							EndDate:       endSlotToInclusiveDateISO(ts.endSlot, ts.startSlot),
						},
					})
				}
				_ = cRows.Close()
			}
		}
	}

	// Group allocations per user and compute slot-by-slot load respecting each task's project calendar.
	allocsByUser := make(map[string][]allocItem, len(memberSet))
	for _, a := range allocs {
		allocsByUser[a.userID] = append(allocsByUser[a.userID], a)
	}

	userIDs := make([]string, 0, len(memberSet))
	for uid := range memberSet {
		userIDs = append(userIDs, uid)
	}
	sort.Strings(userIDs)

	defaultCal := cpm.MustCompileDefaultChinaCalendar()
	memberRows := make([]CrossMemberWorkloadRow, 0, len(userIDs))
	var summary CrossWorkloadSummary

	for _, uid := range userIDs {
		uAllocs := allocsByUser[uid]
		slotLoads := make([]int, winLen)
		activePrjs := make(map[string]struct{})

		for _, a := range uAllocs {
			activePrjs[a.task.ProjectID] = struct{}{}
			lo := max(a.task.StartSlot, winStartSlot)
			hi := min(a.task.EndSlot, winEndSlot)
			cal := a.cal
			if cal == nil {
				cal = defaultCal
			}
			for sl := lo; sl < hi; sl++ {
				if cal.IsWorkingSlot(sl) {
					slotLoads[sl-winStartSlot] += a.task.AllocationPct
				}
			}
		}

		cells := make([]CrossWorkloadWeekCell, weeks)
		memberPeak := 0
		memberOverloadedWeeks := 0

		for wIdx, b := range buckets {
			wLo := b.StartSlot - winStartSlot
			wHi := b.EndSlot - winStartSlot
			cellPeak := 0
			workSlotSum := 0
			workSlotCnt := 0
			overSlots := 0

			for i := wLo; i < wHi; i++ {
				slot := winStartSlot + i
				load := slotLoads[i]
				if load > cellPeak {
					cellPeak = load
				}
				if load > warnThresholdPct {
					overSlots++
				}
				if load > 0 || defaultCal.IsWorkingSlot(slot) {
					workSlotSum += load
					workSlotCnt++
				}
			}
			avgLoad := 0
			if workSlotCnt > 0 {
				avgLoad = (workSlotSum*2 + workSlotCnt) / (2 * workSlotCnt)
			}

			// Gather all tasks active in this week & exact subset colliding on overloaded slots.
			weekTasks := make([]WorkloadTaskAllocation, 0)
			colliding := make([]WorkloadTaskAllocation, 0)
			for _, a := range uAllocs {
				if a.task.EndSlot <= b.StartSlot || a.task.StartSlot >= b.EndSlot {
					continue
				}
				cal := a.cal
				if cal == nil {
					cal = defaultCal
				}
				lo := max(a.task.StartSlot, b.StartSlot)
				hi := min(a.task.EndSlot, b.EndSlot)
				hasWorkInWeek := false
				hitsOverload := false
				for sl := lo; sl < hi; sl++ {
					if cal.IsWorkingSlot(sl) {
						hasWorkInWeek = true
						if slotLoads[sl-winStartSlot] > warnThresholdPct {
							hitsOverload = true
						}
					}
				}
				if !hasWorkInWeek {
					continue
				}
				weekTasks = append(weekTasks, a.task)
				if hitsOverload {
					colliding = append(colliding, a.task)
				}
			}
			sort.Slice(weekTasks, func(i, j int) bool {
				if weekTasks[i].ProjectCode != weekTasks[j].ProjectCode {
					return weekTasks[i].ProjectCode < weekTasks[j].ProjectCode
				}
				return weekTasks[i].TaskID < weekTasks[j].TaskID
			})

			isOver := cellPeak > warnThresholdPct
			if isOver {
				memberOverloadedWeeks++
				summary.OverloadedCellCount++
			}
			if cellPeak > memberPeak {
				memberPeak = cellPeak
			}
			cells[wIdx] = CrossWorkloadWeekCell{
				WeekStart:           b.WeekStart,
				PeakLoadPct:         cellPeak,
				AvgLoadPct:          avgLoad,
				OverloadedSlotCount: overSlots,
				IsOverloaded:        isOver,
				Tasks:               weekTasks,
				CollidingTasks:      colliding,
			}
		}

		uInfo := users[uid]
		uName := uInfo.Name
		if uName == "" {
			uName = uid
		}
		uColor := uInfo.AvatarColor
		if uColor == "" {
			uColor = "#4F46E5"
		}

		if memberOverloadedWeeks > 0 {
			summary.OverloadedMemberCount++
		}
		if memberPeak > summary.PeakLoadPct {
			summary.PeakLoadPct = memberPeak
		}

		memberRows = append(memberRows, CrossMemberWorkloadRow{
			UserID:           uid,
			UserName:         uName,
			AvatarColor:      uColor,
			PeakLoadPct:      memberPeak,
			OverloadedWeeks:  memberOverloadedWeeks,
			ActiveProjectCnt: len(activePrjs),
			Cells:            cells,
		})
	}

	// Sort overloaded & heaviest-loaded members to the top for immediate executive visibility.
	sort.Slice(memberRows, func(i, j int) bool {
		if memberRows[i].OverloadedWeeks != memberRows[j].OverloadedWeeks {
			return memberRows[i].OverloadedWeeks > memberRows[j].OverloadedWeeks
		}
		if memberRows[i].PeakLoadPct != memberRows[j].PeakLoadPct {
			return memberRows[i].PeakLoadPct > memberRows[j].PeakLoadPct
		}
		return memberRows[i].UserName < memberRows[j].UserName
	})

	summary.MemberCount = len(memberRows)

	return &CrossProjectWorkloadDTO{
		WorkspaceID:      workspaceID,
		PortfolioID:      portfolioID,
		WarnThresholdPct: warnThresholdPct,
		StartDate:        buckets[0].WeekStart,
		EndDate:          buckets[weeks-1].WeekEnd,
		Weeks:            buckets,
		Members:          memberRows,
		Summary:          summary,
	}, nil
}

func (s *Service) resolveMondayDayIdx(rawDate string) (int, error) {
	trimmed := strings.TrimSpace(rawDate)
	var dayIdx int
	if trimmed == "" {
		dayIdx = s.currentEvalSlot() >> 1
	} else {
		parsed, err := cpm.ParseISODateToDayIdx(trimmed)
		if err != nil {
			return 0, errs.New(CodeInvalidInput, http.StatusUnprocessableEntity, "INVALID_START_DATE", "起始日期格式须为 YYYY-MM-DD")
		}
		dayIdx = parsed
	}
	// Snap back to Monday: WeekdayOfDayIdx returns 0=Sun, 1=Mon .. 6=Sat.
	wd := cpm.WeekdayOfDayIdx(dayIdx)
	offset := (wd + 6) % 7
	monday := dayIdx - offset
	if monday < 0 {
		monday = 0
	}
	return monday, nil
}
