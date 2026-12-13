package project

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
)

// SortTasksPreOrderWBS orders tasks in deterministic WBS pre-order traversal (siblings sorted by COLLATE "C" SortKey ASC).
func SortTasksPreOrderWBS(tasks []*Task) []*Task {
	if len(tasks) <= 1 {
		return slices.Clone(tasks)
	}
	byID := make(map[string]*Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	var roots []*Task
	children := make(map[string][]*Task)
	for _, t := range tasks {
		if t.ParentTaskID == nil || *t.ParentTaskID == "" || byID[*t.ParentTaskID] == nil {
			roots = append(roots, t)
		} else {
			pID := *t.ParentTaskID
			children[pID] = append(children[pID], t)
		}
	}
	cmpSibling := func(a, b *Task) int {
		if c := strings.Compare(a.SortKey, b.SortKey); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	}
	slices.SortFunc(roots, cmpSibling)
	for k := range children {
		slices.SortFunc(children[k], cmpSibling)
	}

	ordered := make([]*Task, 0, len(tasks))
	var dfs func(node *Task, depth int)
	dfs = func(node *Task, depth int) {
		node.WBSDepth = depth
		ordered = append(ordered, node)
		for _, child := range children[node.ID] {
			dfs(child, depth+1)
		}
	}
	for _, r := range roots {
		dfs(r, 1)
	}
	return ordered
}

// RollupWBS performs bottom-up post-order aggregation (depth 5 -> 1) of summary task slot envelopes,
// working durations, pure-integer weighted progress percentages, and derived summary statuses,
// returning the top-level weighted project progress percentage (0..100) per D02 §6.2.
func RollupWBS(tasks []*Task, cal *cpm.BitsetCalendar) int {
	if len(tasks) == 0 {
		return 0
	}
	childrenMap := make(map[string][]*Task)
	for _, t := range tasks {
		if t.ParentTaskID != nil && *t.ParentTaskID != "" {
			pID := *t.ParentTaskID
			childrenMap[pID] = append(childrenMap[pID], t)
		}
	}

	for depth := 5; depth >= 1; depth-- {
		for _, p := range tasks {
			if p.WBSDepth != depth {
				continue
			}
			kids := childrenMap[p.ID]
			if len(kids) == 0 {
				if p.IsSummary == 1 {
					p.IsSummary = 0
					if p.DurationHalfDays < 1 {
						p.DurationHalfDays = 2
					}
					if p.Status == "" {
						p.Status = StatusTodo
					}
				}
				continue
			}

			p.IsSummary = 1
			p.ConstraintStartSlot = -1
			p.AssigneeID = nil
			p.CompletedAtMs = nil

			activeKids := make([]*Task, 0, len(kids))
			for _, c := range kids {
				if c.Status != StatusCancelled {
					activeKids = append(activeKids, c)
				}
			}
			targetSet := activeKids
			allCancelled := false
			if len(targetSet) == 0 {
				targetSet = kids
				allCancelled = true
			}

			minStart := targetSet[0].StartSlot
			maxEnd := targetSet[0].EndSlot
			var weightedPctSum int64
			var weightSum int64

			for _, c := range targetSet {
				if c.StartSlot < minStart {
					minStart = c.StartSlot
				}
				if c.EndSlot > maxEnd {
					maxEnd = c.EndSlot
				}
				if !allCancelled {
					w := int64(c.DurationHalfDays)
					if w < 1 {
						w = 1 // Zero-duration milestone leaf gets minimum weight 1 to prevent division by zero (D02 C-04).
					}
					weightedPctSum += w * int64(c.ProgressPct)
					weightSum += w
				}
			}

			p.StartSlot = minStart
			p.EndSlot = maxEnd
			if cal != nil {
				p.DurationHalfDays = cal.WorkingSlotsBetween(minStart, maxEnd)
			}
			if allCancelled {
				p.ProgressPct = 0
				p.Status = StatusCancelled
			} else {
				// Pure-integer half-up rounding: (num*2 + den) / (2*den), zero float64 operations!
				p.ProgressPct = int((weightedPctSum*2 + weightSum) / (2 * weightSum))
				p.Status = deriveSummaryStatus(activeKids)
			}
		}
	}

	// Aggregate root-level (wbs_depth == 1) non-cancelled tasks into project.ProgressPct.
	var rootWeightedSum int64
	var rootWeightTotal int64
	for _, t := range tasks {
		if t.WBSDepth == 1 && t.Status != StatusCancelled {
			w := int64(t.DurationHalfDays)
			if w < 1 {
				w = 1
			}
			rootWeightedSum += w * int64(t.ProgressPct)
			rootWeightTotal += w
		}
	}
	if rootWeightTotal == 0 {
		return 0
	}
	return int((rootWeightedSum*2 + rootWeightTotal) / (2 * rootWeightTotal))
}

func deriveSummaryStatus(activeKids []*Task) string {
	allDone := true
	hasBlocked := false
	hasStartedOrDone := false
	hasTodo := false

	for _, c := range activeKids {
		if c.Status != StatusDone {
			allDone = false
		}
		switch c.Status {
		case StatusBlocked:
			hasBlocked = true
		case StatusInProgress, StatusInReview, StatusDone:
			hasStartedOrDone = true
		case StatusTodo:
			hasTodo = true
		}
	}
	if allDone {
		return StatusDone
	}
	if hasBlocked {
		return StatusBlocked
	}
	if hasStartedOrDone {
		return StatusInProgress
	}
	if hasTodo {
		return StatusTodo
	}
	return StatusBacklog
}

// RecomputeMilestones updates predicted_slot and status for all project milestones based on linked active tasks (D02 §3.2 & T-13).
func RecomputeMilestones(milestones []*Milestone, tasks []*Task, currentEvalSlot int) {
	for _, m := range milestones {
		maxEnd := -1
		for _, t := range tasks {
			if t.Status == StatusCancelled || t.MilestoneID == nil || *t.MilestoneID != m.ID {
				continue
			}
			if t.EndSlot > maxEnd {
				maxEnd = t.EndSlot
			}
		}
		if maxEnd < 0 {
			m.PredictedSlot = m.TargetSlot
		} else {
			m.PredictedSlot = maxEnd
		}
		if m.Status == MilestoneAchieved {
			continue
		}
		if currentEvalSlot > 0 && currentEvalSlot > m.TargetSlot {
			m.Status = MilestoneOverdue
		} else if m.PredictedSlot > m.TargetSlot {
			m.Status = MilestoneAtRisk
		} else {
			m.Status = MilestoneUpcoming
		}
	}
}

// BaselineSnapshotBlob is the compact columnar JSON stored in `phg_baselines.snapshot_json` (D02 §4.2 & §6.3).
type BaselineSnapshotBlob struct {
	Tasks      []baselineTaskTuple      `json:"t"`
	Milestones []baselineMilestoneTuple `json:"m"`
}

// ParseBaselineTaskRanges decodes `phg_baselines.snapshot_json` (compact `{"t":[...]}` format) into taskID -> [startSlot, endSlot].
func ParseBaselineTaskRanges(snapshotJSON string) map[string][2]int {
	out := make(map[string][2]int)
	if snapshotJSON == "" {
		return out
	}
	var blob BaselineSnapshotBlob
	if err := json.Unmarshal([]byte(snapshotJSON), &blob); err == nil && len(blob.Tasks) > 0 {
		for _, bt := range blob.Tasks {
			if bt.ID != "" {
				out[bt.ID] = [2]int{bt.StartSlot, bt.EndSlot}
			}
		}
		return out
	}
	// Fallback legacy map format if any external fixture wrote `{"tasks":{...}}`
	var legacy struct {
		Tasks map[string]struct {
			StartSlot int `json:"startSlot"`
			EndSlot   int `json:"endSlot"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(snapshotJSON), &legacy); err == nil {
		for tid, r := range legacy.Tasks {
			out[tid] = [2]int{r.StartSlot, r.EndSlot}
		}
	}
	return out
}

type baselineTaskTuple struct {
	ID          string
	StartSlot   int
	EndSlot     int
	DurHalfDays int
	IsCrit      int
	MilestoneID string
	Title       string
	StatusCode  int
	IsSummary   int
}

func (bt baselineTaskTuple) MarshalJSON() ([]byte, error) {
	arr := [9]any{bt.ID, bt.StartSlot, bt.EndSlot, bt.DurHalfDays, bt.IsCrit, bt.MilestoneID, bt.Title, bt.StatusCode, bt.IsSummary}
	return marshalCompactAny(arr)
}

func (bt *baselineTaskTuple) UnmarshalJSON(data []byte) error {
	var raw [9]any
	if err := unmarshalCompactAny(data, &raw); err != nil {
		return err
	}
	bt.ID, _ = raw[0].(string)
	bt.StartSlot = asInt(raw[1])
	bt.EndSlot = asInt(raw[2])
	bt.DurHalfDays = asInt(raw[3])
	bt.IsCrit = asInt(raw[4])
	bt.MilestoneID, _ = raw[5].(string)
	bt.Title, _ = raw[6].(string)
	bt.StatusCode = asInt(raw[7])
	bt.IsSummary = asInt(raw[8])
	return nil
}

type baselineMilestoneTuple struct {
	ID         string
	TargetSlot int
	Name       string
}

func (bm baselineMilestoneTuple) MarshalJSON() ([]byte, error) {
	arr := [3]any{bm.ID, bm.TargetSlot, bm.Name}
	return marshalCompactAny(arr)
}

func (bm *baselineMilestoneTuple) UnmarshalJSON(data []byte) error {
	var raw [3]any
	if err := unmarshalCompactAny(data, &raw); err != nil {
		return err
	}
	bm.ID, _ = raw[0].(string)
	bm.TargetSlot = asInt(raw[1])
	bm.Name, _ = raw[2].(string)
	return nil
}

// ComputeGhostDiffPure calculates the leaf-only Ghost-Diff variance report between a BaselineSnapshotBlob and live state (D02 §6.3).
func ComputeGhostDiffPure(
	bsl BaselineDTO,
	blob BaselineSnapshotBlob,
	currProj ProjectDTO,
	currTasks []*Task,
	currMilestones []*Milestone,
	cal *cpm.BitsetCalendar,
) *BaselineDiffReport {
	report := &BaselineDiffReport{
		BaselineID:         bsl.ID,
		BaselineName:       bsl.Name,
		CapturedRev:        bsl.CapturedRev,
		CurrentRev:         currProj.Rev,
		MilestoneVariances: make([]MilestoneVarianceItem, 0, len(currMilestones)),
		TaskVariances:      make([]TaskVarianceItem, 0, len(currTasks)),
	}
	report.Summary.ProjectEndSlipHalfDays = cal.SignedWorkingSlotsBetween(bsl.ProjectEndSlot, currProj.CalcEndSlot)

	baseMlsMap := make(map[string]baselineMilestoneTuple, len(blob.Milestones))
	for _, bm := range blob.Milestones {
		baseMlsMap[bm.ID] = bm
	}
	for _, cm := range currMilestones {
		bm, ok := baseMlsMap[cm.ID]
		if !ok {
			continue
		}
		slip := cal.SignedWorkingSlotsBetween(bm.TargetSlot, cm.PredictedSlot)
		state := "on_schedule"
		if slip > 0 {
			state = "delayed"
		} else if slip < 0 {
			state = "ahead"
		}
		report.MilestoneVariances = append(report.MilestoneVariances, MilestoneVarianceItem{
			MilestoneID:          cm.ID,
			Name:                 cm.Name,
			BaselineSlot:         bm.TargetSlot,
			CurrentPredictedSlot: cm.PredictedSlot,
			SlipWorkingHalfDays:  slip,
			VarianceState:        state,
		})
	}

	baseTaskMap := make(map[string]baselineTaskTuple, len(blob.Tasks))
	for _, bt := range blob.Tasks {
		baseTaskMap[bt.ID] = bt
	}
	currTaskMap := make(map[string]*Task, len(currTasks))
	for _, ct := range currTasks {
		currTaskMap[ct.ID] = ct
	}

	cancelledCode := StatusToCode(StatusCancelled)

	// 1. Evaluate current tasks — strictly LEAF tasks only (IsSummary == 0) per D02 §6.3!
	for _, ct := range currTasks {
		if ct.IsSummary == 1 {
			continue
		}
		bt, existedInBase := baseTaskMap[ct.ID]
		currActive := ct.Status != StatusCancelled

		if !existedInBase || bt.StatusCode == cancelledCode {
			if currActive {
				report.Summary.AddedTaskCount++
				report.TaskVariances = append(report.TaskVariances, TaskVarianceItem{
					TaskID:           ct.ID,
					Title:            ct.Title,
					CurrentStartSlot: ct.StartSlot,
					CurrentEndSlot:   ct.EndSlot,
					IsCritical:       ct.IsCritical == 1,
					VarianceState:    "added",
				})
			}
			continue
		}

		// Existed in baseline and was active in baseline:
		if !currActive {
			// Active leaf in baseline -> now cancelled: count as removed!
			if bt.IsSummary == 0 {
				report.Summary.RemovedTaskCount++
				report.TaskVariances = append(report.TaskVariances, TaskVarianceItem{
					TaskID:            ct.ID,
					Title:             ct.Title,
					BaselineStartSlot: bt.StartSlot,
					BaselineEndSlot:   bt.EndSlot,
					VarianceState:     "removed",
				})
			}
			continue
		}

		startDelta := cal.SignedWorkingSlotsBetween(bt.StartSlot, ct.StartSlot)
		endDelta := cal.SignedWorkingSlotsBetween(bt.EndSlot, ct.EndSlot)
		durDelta := ct.DurationHalfDays - bt.DurHalfDays
		state := "on_schedule"
		if endDelta < 0 {
			state = "ahead"
			report.Summary.AheadTaskCount++
		} else if endDelta > 0 {
			report.Summary.DelayedTaskCount++
			if ct.IsCritical == 1 {
				state = "critical_delayed"
				report.Summary.CriticalDelayedCount++
			} else {
				state = "delayed"
			}
		}
		report.TaskVariances = append(report.TaskVariances, TaskVarianceItem{
			TaskID:                ct.ID,
			Title:                 ct.Title,
			BaselineStartSlot:     bt.StartSlot,
			BaselineEndSlot:       bt.EndSlot,
			CurrentStartSlot:      ct.StartSlot,
			CurrentEndSlot:        ct.EndSlot,
			StartDeltaHalfDays:    startDelta,
			EndDeltaHalfDays:      endDelta,
			DurationDeltaHalfDays: durDelta,
			IsCritical:            ct.IsCritical == 1,
			VarianceState:         state,
		})
	}

	// 2. Check physically deleted tasks: ONLY baseline-active LEAF tasks (IsSummary == 0 && StatusCode != cancelled) count as removed!
	for _, bt := range blob.Tasks {
		if _, stillExists := currTaskMap[bt.ID]; stillExists {
			continue
		}
		if bt.IsSummary == 0 && bt.StatusCode != cancelledCode {
			report.Summary.RemovedTaskCount++
			report.TaskVariances = append(report.TaskVariances, TaskVarianceItem{
				TaskID:            bt.ID,
				Title:             bt.Title,
				BaselineStartSlot: bt.StartSlot,
				BaselineEndSlot:   bt.EndSlot,
				VarianceState:     "removed",
			})
		}
	}

	return report
}

// ComputeWorkloadHeatmapPure aggregates per-member half-day parallel workload using a 1D difference array
// and masks non-working weekend/holiday slots to 0% so holidays never trigger false collision alerts (D02 §6.4 & T-08).
func ComputeWorkloadHeatmapPure(
	tasks []*Task,
	userNames map[string]string,
	cal *cpm.BitsetCalendar,
	fromSlot, toSlot int,
	warnThresholdPct int,
) *WorkloadReport {
	if warnThresholdPct <= 0 {
		warnThresholdPct = 100
	}
	windowLen := toSlot - fromSlot
	type memberAcc struct {
		diff       []int32
		tasksInWin []*Task
	}
	accByUser := make(map[string]*memberAcc)
	var userOrder []string

	for _, t := range tasks {
		if t.IsSummary == 1 || t.AssigneeID == nil || *t.AssigneeID == "" {
			continue
		}
		if t.Status == StatusDone || t.Status == StatusCancelled || t.DurationHalfDays == 0 {
			continue
		}
		lo := max(t.StartSlot, fromSlot)
		hi := min(t.EndSlot, toSlot)
		if lo >= hi {
			continue
		}
		uid := *t.AssigneeID
		acc, ok := accByUser[uid]
		if !ok {
			acc = &memberAcc{diff: make([]int32, windowLen+1)}
			accByUser[uid] = acc
			userOrder = append(userOrder, uid)
		}
		alloc := t.AllocationPct
		if alloc <= 0 {
			alloc = 100
		}
		acc.diff[lo-fromSlot] += int32(alloc)
		acc.diff[hi-fromSlot] -= int32(alloc)
		acc.tasksInWin = append(acc.tasksInWin, t)
	}
	slices.Sort(userOrder)

	report := &WorkloadReport{
		FromSlot:         fromSlot,
		ToSlot:           toSlot,
		WarnThresholdPct: warnThresholdPct,
		Members:          make([]MemberWorkload, 0, len(userOrder)),
	}

	for _, uid := range userOrder {
		acc := accByUser[uid]
		loads := make([]int, windowLen)
		running := int32(0)
		peak := 0
		overloaded := 0

		for i := 0; i < windowLen; i++ {
			running += acc.diff[i]
			slot := fromSlot + i
			if !cal.IsWorkingSlot(slot) {
				loads[i] = 0 // Non-working holiday/weekend slots strictly carry 0% load!
				continue
			}
			val := int(running)
			loads[i] = val
			if val > peak {
				peak = val
			}
			if val > warnThresholdPct {
				overloaded++
			}
		}

		collisions := extractOverloadSpans(acc.tasksInWin, loads, fromSlot, warnThresholdPct)
		uName := userNames[uid]
		if uName == "" {
			uName = uid
		}
		report.Members = append(report.Members, MemberWorkload{
			UserID:              uid,
			UserName:            uName,
			PeakLoadPct:         peak,
			OverloadedSlotCount: overloaded,
			SlotLoads:           loads,
			Collisions:          collisions,
		})
	}
	return report
}

func extractOverloadSpans(tasks []*Task, loads []int, fromSlot, warnThreshold int) []CollisionSpan {
	var spans []CollisionSpan
	n := len(loads)
	i := 0
	for i < n {
		if loads[i] <= warnThreshold {
			i++
			continue
		}
		startIdx := i
		spanPeak := loads[i]
		for i < n && loads[i] > warnThreshold {
			if loads[i] > spanPeak {
				spanPeak = loads[i]
			}
			i++
		}
		sSlot := fromSlot + startIdx
		eSlot := fromSlot + i
		var ids []string
		for _, t := range tasks {
			if t.EndSlot > sSlot && t.StartSlot < eSlot {
				ids = append(ids, t.ID)
			}
		}
		spans = append(spans, CollisionSpan{
			FromSlot: sSlot,
			ToSlot:   eSlot,
			LoadPct:  spanPeak,
			TaskIDs:  ids,
		})
	}
	return spans
}
