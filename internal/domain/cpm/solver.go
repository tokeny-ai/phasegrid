package cpm

import (
	"math"
	"sync"
)

// Dependency link types frozen by PHG-DOC-03 §4.2 & D03 §3.3.
type DepType string

const (
	DepFS DepType = "FS"
	DepSS DepType = "SS"
	DepFF DepType = "FF"
	DepSF DepType = "SF"
)

// DependencyEdge is the string-ID dependency value object shared with collab/portal layers.
type DependencyEdge struct {
	ID          string  `json:"id"`
	PredTaskID  string  `json:"predTaskId"`
	SuccTaskID  string  `json:"succTaskId"`
	Type        DepType `json:"depType"`
	LagHalfDays int     `json:"lagHalfDays"`
}

// TaskNodeInput describes a task node in the flat arena passed to ValidateAndSolve.
type TaskNodeInput struct {
	ID                  string
	ParentIdx           int   // -1 for root task
	ChildIndices        []int // Optional; automatically populated from ParentIdx if nil
	WBSDepth            int   // 1..5; automatically derived from ParentIdx if <= 0
	DurationHalfDays    int   // >= 0 working half-days (ignored for summary tasks)
	ConstraintStartSlot int   // -1 = none, >= 0 = SNET anchor slot
	Status              string
	PrevStartSlot       int // Optional preserved slot for cancelled task
	PrevEndSlot         int
}

// DependencyEdgeInput describes a directed dependency edge between two arena task indices.
type DependencyEdgeInput struct {
	ID          string
	PredIdx     int
	SuccIdx     int
	Type        DepType
	LagHalfDays int
}

// SolverInput encapsulates all pure-memory inputs for deterministic CPM solving.
type SolverInput struct {
	Calendar        *BitsetCalendar
	AnchorStartSlot int
	Tasks           []TaskNodeInput
	Deps            []DependencyEdgeInput
}

// SolvedTask contains the authoritative CPM forward/backward pass output for a single task.
type SolvedTask struct {
	ID                  string `json:"id"`
	IsSummary           bool   `json:"isSummary"`
	IsCancelled         bool   `json:"isCancelled"`
	ConstraintStartSlot int    `json:"constraintStartSlot"`
	StartSlot           int    `json:"startSlot"`
	EndSlot             int    `json:"endSlot"`
	LSSlot              int    `json:"lsSlot"`
	LFSlot              int    `json:"lfSlot"`
	DurationHalfDays    int    `json:"durationHalfDays"`
	TotalFloatHalfDays  int    `json:"totalFloatHalfDays"`
	FreeFloatHalfDays   int    `json:"freeFloatHalfDays"`
	IsCritical          bool   `json:"isCritical"`
}

// ScheduleResult holds the complete project schedule computed by ValidateAndSolve.
type ScheduleResult struct {
	ProjectStartSlot int          `json:"projectStartSlot"`
	ProjectEndSlot   int          `json:"projectEndSlot"`
	Tasks            []SolvedTask `json:"tasks"`
	CriticalTaskIDs  []string     `json:"criticalTaskIds"`
}

type edgeKind uint8

const (
	edgeInternalLeaf edgeKind = iota
	edgeWBSDown               // In(Parent) -> In(Child)
	edgeWBSUp                 // Out(Child) -> Out(Parent)
	edgeExplicitDep           // Out(Pred)  -> In(Succ)
)

const (
	flagSummary        uint8 = 1 << 0
	flagCancelled      uint8 = 1 << 1
	flagFinishAnchored uint8 = 1 << 2
)

// solverScratch pools contiguous integer arenas so 2,000-task CPM solves incur zero intermediate GC churn (D03 §9.1).
type solverScratch struct {
	int32Arena []int32
	intArena   []int
	flags      []uint8
	adjTo      []int32
	adjKind    []edgeKind
	topo       []int32
}

var scratchPool = sync.Pool{
	New: func() any {
		return &solverScratch{}
	},
}

func acquireScratch(n, m int) *solverScratch {
	sc := scratchPool.Get().(*solverScratch)
	vCount := 2 * n
	totalEdges := 3*n + m + 4

	// int32Arena layout:
	// [0 : n]               childCount
	// [n : 2n+1]            childOffsets
	// [2n+1 : 3n+1]         flatChildren (<= n)
	// [3n+1 : 4n+1]         writeCursorN
	// [4n+1 : 5n+1]         outDepCount
	// [5n+1 : 6n+2]         outDepOffsets
	// [6n+2 : 6n+2+m]       flatOutDeps
	// [6n+2+m : 8n+2+m]     outDegCnt (2n)
	// [8n+2+m : 10n+2+m]    inDeg (2n)
	// [10n+2+m : 12n+3+m]   offsets (2n+1)
	// [12n+3+m : 14n+3+m]   writeCursor2N (2n)
	needI32 := 14*n + m + 8
	if cap(sc.int32Arena) < needI32 {
		sc.int32Arena = make([]int32, needI32)
	} else {
		sc.int32Arena = sc.int32Arena[:needI32]
		clear(sc.int32Arena)
	}

	// intArena layout (10 * n):
	// depths, constraintSlot, esRank, efRank, esSlot, efSlot, effDur, inLS, outLF, ancFinishCap
	needInt := 10 * n
	if cap(sc.intArena) < needInt {
		sc.intArena = make([]int, needInt)
	} else {
		sc.intArena = sc.intArena[:needInt]
		clear(sc.intArena)
	}

	if cap(sc.flags) < n {
		sc.flags = make([]uint8, n)
	} else {
		sc.flags = sc.flags[:n]
		clear(sc.flags)
	}

	if cap(sc.adjTo) < totalEdges {
		sc.adjTo = make([]int32, totalEdges)
	} else {
		sc.adjTo = sc.adjTo[:totalEdges]
	}
	if cap(sc.adjKind) < totalEdges {
		sc.adjKind = make([]edgeKind, totalEdges)
	} else {
		sc.adjKind = sc.adjKind[:totalEdges]
	}
	if cap(sc.topo) < vCount {
		sc.topo = make([]int32, 0, vCount)
	} else {
		sc.topo = sc.topo[:0]
	}
	return sc
}

func releaseScratch(sc *solverScratch) {
	// Cap retained pool buffers at <= 32,768 tasks (~4 MB) so pathological EE 20k spikes don't pin unbounded RAM.
	if cap(sc.intArena) <= 32768*10 {
		scratchPool.Put(sc)
	}
}

// ValidateAndSolve runs the D03 v1.1.0 2N split-node unified DAG check (Kahn + reverse sink peeling
// + shortest cycle extraction) and exact working-rank dual forward/backward CPM pass.
// Pure function: 0 SQL, 0 HTTP, 0 OS clock, deterministic across platforms.
func ValidateAndSolve(in SolverInput) (*ScheduleResult, error) {
	cal := in.Calendar
	if cal == nil {
		return nil, &SolverError{
			Code:    CodeEmptyWorkingCalendar,
			Reason:  "NIL_CALENDAR",
			Message: "未提供有效工作日历实例",
		}
	}
	if in.AnchorStartSlot < 0 {
		return nil, &SolverError{
			Code:    CodeNegativeEpochUnderflow,
			Reason:  "SCHEDULE_PRECEDES_2020_01_01",
			Message: "项目锚点起始槽早于 2020-01-01",
		}
	}
	anchorSlot, err := cal.NextWorkingSlot(in.AnchorStartSlot)
	if err != nil {
		return nil, err
	}

	n := len(in.Tasks)
	if n == 0 {
		return &ScheduleResult{
			ProjectStartSlot: anchorSlot,
			ProjectEndSlot:   anchorSlot,
		}, nil
	}
	m := len(in.Deps)

	sc := acquireScratch(n, m)
	defer releaseScratch(sc)

	// Carve int32 sub-slices from sc.int32Arena.
	p32 := 0
	childCount := sc.int32Arena[p32 : p32+n]
	p32 += n
	childOffsets := sc.int32Arena[p32 : p32+n+1]
	p32 += n + 1
	flatChildren := sc.int32Arena[p32 : p32+n]
	p32 += n
	childWritePos := sc.int32Arena[p32 : p32+n]
	p32 += n
	outDepCount := sc.int32Arena[p32 : p32+n]
	p32 += n
	outDepOffsets := sc.int32Arena[p32 : p32+n+1]
	p32 += n + 1
	flatOutDeps := sc.int32Arena[p32 : p32+m]
	p32 += m
	vCount := 2 * n
	outDegCnt := sc.int32Arena[p32 : p32+vCount]
	p32 += vCount
	inDeg := sc.int32Arena[p32 : p32+vCount]
	p32 += vCount
	offsets := sc.int32Arena[p32 : p32+vCount+1]
	p32 += vCount + 1
	writeCursor := sc.int32Arena[p32 : p32+vCount]

	// Carve int sub-slices from sc.intArena.
	depths := sc.intArena[0*n : 1*n]
	constraintSlot := sc.intArena[1*n : 2*n]
	esRank := sc.intArena[2*n : 3*n]
	efRank := sc.intArena[3*n : 4*n]
	esSlot := sc.intArena[4*n : 5*n]
	efSlot := sc.intArena[5*n : 6*n]
	effDur := sc.intArena[6*n : 7*n]
	inLS := sc.intArena[7*n : 8*n]
	outLF := sc.intArena[8*n : 9*n]
	ancFinishCap := sc.intArena[9*n : 10*n]
	flags := sc.flags

	for i := 0; i < n; i++ {
		p := in.Tasks[i].ParentIdx
		if p == i {
			return nil, &SolverError{
				Code:      CodeCycleDetected,
				Reason:    "IMPLICIT_WBS_ANCESTOR_CYCLE",
				Message:   "任务不能将自身设为父任务",
				CyclePath: []string{in.Tasks[i].ID, in.Tasks[i].ID},
			}
		}
		if p >= 0 && p < n {
			childCount[p]++
		}
	}

	for i := 0; i < n; i++ {
		childOffsets[i+1] = childOffsets[i] + childCount[i]
	}
	copy(childWritePos, childOffsets[:n])
	for i := 0; i < n; i++ {
		p := in.Tasks[i].ParentIdx
		if p >= 0 && p < n {
			flatChildren[childWritePos[p]] = int32(i)
			childWritePos[p]++
		}
	}

	for i := 0; i < n; i++ {
		if in.Tasks[i].WBSDepth > 0 {
			depths[i] = in.Tasks[i].WBSDepth
			continue
		}
		d := 1
		curr := in.Tasks[i].ParentIdx
		hops := 0
		for curr >= 0 && curr < n {
			hops++
			if hops > n {
				return nil, &SolverError{
					Code:      CodeCycleDetected,
					Reason:    "IMPLICIT_WBS_ANCESTOR_CYCLE",
					Message:   "WBS 父子层级存在闭环",
					CyclePath: []string{in.Tasks[i].ID, in.Tasks[i].ID},
				}
			}
			d++
			curr = in.Tasks[curr].ParentIdx
		}
		depths[i] = d
	}

	// 0a. Pre-normalize summary tasks and pre-derive all-children-cancelled summaries.
	maxDepth := 1
	for i := 0; i < n; i++ {
		if depths[i] > maxDepth {
			maxDepth = depths[i]
		}
		if (childOffsets[i+1] - childOffsets[i]) > 0 {
			flags[i] |= flagSummary
			constraintSlot[i] = -1
		} else {
			constraintSlot[i] = in.Tasks[i].ConstraintStartSlot
			if in.Tasks[i].Status == "cancelled" {
				flags[i] |= flagCancelled
			}
		}
	}
	for d := maxDepth; d >= 1; d-- {
		for i := 0; i < n; i++ {
			if (flags[i]&flagSummary) != 0 && depths[i] == d {
				allCanc := true
				for pos := childOffsets[i]; pos < childOffsets[i+1]; pos++ {
					if (flags[flatChildren[pos]] & flagCancelled) == 0 {
						allCanc = false
						break
					}
				}
				if allCanc {
					flags[i] |= flagCancelled
				}
			}
		}
	}

	// 0b. Validate explicit dependencies and build CSR outgoing dependency index.
	for j := 0; j < m; j++ {
		d := &in.Deps[j]
		if d.PredIdx < 0 || d.PredIdx >= n || d.SuccIdx < 0 || d.SuccIdx >= n {
			return nil, &SolverError{
				Code:    CodeCrossProjectDependency,
				Reason:  "DEPENDENCY_ENDPOINTS_PROJECT_MISMATCH",
				Message: "依赖边端点索引越界或不属于当前项目",
			}
		}
		if d.PredIdx == d.SuccIdx {
			return nil, &SolverError{
				Code:    CodeSelfDependency,
				Reason:  "TASK_CANNOT_DEPEND_ON_SELF",
				Message: "任务不能建立指向自身的依赖边",
			}
		}
		if d.LagHalfDays < -1460 || d.LagHalfDays > 1460 {
			return nil, &SolverError{
				Code:    CodeInvalidLagRange,
				Reason:  "LAG_OUT_OF_BOUNDS_1460",
				Message: "依赖延隔量必须在 [-1460, 1460] 工作半天范围内",
			}
		}
		switch d.Type {
		case DepFS, DepSS, DepFF, DepSF:
		default:
			return nil, &SolverError{
				Code:    CodeSummaryDepUnsupported,
				Reason:  "INVALID_DEPENDENCY_TYPE",
				Message: "依赖类型仅支持 FS / SS / FF / SF",
			}
		}
		if (flags[d.PredIdx]&flagSummary) != 0 && (d.Type == DepSS || d.Type == DepSF) {
			return nil, &SolverError{
				Code:    CodeSummaryDepUnsupported,
				Reason:  "SS_SF_FROM_SUMMARY_DISALLOWED",
				Message: "汇总父任务作为前驱仅允许建立 FS 或 FF 依赖",
			}
		}
		if (flags[d.SuccIdx]&flagSummary) != 0 && (d.Type == DepFF || d.Type == DepSF) {
			return nil, &SolverError{
				Code:    CodeSummaryFinishConstraintForbidden,
				Reason:  "FF_SF_TO_SUMMARY_DISALLOWED",
				Message: "汇总父任务作为后继仅允许建立 FS 或 SS 依赖",
			}
		}
		outDepCount[d.PredIdx]++
	}

	for i := 0; i < n; i++ {
		outDepOffsets[i+1] = outDepOffsets[i] + outDepCount[i]
	}
	copy(childWritePos, outDepOffsets[:n])
	for j := 0; j < m; j++ {
		u := in.Deps[j].PredIdx
		flatOutDeps[childWritePos[u]] = int32(j)
		childWritePos[u]++
	}

	// 1. Build 2N split-node CSR graph & run Kahn topological sort.
	for i := 0; i < n; i++ {
		if (flags[i] & flagSummary) == 0 {
			outDegCnt[2*i]++
			inDeg[2*i+1]++
		}
		if pIdx := in.Tasks[i].ParentIdx; pIdx >= 0 && pIdx < n {
			outDegCnt[2*pIdx]++
			inDeg[2*i]++
			outDegCnt[2*i+1]++
			inDeg[2*pIdx+1]++
		}
	}
	for i := 0; i < m; i++ {
		u := 2*in.Deps[i].PredIdx + 1
		v := 2 * in.Deps[i].SuccIdx
		outDegCnt[u]++
		inDeg[v]++
	}
	for v := 0; v < vCount; v++ {
		offsets[v+1] = offsets[v] + outDegCnt[v]
	}
	adjTo := sc.adjTo[:offsets[vCount]]
	adjKind := sc.adjKind[:offsets[vCount]]
	copy(writeCursor, offsets[:vCount])

	for i := 0; i < n; i++ {
		if (flags[i] & flagSummary) == 0 {
			pos := writeCursor[2*i]
			adjTo[pos] = int32(2*i + 1)
			adjKind[pos] = edgeInternalLeaf
			writeCursor[2*i] = pos + 1
		}
		if pIdx := in.Tasks[i].ParentIdx; pIdx >= 0 && pIdx < n {
			posDown := writeCursor[2*pIdx]
			adjTo[posDown] = int32(2 * i)
			adjKind[posDown] = edgeWBSDown
			writeCursor[2*pIdx] = posDown + 1

			posUp := writeCursor[2*i+1]
			adjTo[posUp] = int32(2*pIdx + 1)
			adjKind[posUp] = edgeWBSUp
			writeCursor[2*i+1] = posUp + 1
		}
	}
	for i := 0; i < m; i++ {
		from := 2*in.Deps[i].PredIdx + 1
		pos := writeCursor[from]
		adjTo[pos] = int32(2 * in.Deps[i].SuccIdx)
		adjKind[pos] = edgeExplicitDep
		writeCursor[from] = pos + 1
	}

	topo := sc.topo
	for v := 0; v < vCount; v++ {
		if inDeg[v] == 0 {
			topo = append(topo, int32(v))
		}
	}
	for head := 0; head < len(topo); head++ {
		u := topo[head]
		for pos := offsets[u]; pos < offsets[u+1]; pos++ {
			w := adjTo[pos]
			inDeg[w]--
			if inDeg[w] == 0 {
				topo = append(topo, w)
			}
		}
	}
	if len(topo) != vCount {
		return nil, extractShortestDeterministicCycleCSR(in.Tasks, offsets, adjTo, adjKind, inDeg)
	}

	anchorRank := int(cal.prefixSum[anchorSlot])
	for i := 0; i < n; i++ {
		esRank[i] = anchorRank
		if flags[i]&(flagSummary|flagCancelled) == 0 {
			dur := in.Tasks[i].DurationHalfDays
			if dur < 0 {
				dur = 0
			}
			effDur[i] = dur
			if constraintSlot[i] >= 0 {
				cs, csErr := cal.NextWorkingSlot(constraintSlot[i])
				if csErr != nil {
					return nil, csErr
				}
				if r := int(cal.prefixSum[cs]); r > esRank[i] {
					esRank[i] = r
				}
			}
		}
	}

	// 2. Interleaved Forward Pass.
	for _, v := range topo {
		tIdx := int(v >> 1)
		tf := flags[tIdx]
		if (tf & flagCancelled) != 0 {
			continue
		}
		if (v & 1) == 0 {
			parentAnchored := (tf & flagFinishAnchored) != 0
			for pos := childOffsets[tIdx]; pos < childOffsets[tIdx+1]; pos++ {
				cIdx := int(flatChildren[pos])
				if (flags[cIdx] & flagCancelled) != 0 {
					continue
				}
				if esRank[tIdx] > esRank[cIdx] {
					esRank[cIdx] = esRank[tIdx]
					if parentAnchored {
						flags[cIdx] |= flagFinishAnchored
					} else {
						flags[cIdx] &^= flagFinishAnchored
					}
				} else if esRank[tIdx] == esRank[cIdx] && !parentAnchored {
					flags[cIdx] &^= flagFinishAnchored
				}
			}
		} else {
			if (tf & flagSummary) == 0 {
				if esRank[tIdx] < 0 {
					return nil, &SolverError{
						Code:    CodeNegativeEpochUnderflow,
						Reason:  "SCHEDULE_PRECEDES_2020_01_01",
						Message: "任务理论起始时间早于 2020-01-01 纪元起点",
					}
				}
				efRank[tIdx] = esRank[tIdx] + effDur[tIdx]
				if effDur[tIdx] > 0 {
					if efRank[tIdx] > cal.totalWork {
						return nil, &SolverError{
							Code:    CodeHorizonOverflow,
							Reason:  "SCHEDULE_EXCEEDS_2049_12_31",
							Message: "任务排期完成时间超出 2049-12-31 纪元上限",
						}
					}
					esSlot[tIdx] = int(cal.workToSlot[esRank[tIdx]])
					efSlot[tIdx] = int(cal.workToSlot[efRank[tIdx]-1]) + 1
				} else {
					zSlot, zErr := cal.ZeroDurSlotFromRank(esRank[tIdx], (tf&flagFinishAnchored) != 0)
					if zErr != nil {
						return nil, zErr
					}
					esSlot[tIdx], efSlot[tIdx] = zSlot, zSlot
				}
			} else {
				minS := math.MaxInt
				maxE := 0
				for pos := childOffsets[tIdx]; pos < childOffsets[tIdx+1]; pos++ {
					cIdx := int(flatChildren[pos])
					if (flags[cIdx] & flagCancelled) != 0 {
						continue
					}
					if esSlot[cIdx] < minS {
						minS = esSlot[cIdx]
					}
					if efSlot[cIdx] > maxE {
						maxE = efSlot[cIdx]
					}
				}
				esSlot[tIdx], efSlot[tIdx] = minS, maxE
				esRank[tIdx] = int(cal.prefixSum[minS])
				efRank[tIdx] = int(cal.prefixSum[maxE])
				effDur[tIdx] = efRank[tIdx] - esRank[tIdx]
			}

			predTightFinish := (efRank[tIdx] > 0) && (efSlot[tIdx] == int(cal.workToSlot[efRank[tIdx]-1])+1)
			for pos := outDepOffsets[tIdx]; pos < outDepOffsets[tIdx+1]; pos++ {
				edge := &in.Deps[flatOutDeps[pos]]
				succ := edge.SuccIdx
				if (flags[succ] & flagCancelled) != 0 {
					continue
				}
				reqStartRank := transferForwardRank(esRank[tIdx], efRank[tIdx], effDur[succ], edge.Type, edge.LagHalfDays)
				if reqStartRank < 0 {
					return nil, &SolverError{
						Code:    CodeNegativeEpochUnderflow,
						Reason:  "SCHEDULE_PRECEDES_2020_01_01",
						Message: "负向依赖提前量导致后继任务早于 2020-01-01 纪元起点",
					}
				}
				edgeTight := (edge.Type == DepFS || edge.Type == DepFF) && edge.LagHalfDays == 0 && predTightFinish
				if reqStartRank > esRank[succ] {
					esRank[succ] = reqStartRank
					if edgeTight {
						flags[succ] |= flagFinishAnchored
					} else {
						flags[succ] &^= flagFinishAnchored
					}
				} else if reqStartRank == esRank[succ] && !edgeTight {
					flags[succ] &^= flagFinishAnchored
				}
			}
		}
	}

	// 3. Determine active ProjectStartSlot, ProjectEndSlot, and ProjectFinishRank.
	projFinishRank := anchorRank
	projStartSlot := math.MaxInt
	projEndSlot := anchorSlot
	hasActive := false
	for i := 0; i < n; i++ {
		if (flags[i] & flagCancelled) != 0 {
			continue
		}
		hasActive = true
		if efRank[i] > projFinishRank {
			projFinishRank = efRank[i]
		}
		if esSlot[i] < projStartSlot {
			projStartSlot = esSlot[i]
		}
		if efSlot[i] > projEndSlot {
			projEndSlot = efSlot[i]
		}
	}
	if !hasActive {
		projStartSlot = anchorSlot
		projEndSlot = anchorSlot
	}

	// 4. Dual-Port Backward Pass.
	for i := 0; i < n; i++ {
		inLS[i] = projFinishRank
		outLF[i] = projFinishRank
		ancFinishCap[i] = projFinishRank
	}

	for k := len(topo) - 1; k >= 0; k-- {
		v := topo[k]
		tIdx := int(v >> 1)
		tf := flags[tIdx]
		if (tf & flagCancelled) != 0 {
			continue
		}
		if (v & 1) == 1 {
			for pos := outDepOffsets[tIdx]; pos < outDepOffsets[tIdx+1]; pos++ {
				edge := &in.Deps[flatOutDeps[pos]]
				succ := edge.SuccIdx
				if (flags[succ] & flagCancelled) != 0 {
					continue
				}
				boundLF := transferBackwardOutLF(inLS[succ], outLF[succ], effDur[tIdx], edge.Type, edge.LagHalfDays)
				if boundLF < outLF[tIdx] {
					outLF[tIdx] = boundLF
				}
			}
			if (tf & flagSummary) != 0 {
				for pos := childOffsets[tIdx]; pos < childOffsets[tIdx+1]; pos++ {
					cIdx := int(flatChildren[pos])
					if (flags[cIdx]&flagCancelled) == 0 && outLF[tIdx] < outLF[cIdx] {
						outLF[cIdx] = outLF[tIdx]
					}
				}
			}
		} else {
			if (tf & flagSummary) == 0 {
				inLS[tIdx] = outLF[tIdx] - effDur[tIdx]
			} else {
				minChildLS := math.MaxInt
				for pos := childOffsets[tIdx]; pos < childOffsets[tIdx+1]; pos++ {
					cIdx := int(flatChildren[pos])
					if (flags[cIdx]&flagCancelled) == 0 && inLS[cIdx] < minChildLS {
						minChildLS = inLS[cIdx]
					}
				}
				if minChildLS != math.MaxInt {
					inLS[tIdx] = minChildLS
				}
			}
		}
	}

	// 5a. Top-down ancestor summary early-finish cap (`ancFinishCap`).
	for d := 1; d <= maxDepth; d++ {
		for i := 0; i < n; i++ {
			if depths[i] != d || (flags[i]&flagCancelled) != 0 || (flags[i]&flagSummary) == 0 {
				continue
			}
			capVal := ancFinishCap[i]
			for pos := outDepOffsets[i]; pos < outDepOffsets[i+1]; pos++ {
				edge := &in.Deps[flatOutDeps[pos]]
				succ := edge.SuccIdx
				if (flags[succ] & flagCancelled) != 0 {
					continue
				}
				var earlyCap int
				if edge.Type == DepFF {
					earlyCap = efRank[succ] - edge.LagHalfDays
				} else {
					earlyCap = esRank[succ] - edge.LagHalfDays
				}
				if earlyCap < capVal {
					capVal = earlyCap
				}
			}
			for pos := childOffsets[i]; pos < childOffsets[i+1]; pos++ {
				cIdx := int(flatChildren[pos])
				if (flags[cIdx]&flagCancelled) == 0 && capVal < ancFinishCap[cIdx] {
					ancFinishCap[cIdx] = capVal
				}
			}
		}
	}

	// 5b. Materialize leaf SolvedTasks.
	solved := make([]SolvedTask, n)
	for i := 0; i < n; i++ {
		tf := flags[i]
		if (tf & flagSummary) != 0 {
			continue
		}
		if (tf & flagCancelled) != 0 {
			sSlot, eSlot := preserveOrDefaultCancelledSlots(cal, anchorSlot, in.Tasks[i])
			solved[i] = SolvedTask{
				ID:                  in.Tasks[i].ID,
				IsSummary:           false,
				IsCancelled:         true,
				ConstraintStartSlot: constraintSlot[i],
				StartSlot:           sSlot,
				EndSlot:             eSlot,
				LSSlot:              sSlot,
				LFSlot:              eSlot,
				DurationHalfDays:    max(0, in.Tasks[i].DurationHalfDays),
				TotalFloatHalfDays:  0,
				FreeFloatHalfDays:   0,
				IsCritical:          false,
			}
			continue
		}

		var lsSlot, lfSlot int
		if effDur[i] > 0 {
			lsR := clampInt(inLS[i], 0, cal.totalWork-effDur[i])
			lfR := lsR + effDur[i]
			lsSlot = int(cal.workToSlot[lsR])
			lfSlot = int(cal.workToSlot[lfR-1]) + 1
		} else {
			lsR := clampInt(inLS[i], 0, cal.totalWork)
			zLS, zErr := cal.ZeroDurSlotFromRank(lsR, (tf&flagFinishAnchored) != 0)
			if zErr != nil {
				return nil, zErr
			}
			lsSlot, lfSlot = zLS, zLS
		}

		totalF := inLS[i] - esRank[i]
		if totalF < 0 {
			totalF = 0
		}
		freeF := ancFinishCap[i] - efRank[i]
		for pos := outDepOffsets[i]; pos < outDepOffsets[i+1]; pos++ {
			edge := &in.Deps[flatOutDeps[pos]]
			succ := edge.SuccIdx
			if (flags[succ] & flagCancelled) != 0 {
				continue
			}
			slack := directEarlySlack(esRank[i], efRank[i], esRank[succ], efRank[succ], edge.Type, edge.LagHalfDays)
			if slack < freeF {
				freeF = slack
			}
		}
		if freeF < 0 {
			freeF = 0
		}
		if freeF > totalF {
			freeF = totalF
		}

		solved[i] = SolvedTask{
			ID:                  in.Tasks[i].ID,
			IsSummary:           false,
			IsCancelled:         false,
			ConstraintStartSlot: constraintSlot[i],
			StartSlot:           esSlot[i],
			EndSlot:             efSlot[i],
			LSSlot:              lsSlot,
			LFSlot:              lfSlot,
			DurationHalfDays:    effDur[i],
			TotalFloatHalfDays:  totalF,
			FreeFloatHalfDays:   freeF,
			IsCritical:          totalF == 0,
		}
	}

	// 5c. Bottom-up summary rollup.
	for d := maxDepth; d >= 1; d-- {
		for i := 0; i < n; i++ {
			tf := flags[i]
			if (tf&flagSummary) == 0 || depths[i] != d {
				continue
			}
			if (tf & flagCancelled) != 0 {
				minS, maxE := math.MaxInt, 0
				for pos := childOffsets[i]; pos < childOffsets[i+1]; pos++ {
					c := &solved[flatChildren[pos]]
					if c.StartSlot < minS {
						minS = c.StartSlot
					}
					if c.EndSlot > maxE {
						maxE = c.EndSlot
					}
				}
				if minS == math.MaxInt {
					minS, maxE = anchorSlot, anchorSlot
				}
				solved[i] = SolvedTask{
					ID:                  in.Tasks[i].ID,
					IsSummary:           true,
					IsCancelled:         true,
					ConstraintStartSlot: -1,
					StartSlot:           minS,
					EndSlot:             maxE,
					LSSlot:              minS,
					LFSlot:              maxE,
					DurationHalfDays:    cal.WorkingSlotsBetween(minS, maxE),
					TotalFloatHalfDays:  0,
					FreeFloatHalfDays:   0,
					IsCritical:          false,
				}
				continue
			}

			minLS := math.MaxInt
			maxLF := 0
			minTF := math.MaxInt
			minFF := math.MaxInt
			for pos := childOffsets[i]; pos < childOffsets[i+1]; pos++ {
				cIdx := int(flatChildren[pos])
				if (flags[cIdx] & flagCancelled) != 0 {
					continue
				}
				c := &solved[cIdx]
				if c.LSSlot < minLS {
					minLS = c.LSSlot
				}
				if c.LFSlot > maxLF {
					maxLF = c.LFSlot
				}
				if c.TotalFloatHalfDays < minTF {
					minTF = c.TotalFloatHalfDays
				}
				if c.FreeFloatHalfDays < minFF {
					minFF = c.FreeFloatHalfDays
				}
			}
			if minTF < 0 {
				minTF = 0
			}
			if minFF < 0 {
				minFF = 0
			}
			if minFF > minTF {
				minFF = minTF
			}
			solved[i] = SolvedTask{
				ID:                  in.Tasks[i].ID,
				IsSummary:           true,
				IsCancelled:         false,
				ConstraintStartSlot: -1,
				StartSlot:           esSlot[i],
				EndSlot:             efSlot[i],
				LSSlot:              minLS,
				LFSlot:              maxLF,
				DurationHalfDays:    effDur[i],
				TotalFloatHalfDays:  minTF,
				FreeFloatHalfDays:   minFF,
				IsCritical:          minTF == 0,
			}
		}
	}

	critCnt := 0
	for i := 0; i < n; i++ {
		if solved[i].IsCritical {
			critCnt++
		}
	}
	critIDs := make([]string, 0, critCnt)
	for i := 0; i < n; i++ {
		if solved[i].IsCritical {
			critIDs = append(critIDs, solved[i].ID)
		}
	}

	return &ScheduleResult{
		ProjectStartSlot: projStartSlot,
		ProjectEndSlot:   projEndSlot,
		Tasks:            solved,
		CriticalTaskIDs:  critIDs,
	}, nil
}

func preserveOrDefaultCancelledSlots(cal *BitsetCalendar, anchorSlot int, t TaskNodeInput) (int, int) {
	if t.PrevStartSlot >= 0 && t.PrevEndSlot >= t.PrevStartSlot && t.PrevEndSlot <= MaxSlots {
		return t.PrevStartSlot, t.PrevEndSlot
	}
	dur := max(0, t.DurationHalfDays)
	if dur == 0 {
		return anchorSlot, anchorSlot
	}
	startRank := int(cal.prefixSum[anchorSlot])
	endSlot, err := cal.FinishSlotFromStartRank(startRank, dur)
	if err != nil {
		return anchorSlot, anchorSlot
	}
	return anchorSlot, endSlot
}

func transferForwardRank(esPred, efPred, durSucc int, depType DepType, lag int) int {
	switch depType {
	case DepFS:
		return efPred + lag
	case DepSS:
		return esPred + lag
	case DepFF:
		return efPred + lag - durSucc
	case DepSF:
		return esPred + lag - durSucc
	default:
		return efPred + lag
	}
}

func transferBackwardOutLF(inLSSucc, outLFSucc, durPred int, depType DepType, lag int) int {
	switch depType {
	case DepFS:
		return inLSSucc - lag
	case DepSS:
		return inLSSucc - lag + durPred
	case DepFF:
		return outLFSucc - lag
	case DepSF:
		return outLFSucc - lag + durPred
	default:
		return inLSSucc - lag
	}
}

func directEarlySlack(esPred, efPred, esSucc, efSucc int, depType DepType, lag int) int {
	switch depType {
	case DepFS:
		return esSucc - efPred - lag
	case DepSS:
		return esSucc - esPred - lag
	case DepFF:
		return efSucc - efPred - lag
	case DepSF:
		return efSucc - esPred - lag
	default:
		return esSucc - efPred - lag
	}
}

// extractShortestDeterministicCycleCSR strips downstream outDeg==0 sink trees first, then runs bounded BFS
// plus pigeonhole walk fallback so cyclePath is 100% guaranteed non-empty and closed (D03 §6.4.3 & SEC-CPM-04).
func extractShortestDeterministicCycleCSR(
	tasks []TaskNodeInput,
	offsets []int32,
	adjTo []int32,
	adjKind []edgeKind,
	inDeg []int32,
) *SolverError {
	vCount := len(inDeg)
	inCore := make([]bool, vCount)
	outDeg := make([]int32, vCount)
	revAdj := make([][]int32, vCount)

	for u := 0; u < vCount; u++ {
		if inDeg[u] > 0 {
			inCore[u] = true
		}
	}
	for u := 0; u < vCount; u++ {
		if !inCore[u] {
			continue
		}
		for pos := offsets[u]; pos < offsets[u+1]; pos++ {
			w := adjTo[pos]
			if inCore[w] {
				outDeg[u]++
				revAdj[w] = append(revAdj[w], int32(u))
			}
		}
	}

	sinkQ := make([]int32, 0, vCount)
	for u := 0; u < vCount; u++ {
		if inCore[u] && outDeg[u] == 0 {
			sinkQ = append(sinkQ, int32(u))
		}
	}
	for head := 0; head < len(sinkQ); head++ {
		w := sinkQ[head]
		inCore[w] = false
		for _, p := range revAdj[w] {
			if inCore[p] {
				outDeg[p]--
				if outDeg[p] == 0 {
					sinkQ = append(sinkQ, p)
				}
			}
		}
	}

	var bestVertexLoop []int
	probed := 0
	for startV := 1; startV < vCount && probed < 64; startV += 2 {
		if !inCore[startV] {
			continue
		}
		probed++
		loop := bfsShortestLoopCSR(startV, offsets, adjTo, inCore)
		if len(loop) > 0 && (bestVertexLoop == nil || len(loop) < len(bestVertexLoop)) {
			bestVertexLoop = loop
			if len(bestVertexLoop) <= 5 {
				break
			}
		}
	}

	if len(bestVertexLoop) == 0 {
		seen := make([]bool, vCount)
		curr := -1
		for v := 0; v < vCount; v++ {
			if inCore[v] {
				curr = v
				break
			}
		}
		for curr >= 0 && !seen[curr] {
			seen[curr] = true
			nextV := -1
			for pos := offsets[curr]; pos < offsets[curr+1]; pos++ {
				w := int(adjTo[pos])
				if inCore[w] {
					nextV = w
					break
				}
			}
			curr = nextV
		}
		if curr >= 0 {
			bestVertexLoop = bfsShortestLoopCSR(curr, offsets, adjTo, inCore)
		}
	}

	taskPath := make([]string, 0, len(bestVertexLoop))
	usedWBSEdge := false
	for i := 0; i < len(bestVertexLoop); i++ {
		v := bestVertexLoop[i]
		tID := tasks[v>>1].ID
		if len(taskPath) == 0 || taskPath[len(taskPath)-1] != tID {
			taskPath = append(taskPath, tID)
		}
		if i+1 < len(bestVertexLoop) {
			nextV := int32(bestVertexLoop[i+1])
			for pos := offsets[v]; pos < offsets[v+1]; pos++ {
				if adjTo[pos] == nextV && (adjKind[pos] == edgeWBSDown || adjKind[pos] == edgeWBSUp) {
					usedWBSEdge = true
					break
				}
			}
		}
	}
	if len(taskPath) > 0 && taskPath[len(taskPath)-1] != taskPath[0] {
		taskPath = append(taskPath, taskPath[0])
	}

	reason := "EXPLICIT_DEPENDENCY_CYCLE"
	msg := "添加该依赖会产生循环依赖环路"
	if usedWBSEdge {
		reason = "IMPLICIT_WBS_ANCESTOR_CYCLE"
		msg := "添加该依赖将与 WBS 父子层级包络形成循环依赖环路"
		_ = msg
	}
	if usedWBSEdge {
		msg = "添加该依赖将与 WBS 父子层级包络形成循环依赖环路"
	}
	return &SolverError{
		Code:      CodeCycleDetected,
		Reason:    reason,
		Message:   msg,
		CyclePath: taskPath,
	}
}

func bfsShortestLoopCSR(startV int, offsets []int32, adjTo []int32, inCore []bool) []int {
	vCount := len(inCore)
	parent := make([]int32, vCount)
	for i := range parent {
		parent[i] = -1
	}
	queue := make([]int32, 0, 64)
	for pos := offsets[startV]; pos < offsets[startV+1]; pos++ {
		w := adjTo[pos]
		if !inCore[w] {
			continue
		}
		if int(w) == startV {
			return []int{startV, startV}
		}
		if parent[w] == -1 {
			parent[w] = int32(startV)
			queue = append(queue, w)
		}
	}
	for head := 0; head < len(queue); head++ {
		u := queue[head]
		for pos := offsets[u]; pos < offsets[u+1]; pos++ {
			w := adjTo[pos]
			if !inCore[w] {
				continue
			}
			if int(w) == startV {
				rev := []int{startV, int(u)}
				curr := parent[u]
				for curr != int32(startV) && curr >= 0 {
					rev = append(rev, int(curr))
					curr = parent[curr]
				}
				rev = append(rev, startV)
				for l, r := 0, len(rev)-1; l < r; l, r = l+1, r-1 {
					rev[l], rev[r] = rev[r], rev[l]
				}
				return rev
			}
			if parent[w] == -1 {
				parent[w] = u
				queue = append(queue, w)
			}
		}
	}
	return nil
}
