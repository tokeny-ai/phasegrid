package cpm

import (
	"fmt"
	"slices"
)

// Frozen 8-dimensional RiskRadar rule codes per D03 §6.6 & D06 §6.1.2.
const (
	RuleCriticalBottleneck    = "RISK_CRITICAL_BOTTLENECK"
	RuleMilestoneInversion    = "RISK_MILESTONE_INVERSION"
	RuleDanglingLogic         = "RISK_DANGLING_LOGIC"
	RuleAssigneeCollision     = "RISK_ASSIGNEE_COLLISION"
	RuleOverdueStalled        = "RISK_OVERDUE_STALLED"
	RuleNearCriticalDensity   = "RISK_NEAR_CRITICAL_DENSITY"
	RuleHighLeadOrLongLag     = "RISK_HIGH_LEAD_OR_LONG_LAG"
	RuleUnassignedOrGiantLeaf = "RISK_UNASSIGNED_OR_GIANT_LEAF"

	// Semantic aliases for ergonomic cross-reference.
	RuleMilestoneInverted = RuleMilestoneInversion
	RuleDanglingOpenEnd   = RuleDanglingLogic
	RuleAssigneeOverload  = RuleAssigneeCollision
	RuleBlockedOnCritical = RuleOverdueStalled
	RuleSummaryDeepNest   = RuleNearCriticalDensity
	RuleLongLagFragility  = RuleHighLeadOrLongLag
)

// Risk severities & project health statuses.
const (
	SeverityCritical = "critical"
	SeverityHigh     = "high"
	SeverityMedium   = "medium"
	SeverityLow      = "low"

	HealthOnTrack  = "on_track"
	HealthAtRisk   = "at_risk"
	HealthOffTrack = "off_track"
)

// RiskTaskInput provides solved task metadata to AuditProjectRisks.
type RiskTaskInput struct {
	ID                  string
	Title               string
	ParentID            string
	MilestoneID         string
	WBSDepth            int
	IsSummary           bool
	Status              string
	AssigneeID          string
	AssigneeName        string
	AllocationPct       int
	DurationHalfDays    int
	ConstraintStartSlot int
	StartSlot           int
	EndSlot             int
	TotalFloatHalfDays  int
	FreeFloatHalfDays   int
	IsCritical          bool
	ProgressPct         int
}

// RiskMilestoneInput provides milestone metadata to AuditProjectRisks.
type RiskMilestoneInput struct {
	ID         string
	Name       string
	TargetSlot int
	Status     string // upcoming | achieved | at_risk | overdue
}

// RiskAuditInput encapsulates all pure-memory inputs for the 8-dimensional RiskRadar audit.
type RiskAuditInput struct {
	ProjectID        string
	EvaluatedRev     int64
	EvalSlot         int // Explicit caller-provided current half-day slot (never calls time.Now!)
	WarnThresholdPct int // Defaults to 100 when <= 0
	Calendar         *BitsetCalendar
	Tasks            []RiskTaskInput
	Deps             []DependencyEdge
	Milestones       []RiskMilestoneInput
}

// SeverityCounts tallies findings by severity class.
type SeverityCounts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
}

// RiskFinding represents a single deterministic risk diagnosis item.
type RiskFinding struct {
	RuleCode       string         `json:"ruleCode"`
	Dimension      int            `json:"dimension"`
	Severity       string         `json:"severity"`
	Title          string         `json:"title"`
	TargetIDs      []string       `json:"targetIds"`
	Metrics        map[string]any `json:"metrics,omitempty"`
	Recommendation string         `json:"recommendation"`
}

// RiskAuditReport is the deterministic output of AuditProjectRisks (D03 §5.2.4 & §6.6).
type RiskAuditReport struct {
	ProjectID       string         `json:"projectId"`
	EvaluatedRev    int64          `json:"evaluatedRev"`
	EvalSlot        int            `json:"evalSlot"`
	HealthScore     int            `json:"healthScore"`
	HealthStatus    string         `json:"healthStatus"`
	DimensionCounts SeverityCounts `json:"dimensionCounts"`
	Risks           []RiskFinding  `json:"risks"`
}

// AuditProjectRisks executes the zero-Key 8-dimensional deterministic schedule risk audit (D03 §6.6).
func AuditProjectRisks(in RiskAuditInput) RiskAuditReport {
	cal := in.Calendar
	if cal == nil {
		cal = MustCompileDefaultChinaCalendar()
	}
	warnThreshold := in.WarnThresholdPct
	if warnThreshold <= 0 {
		warnThreshold = 100
	}

	report := RiskAuditReport{
		ProjectID:    in.ProjectID,
		EvaluatedRev: in.EvaluatedRev,
		EvalSlot:     in.EvalSlot,
		HealthScore:  100,
		HealthStatus: HealthOnTrack,
		Risks:        make([]RiskFinding, 0, 8),
	}
	if len(in.Tasks) == 0 {
		return report
	}

	taskIdxByID := make(map[string]int, len(in.Tasks))
	activeLeaves := make([]int, 0, len(in.Tasks))
	openLeaves := make([]int, 0, len(in.Tasks))
	projMinStart := MaxSlots
	projMaxEnd := 0

	for i := range in.Tasks {
		t := &in.Tasks[i]
		taskIdxByID[t.ID] = i
		if t.IsSummary || t.Status == "cancelled" {
			continue
		}
		activeLeaves = append(activeLeaves, i)
		if t.StartSlot < projMinStart {
			projMinStart = t.StartSlot
		}
		if t.EndSlot > projMaxEnd {
			projMaxEnd = t.EndSlot
		}
		if t.Status != "done" {
			openLeaves = append(openLeaves, i)
		}
	}
	if len(activeLeaves) == 0 {
		return report
	}

	projectWorkHalfDays := max(1, cal.WorkingSlotsBetween(projMinStart, projMaxEnd))

	inDeg := make([]int, len(in.Tasks))
	outDeg := make([]int, len(in.Tasks))
	for i := range in.Deps {
		d := &in.Deps[i]
		uIdx, okU := taskIdxByID[d.PredTaskID]
		vIdx, okV := taskIdxByID[d.SuccTaskID]
		if !okU || !okV {
			continue
		}
		if in.Tasks[uIdx].Status == "cancelled" || in.Tasks[vIdx].Status == "cancelled" {
			continue
		}
		outDeg[uIdx]++
		inDeg[vIdx]++
	}

	totalPenalty := 0
	hasCriticalD2OrD5 := false

	// =========================================================================
	// D1: RISK_CRITICAL_BOTTLENECK (-8 / item, cap -16)
	// =========================================================================
	d1Penalty := 0
	longCritThresh := max(10, (projectWorkHalfDays*20)/100)
	veryLongCritThresh := max(14, (projectWorkHalfDays*35)/100)
	for _, idx := range openLeaves {
		t := &in.Tasks[idx]
		if !t.IsCritical {
			continue
		}
		od := outDeg[idx]
		if od >= 3 || t.DurationHalfDays > longCritThresh {
			sev := SeverityHigh
			if od >= 5 || t.DurationHalfDays > veryLongCritThresh {
				sev = SeverityCritical
			}
			report.Risks = append(report.Risks, RiskFinding{
				RuleCode:  RuleCriticalBottleneck,
				Dimension: 1,
				Severity:  sev,
				Title:     fmt.Sprintf("关键路径咽喉任务「%s」存在高扇出或长工期瓶颈", t.Title),
				TargetIDs: []string{t.ID},
				Metrics: map[string]any{
					"outDegree":           od,
					"durationHalfDays":    t.DurationHalfDays,
					"projectWorkHalfDays": projectWorkHalfDays,
				},
				Recommendation: "建议拆分为 ≤ 5 个工作日的子工作包，或将部分串行 FS 后继调整为带正延隔的 SS 分段并行。",
			})
			d1Penalty = min(16, d1Penalty+8)
		}
	}
	totalPenalty += d1Penalty

	// =========================================================================
	// D2: RISK_MILESTONE_INVERSION (-15 / item, cap -30, critical -> off_track)
	// =========================================================================
	d2Penalty := 0
	for _, m := range in.Milestones {
		if m.Status == "achieved" {
			continue
		}
		predictedSlot := m.TargetSlot
		var maxDriverID string
		hasLinked := false
		for _, idx := range activeLeaves {
			t := &in.Tasks[idx]
			if t.MilestoneID == m.ID {
				if !hasLinked || t.EndSlot > predictedSlot {
					if !hasLinked {
						predictedSlot = t.EndSlot
					} else {
						predictedSlot = max(predictedSlot, t.EndSlot)
					}
					maxDriverID = t.ID
				}
				hasLinked = true
			}
		}
		if predictedSlot > m.TargetSlot || in.EvalSlot > m.TargetSlot {
			slip := max(0, cal.WorkingSlotsBetween(m.TargetSlot, predictedSlot))
			sev := SeverityHigh
			if in.EvalSlot > m.TargetSlot || slip >= 6 {
				sev = SeverityCritical
				hasCriticalD2OrD5 = true
			}
			targets := []string{m.ID}
			if maxDriverID != "" {
				targets = append(targets, maxDriverID)
			}
			report.Risks = append(report.Risks, RiskFinding{
				RuleCode:  RuleMilestoneInversion,
				Dimension: 2,
				Severity:  sev,
				Title:     fmt.Sprintf("里程碑「%s」预计延期 %.1f 个工作日", m.Name, float64(slip)/2.0),
				TargetIDs: targets,
				Metrics: map[string]any{
					"targetSlot":          m.TargetSlot,
					"predictedSlot":       predictedSlot,
					"slipWorkingHalfDays": slip,
				},
				Recommendation: "建议压缩关联关键路径任务工期，或将部分串行前置工作调整为 SS 并行推进。",
			})
			d2Penalty = min(30, d2Penalty+15)
		}
	}
	totalPenalty += d2Penalty

	// =========================================================================
	// D3: RISK_DANGLING_LOGIC (-4 / cluster, cap -12; activeLeaves >= 5)
	// =========================================================================
	if len(activeLeaves) >= 5 {
		var danglingIDs []string
		for _, idx := range activeLeaves {
			t := &in.Tasks[idx]
			noPred := t.StartSlot > projMinStart && inDeg[idx] == 0 && t.ConstraintStartSlot == -1
			// Note: tasks starting at projMinStart without predecessors beyond the first kickoff are also checked if neither pred nor succ exists.
			isolatedStart := idx != activeLeaves[0] && inDeg[idx] == 0 && t.ConstraintStartSlot == -1
			noSucc := t.EndSlot < projMaxEnd && outDeg[idx] == 0 && t.MilestoneID == ""
			if noPred || isolatedStart || noSucc {
				danglingIDs = append(danglingIDs, t.ID)
			}
		}
		if len(danglingIDs) > 0 {
			sev := SeverityLow
			if len(danglingIDs)*5 > len(activeLeaves) { // > 20%
				sev = SeverityMedium
			}
			clusters := max(1, (len(danglingIDs)+2)/3)
			d3Penalty := min(12, clusters*4)
			totalPenalty += d3Penalty
			report.Risks = append(report.Risks, RiskFinding{
				RuleCode:  RuleDanglingLogic,
				Dimension: 3,
				Severity:  sev,
				Title:     fmt.Sprintf("检出 %d 项前驱或后继断头悬空叶任务，可能导致浮动时间虚高", len(danglingIDs)),
				TargetIDs: danglingIDs,
				Metrics: map[string]any{
					"danglingCount":   len(danglingIDs),
					"activeLeafCount": len(activeLeaves),
				},
				Recommendation: "建议为断头任务补齐真实收敛依赖边或绑定阶段里程碑，确保延期连锁影响可被关键路径捕获。",
			})
		}
	}

	// =========================================================================
	// D4: RISK_ASSIGNEE_COLLISION (-8 / person, cap -20)
	// =========================================================================
	winStart := clampInt(max(in.EvalSlot, projMinStart), 0, MaxSlots)
	winEnd := clampInt(projMaxEnd, winStart, MaxSlots)
	if winEnd > winStart {
		winLen := winEnd - winStart
		type memberBucket struct {
			name  string
			diff  []int32
			tasks []int
		}
		byUser := make(map[string]*memberBucket)
		var userOrder []string
		for _, idx := range openLeaves {
			t := &in.Tasks[idx]
			if t.AssigneeID == "" || t.DurationHalfDays == 0 {
				continue
			}
			lo := max(t.StartSlot, winStart)
			hi := min(t.EndSlot, winEnd)
			if lo >= hi {
				continue
			}
			mb, ok := byUser[t.AssigneeID]
			if !ok {
				mb = &memberBucket{name: t.AssigneeName, diff: make([]int32, winLen+1)}
				if mb.name == "" {
					mb.name = t.AssigneeID
				}
				byUser[t.AssigneeID] = mb
				userOrder = append(userOrder, t.AssigneeID)
			}
			alloc := t.AllocationPct
			if alloc <= 0 {
				alloc = 100
			}
			mb.diff[lo-winStart] += int32(alloc)
			mb.diff[hi-winStart] -= int32(alloc)
			mb.tasks = append(mb.tasks, idx)
		}
		slices.Sort(userOrder)
		d4Penalty := 0
		for _, uid := range userOrder {
			mb := byUser[uid]
			running := int32(0)
			consec := 0
			maxConsec := 0
			peak := 0
			firstCollSlot, lastCollSlot := -1, -1
			for i := 0; i < winLen; i++ {
				running += mb.diff[i]
				slot := winStart + i
				if !cal.IsWorkingSlot(slot) {
					continue
				}
				val := int(running)
				if val > warnThreshold {
					consec++
					if firstCollSlot < 0 {
						firstCollSlot = slot
					}
					lastCollSlot = slot + 1
					if consec > maxConsec {
						maxConsec = consec
					}
					if val > peak {
						peak = val
					}
				} else {
					consec = 0
				}
			}
			if maxConsec >= 2 {
				touchesCrit := 0
				targets := []string{uid}
				for _, tIdx := range mb.tasks {
					tk := &in.Tasks[tIdx]
					if tk.EndSlot > firstCollSlot && tk.StartSlot < lastCollSlot {
						targets = append(targets, tk.ID)
						if tk.IsCritical {
							touchesCrit = 1
						}
					}
				}
				sev := SeverityMedium
				if touchesCrit == 1 || peak >= 200 {
					sev = SeverityHigh
				}
				report.Risks = append(report.Risks, RiskFinding{
					RuleCode:  RuleAssigneeCollision,
					Dimension: 4,
					Severity:  sev,
					Title:     fmt.Sprintf("负责人「%s」存在连续 %.1f 个工作日 %d%% 超载撞期", mb.name, float64(maxConsec)/2.0, peak),
					TargetIDs: targets,
					Metrics: map[string]any{
						"fromSlot":            firstCollSlot,
						"toSlot":              lastCollSlot,
						"peakLoadPct":         peak,
						"touchesCriticalPath": touchesCrit,
					},
					Recommendation: "建议将具备正浮动时间的非关键并行任务错峰平移或转交其他成员，或补充 FS 串行依赖。",
				})
				d4Penalty = min(20, d4Penalty+8)
			}
		}
		totalPenalty += d4Penalty
	}

	// =========================================================================
	// D5: RISK_OVERDUE_STALLED (-10 / item, cap -25, critical -> off_track)
	// =========================================================================
	d5Penalty := 0
	for _, idx := range openLeaves {
		t := &in.Tasks[idx]
		overdue := t.EndSlot <= in.EvalSlot
		blocked := t.Status == "blocked"
		lagging := false
		if !overdue && t.StartSlot < in.EvalSlot && t.DurationHalfDays > 0 {
			elapsed := cal.WorkingSlotsBetween(t.StartSlot, min(in.EvalSlot, t.EndSlot))
			// elapsed/dur - pct/100 >= 0.35  <=>  elapsed*100 - pct*dur >= 35*dur (pure integer arithmetic!)
			if elapsed*100-t.ProgressPct*t.DurationHalfDays >= 35*t.DurationHalfDays {
				lagging = true
			}
		}
		if overdue || blocked || lagging {
			sev := SeverityMedium
			if t.IsCritical {
				sev = SeverityCritical
				hasCriticalD2OrD5 = true
			} else if overdue || blocked {
				sev = SeverityHigh
			}
			report.Risks = append(report.Risks, RiskFinding{
				RuleCode:  RuleOverdueStalled,
				Dimension: 5,
				Severity:  sev,
				Title:     fmt.Sprintf("任务「%s」处于逾期、外部阻塞或进度严重滞后状态", t.Title),
				TargetIDs: []string{t.ID},
				Metrics: map[string]any{
					"status":      t.Status,
					"endSlot":     t.EndSlot,
					"evalSlot":    in.EvalSlot,
					"progressPct": t.ProgressPct,
					"isCritical":  t.IsCritical,
				},
				Recommendation: "建议立即排查阻塞卡点，若确需顺延请更新剩余工期以便重算下游里程碑影响面。",
			})
			d5Penalty = min(25, d5Penalty+10)
		}
	}
	totalPenalty += d5Penalty

	// =========================================================================
	// D6: RISK_NEAR_CRITICAL_DENSITY (-8 when near-critical ratio > 25%)
	// =========================================================================
	if len(openLeaves) > 0 {
		var nearCritIDs []string
		for _, idx := range openLeaves {
			t := &in.Tasks[idx]
			if t.TotalFloatHalfDays > 0 && t.TotalFloatHalfDays <= 4 {
				nearCritIDs = append(nearCritIDs, t.ID)
			}
		}
		if len(nearCritIDs)*4 > len(openLeaves) { // > 25%
			sev := SeverityMedium
			if len(nearCritIDs)*10 > len(openLeaves)*4 { // > 40%
				sev = SeverityHigh
			}
			totalPenalty += 8
			report.Risks = append(report.Risks, RiskFinding{
				RuleCode:  RuleNearCriticalDensity,
				Dimension: 6,
				Severity:  sev,
				Title:     fmt.Sprintf("次关键任务密集度高达 %d%%（%d/%d 项缓冲 ≤ 2.0 工作日）", (len(nearCritIDs)*100)/len(openLeaves), len(nearCritIDs), len(openLeaves)),
				TargetIDs: nearCritIDs,
				Metrics: map[string]any{
					"nearCriticalCount": len(nearCritIDs),
					"openLeafCount":     len(openLeaves),
				},
				Recommendation: "多条并行支线浮动缓冲不足 2 个工作日，任一支线轻微抖动将引发关键路径易主，建议重点盯防次关键链路。",
			})
		}
	}

	// =========================================================================
	// D7: RISK_HIGH_LEAD_OR_LONG_LAG (-3 / item, cap -9)
	// =========================================================================
	d7Penalty := 0
	for i := range in.Deps {
		d := &in.Deps[i]
		uIdx, okU := taskIdxByID[d.PredTaskID]
		vIdx, okV := taskIdxByID[d.SuccTaskID]
		if !okU || !okV {
			continue
		}
		u := &in.Tasks[uIdx]
		v := &in.Tasks[vIdx]
		if u.Status == "cancelled" || v.Status == "cancelled" {
			continue
		}
		aggressiveLead := d.LagHalfDays < 0 && (-d.LagHalfDays) >= (u.DurationHalfDays+1)/2
		longWaitLag := d.LagHalfDays > 20
		if aggressiveLead || longWaitLag {
			sev := SeverityLow
			if aggressiveLead && (u.IsCritical || v.IsCritical) {
				sev = SeverityMedium
			}
			report.Risks = append(report.Risks, RiskFinding{
				RuleCode:  RuleHighLeadOrLongLag,
				Dimension: 7,
				Severity:  sev,
				Title:     fmt.Sprintf("依赖连线「%s -> %s」包含激进负提前量或超长纯等待延隔 (%d 半天)", u.Title, v.Title, d.LagHalfDays),
				TargetIDs: []string{d.ID, u.ID, v.ID},
				Metrics: map[string]any{
					"depType":     d.Type,
					"lagHalfDays": d.LagHalfDays,
				},
				Recommendation: "建议减少过大的负延隔重叠以降低返工风险，或将超过 10 个工作日的黑盒等待拆解为显式外部审批/跟进任务。",
			})
			d7Penalty = min(9, d7Penalty+3)
		}
	}
	totalPenalty += d7Penalty

	// =========================================================================
	// D8: RISK_UNASSIGNED_OR_GIANT_LEAF (-5 / item, cap -15)
	// =========================================================================
	d8Penalty := 0
	for _, idx := range openLeaves {
		t := &in.Tasks[idx]
		unassignedUrgent := t.AssigneeID == "" && (t.IsCritical || (t.StartSlot-in.EvalSlot) <= 10)
		giantLeaf := t.DurationHalfDays > 30
		if unassignedUrgent || giantLeaf {
			sev := SeverityMedium
			if unassignedUrgent && t.IsCritical {
				sev = SeverityHigh
			}
			report.Risks = append(report.Risks, RiskFinding{
				RuleCode:  RuleUnassignedOrGiantLeaf,
				Dimension: 8,
				Severity:  sev,
				Title:     fmt.Sprintf("叶任务「%s」存在关键/临期无人认领或超长工期黑盒风险", t.Title),
				TargetIDs: []string{t.ID},
				Metrics: map[string]any{
					"unassigned":       t.AssigneeID == "",
					"durationHalfDays": t.DurationHalfDays,
					"isCritical":       t.IsCritical,
				},
				Recommendation: "建议立即为关键或 5 个工作日内启动的任务指派第一责任人，并将超过 15 个工作日的巨石叶任务进一步做 WBS 拆解。",
			})
			d8Penalty = min(15, d8Penalty+5)
		}
	}
	totalPenalty += d8Penalty

	// Tally severities and synthesize HealthScore & HealthStatus per D03 §6.6.
	for i := range report.Risks {
		switch report.Risks[i].Severity {
		case SeverityCritical:
			report.DimensionCounts.Critical++
		case SeverityHigh:
			report.DimensionCounts.High++
		case SeverityMedium:
			report.DimensionCounts.Medium++
		case SeverityLow:
			report.DimensionCounts.Low++
		}
	}

	score := clampInt(100-totalPenalty, 0, 100)
	if hasCriticalD2OrD5 {
		if score > 49 {
			score = 49
		}
		report.HealthStatus = HealthOffTrack
	} else if score >= 80 {
		report.HealthStatus = HealthOnTrack
	} else if score >= 50 {
		report.HealthStatus = HealthAtRisk
	} else {
		report.HealthStatus = HealthOffTrack
	}
	report.HealthScore = score
	return report
}
