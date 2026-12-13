package interop

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"maps"
	"math"
	"math/bits"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tokeny-ai/phasegrid/internal/domain/cpm"
	"github.com/tokeny-ai/phasegrid/internal/domain/project"
	"github.com/tokeny-ai/phasegrid/internal/platform/errs"
	"github.com/tokeny-ai/phasegrid/internal/platform/reqctx"
)

const mspdiNamespace = "http://schemas.microsoft.com/project"

// ExportMSPDI generates a standard Microsoft Project Data Interchange (MSPDI) XML document for projectID.
// Caller must already have verified `export:read` authorization and pass the resolved workspace role.
func (s *Service) ExportMSPDI(ctx context.Context, rc reqctx.RequestContext, projectID string, role string) ([]byte, string, error) {
	bundle, err := s.loadExportBundle(ctx, rc, projectID, role)
	if err != nil {
		return nil, "", err
	}
	data, err := BuildMSPDIXML(bundle)
	if err != nil {
		return nil, "", err
	}
	filename := SafeDownloadSlug(bundle.Project.Code, bundle.Project.ID) + "_mspdi.xml"
	return data, filename, nil
}

// ============================================================================
// MSPDI XML Schema Types (http://schemas.microsoft.com/project)
// ============================================================================

type mspdiProject struct {
	XMLName           xml.Name          `xml:"Project"`
	Xmlns             string            `xml:"xmlns,attr,omitempty"`
	SaveVersion       int               `xml:"SaveVersion,omitempty"`
	Name              string            `xml:"Name,omitempty"`
	Title             string            `xml:"Title,omitempty"`
	ScheduleFromStart int               `xml:"ScheduleFromStart,omitempty"`
	StartDate         string            `xml:"StartDate,omitempty"`
	FinishDate        string            `xml:"FinishDate,omitempty"`
	CalendarUID       int               `xml:"CalendarUID,omitempty"`
	DefaultStartTime  string            `xml:"DefaultStartTime,omitempty"`
	DefaultFinishTime string            `xml:"DefaultFinishTime,omitempty"`
	MinutesPerDay     int               `xml:"MinutesPerDay,omitempty"`
	MinutesPerWeek    int               `xml:"MinutesPerWeek,omitempty"`
	DaysPerMonth      int               `xml:"DaysPerMonth,omitempty"`
	DurationFormat    int               `xml:"DurationFormat,omitempty"`
	Calendars         []mspdiCalendar   `xml:"Calendars>Calendar,omitempty"`
	Tasks             []mspdiTask       `xml:"Tasks>Task,omitempty"`
	Resources         []mspdiResource   `xml:"Resources>Resource,omitempty"`
	Assignments       []mspdiAssignment `xml:"Assignments>Assignment,omitempty"`
}

type mspdiCalendar struct {
	UID            int              `xml:"UID"`
	Name           string           `xml:"Name,omitempty"`
	IsBaseCalendar int              `xml:"IsBaseCalendar"`
	BaseCalUID     int              `xml:"BaseCalendarUID,omitempty"`
	WeekDays       []mspdiWeekDay   `xml:"WeekDays>WeekDay,omitempty"`
	Exceptions     []mspdiException `xml:"Exceptions>Exception,omitempty"`
}

type mspdiWeekDay struct {
	DayType      int                `xml:"DayType"` // 0 = exception (MSPDI 2003), 1=Sun, 2=Mon .. 7=Sat
	DayWorking   int                `xml:"DayWorking"`
	TimePeriod   *mspdiTimePeriod   `xml:"TimePeriod,omitempty"`
	WorkingTimes []mspdiWorkingTime `xml:"WorkingTimes>WorkingTime,omitempty"`
}

type mspdiWorkingTime struct {
	FromTime string `xml:"FromTime"`
	ToTime   string `xml:"ToTime"`
}

type mspdiException struct {
	EnteredByOccurrences int                `xml:"EnteredByOccurrences"`
	TimePeriod           mspdiTimePeriod    `xml:"TimePeriod"`
	Type                 int                `xml:"Type"` // 1 = Daily
	Name                 string             `xml:"Name,omitempty"`
	DayWorking           int                `xml:"DayWorking"`
	WorkingTimes         []mspdiWorkingTime `xml:"WorkingTimes>WorkingTime,omitempty"`
}

type mspdiTimePeriod struct {
	FromDate string `xml:"FromDate"`
	ToDate   string `xml:"ToDate"`
}

type mspdiTask struct {
	UID              int                    `xml:"UID"`
	ID               int                    `xml:"ID"`
	Name             string                 `xml:"Name,omitempty"`
	Type             int                    `xml:"Type"`
	IsNull           int                    `xml:"IsNull"`
	WBS              string                 `xml:"WBS,omitempty"`
	OutlineNumber    string                 `xml:"OutlineNumber,omitempty"`
	OutlineLevel     int                    `xml:"OutlineLevel"`
	Priority         int                    `xml:"Priority,omitempty"`
	Start            string                 `xml:"Start,omitempty"`
	Finish           string                 `xml:"Finish,omitempty"`
	Duration         string                 `xml:"Duration,omitempty"`
	DurationFormat   int                    `xml:"DurationFormat,omitempty"`
	ActualStart      string                 `xml:"ActualStart,omitempty"`
	ActualFinish     string                 `xml:"ActualFinish,omitempty"`
	Milestone        int                    `xml:"Milestone"`
	Summary          int                    `xml:"Summary"`
	Critical         int                    `xml:"Critical"`
	PercentComplete  int                    `xml:"PercentComplete"`
	ConstraintType   int                    `xml:"ConstraintType,omitempty"`
	ConstraintDate   string                 `xml:"ConstraintDate,omitempty"`
	Notes            string                 `xml:"Notes,omitempty"`
	PredecessorLinks []mspdiPredecessorLink `xml:"PredecessorLink,omitempty"`
	Baselines        []mspdiBaseline        `xml:"Baseline,omitempty"`
}

type mspdiPredecessorLink struct {
	PredecessorUID int  `xml:"PredecessorUID"`
	Type           *int `xml:"Type,omitempty"` // 0=FF, 1=FS, 2=SF, 3=SS (default 1=FS)
	CrossProject   int  `xml:"CrossProject"`
	LinkLag        int  `xml:"LinkLag"`             // Tenths of minutes (1 half-day = 4h = 240m = 2400)
	LagFormat      int  `xml:"LagFormat,omitempty"` // 7 = Days
}

type mspdiBaseline struct {
	Number   int    `xml:"Number"`
	Start    string `xml:"Start,omitempty"`
	Finish   string `xml:"Finish,omitempty"`
	Duration string `xml:"Duration,omitempty"`
}

type mspdiResource struct {
	UID          int    `xml:"UID"`
	ID           int    `xml:"ID"`
	Name         string `xml:"Name,omitempty"`
	Type         int    `xml:"Type"` // 1 = Work resource
	EmailAddress string `xml:"EmailAddress,omitempty"`
}

type mspdiAssignment struct {
	UID         int     `xml:"UID"`
	TaskUID     int     `xml:"TaskUID"`
	ResourceUID int     `xml:"ResourceUID"`
	Units       float64 `xml:"Units"` // 1.0 = 100%
	Work        string  `xml:"Work,omitempty"`
}

// ============================================================================
// MSPDI XML Writer
// ============================================================================

// BuildMSPDIXML serializes a ProjectExportBundle into standard MS Project XML (MSPDI).
func BuildMSPDIXML(bundle *ProjectExportBundle) ([]byte, error) {
	if bundle == nil {
		return nil, fmt.Errorf("interop: nil export bundle")
	}

	cal := bundle.Calendar
	workweekMask := uint8(62) // Mon-Fri default
	calName := "标准工作日历"
	var overrides []cpm.OverrideRule
	if cal != nil {
		workweekMask = cal.WorkweekMask
		if cal.Name != "" {
			calName = cal.Name
		}
		overrides = cal.Overrides
	}
	workingDaysPerWeek := bits.OnesCount8(workweekMask)
	if workingDaysPerWeek == 0 {
		workingDaysPerWeek = 5
	}

	startSlot := bundle.Project.CalcStartSlot
	if startSlot <= 0 && bundle.Project.AnchorStartSlot > 0 {
		startSlot = bundle.Project.AnchorStartSlot
	}
	endSlot := bundle.Project.CalcEndSlot
	if endSlot < startSlot {
		endSlot = startSlot
	}

	doc := mspdiProject{
		Xmlns:             mspdiNamespace,
		SaveVersion:       14,
		Name:              StripInvalidXMLChars(bundle.Project.Name),
		Title:             StripInvalidXMLChars(bundle.Project.Name),
		ScheduleFromStart: 1,
		StartDate:         slotToMSPDIDateTime(startSlot, false),
		FinishDate:        slotToMSPDIFinishDateTime(startSlot, endSlot),
		CalendarUID:       1,
		DefaultStartTime:  "08:00:00",
		DefaultFinishTime: "17:00:00",
		MinutesPerDay:     480,
		MinutesPerWeek:    workingDaysPerWeek * 480,
		DaysPerMonth:      20,
		DurationFormat:    7,
		Calendars:         []mspdiCalendar{buildMSPDICalendar(calName, workweekMask, overrides)},
	}

	// Build Task UID mapping (UID 0 is the MS Project root summary task; real tasks start at UID 1).
	taskUIDByID := make(map[string]int, len(bundle.Tasks))
	for i, t := range bundle.Tasks {
		taskUIDByID[t.ID] = i + 1
	}

	// Track which PhaseGrid milestones already have a zero-duration task pointing to them.
	mlsHasZeroTask := make(map[string]bool)
	for _, t := range bundle.Tasks {
		if t.IsSummary == 0 && t.DurationHalfDays == 0 && t.MilestoneID != nil && *t.MilestoneID != "" {
			mlsHasZeroTask[*t.MilestoneID] = true
		}
	}

	// Index dependencies by successor task ID.
	predsBySucc := make(map[string][]cpm.DependencyEdge)
	for _, d := range bundle.Deps {
		predsBySucc[d.SuccTaskID] = append(predsBySucc[d.SuccTaskID], d)
	}

	// Index resources for all assigned users & collaborators.
	resUIDByUserID := make(map[string]int)
	ensureResource := func(userID string) int {
		if uid, ok := resUIDByUserID[userID]; ok {
			return uid
		}
		resUID := len(doc.Resources) + 1
		resUIDByUserID[userID] = resUID
		name := userID
		email := ""
		if m, ok := bundle.MemberByID[userID]; ok {
			if m.DisplayName != "" {
				name = m.DisplayName
			}
			if bundle.AllowSensitive {
				email = m.Email
			}
		}
		doc.Resources = append(doc.Resources, mspdiResource{
			UID:          resUID,
			ID:           resUID,
			Name:         StripInvalidXMLChars(name),
			Type:         1,
			EmailAddress: StripInvalidXMLChars(email),
		})
		return resUID
	}

	// Project root summary task (UID 0, OutlineLevel 0).
	projDurHalfDays := 0
	if cal != nil && endSlot > startSlot {
		projDurHalfDays = cal.WorkingSlotsBetween(startSlot, endSlot)
	}
	doc.Tasks = append(doc.Tasks, mspdiTask{
		UID:             0,
		ID:              0,
		Name:            StripInvalidXMLChars(bundle.Project.Name),
		Type:            1,
		IsNull:          0,
		OutlineNumber:   "0",
		OutlineLevel:    0,
		Priority:        500,
		Start:           slotToMSPDIDateTime(startSlot, false),
		Finish:          slotToMSPDIFinishDateTime(startSlot, endSlot),
		Duration:        halfDaysToISO8601Duration(projDurHalfDays),
		DurationFormat:  7,
		Summary:         1,
		PercentComplete: bundle.Project.ProgressPct,
	})

	nextAssignUID := 1
	for i, t := range bundle.Tasks {
		uid := i + 1
		wbs := ""
		if i < len(bundle.WBSCodes) {
			wbs = bundle.WBSCodes[i]
		}
		depth := t.WBSDepth
		if depth < 1 {
			depth = 1
		}
		isMilestone := 0
		if t.IsSummary == 0 && t.DurationHalfDays == 0 {
			isMilestone = 1
		}

		mt := mspdiTask{
			UID:             uid,
			ID:              uid,
			Name:            StripInvalidXMLChars(t.Title),
			Type:            0,
			IsNull:          0,
			WBS:             wbs,
			OutlineNumber:   wbs,
			OutlineLevel:    depth,
			Priority:        phaseGridPriorityToMSPDI(t.Priority),
			Start:           slotToMSPDIDateTime(t.StartSlot, false),
			Finish:          slotToMSPDIFinishDateTime(t.StartSlot, t.EndSlot),
			Duration:        halfDaysToISO8601Duration(t.DurationHalfDays),
			DurationFormat:  7,
			Milestone:       isMilestone,
			Summary:         t.IsSummary,
			Critical:        t.IsCritical,
			PercentComplete: t.ProgressPct,
			Notes:           StripInvalidXMLChars(t.Description),
		}
		if t.ActualStartSlot != nil && *t.ActualStartSlot >= 0 {
			mt.ActualStart = slotToMSPDIDateTime(*t.ActualStartSlot, false)
		}
		if t.ActualEndSlot != nil && *t.ActualEndSlot >= 0 {
			mt.ActualFinish = slotToMSPDIDateTime(*t.ActualEndSlot, true)
		}
		if t.IsSummary == 0 && t.ConstraintStartSlot >= 0 {
			mt.ConstraintType = 4 // Start No Earlier Than (SNET)
			mt.ConstraintDate = slotToMSPDIDateTime(t.ConstraintStartSlot, false)
		}

		// Predecessor links: Type 0=FF, 1=FS, 2=SF, 3=SS; LinkLag in tenths of minutes (2400/half-day).
		for _, d := range predsBySucc[t.ID] {
			predUID, ok := taskUIDByID[d.PredTaskID]
			if !ok {
				continue
			}
			dtCode := depTypeToMSPDICode(d.Type)
			mt.PredecessorLinks = append(mt.PredecessorLinks, mspdiPredecessorLink{
				PredecessorUID: predUID,
				Type:           &dtCode,
				CrossProject:   0,
				LinkLag:        d.LagHalfDays * 2400,
				LagFormat:      7,
			})
		}

		// Active baseline range if available.
		if bundle.BaselineRanges != nil {
			if br, ok := bundle.BaselineRanges[t.ID]; ok {
				bDur := 0
				if cal != nil && br[1] > br[0] {
					bDur = cal.WorkingSlotsBetween(br[0], br[1])
				} else if br[1] > br[0] {
					bDur = br[1] - br[0]
				}
				mt.Baselines = append(mt.Baselines, mspdiBaseline{
					Number:   0,
					Start:    slotToMSPDIDateTime(br[0], false),
					Finish:   slotToMSPDIFinishDateTime(br[0], br[1]),
					Duration: halfDaysToISO8601Duration(bDur),
				})
			}
		}

		doc.Tasks = append(doc.Tasks, mt)

		// Resource assignments (primary assignee + collaborators) for leaf tasks.
		if t.IsSummary == 0 {
			if t.AssigneeID != nil && *t.AssigneeID != "" {
				resUID := ensureResource(*t.AssigneeID)
				alloc := t.AllocationPct
				if alloc <= 0 {
					alloc = 100
				}
				workHours := float64(t.DurationHalfDays) * 4.0 * float64(alloc) / 100.0
				if t.PlannedHoursOverrideTenths != nil {
					workHours = float64(*t.PlannedHoursOverrideTenths) / 10.0
				}
				doc.Assignments = append(doc.Assignments, mspdiAssignment{
					UID:         nextAssignUID,
					TaskUID:     uid,
					ResourceUID: resUID,
					Units:       math.Round(float64(alloc)) / 100.0,
					Work:        hoursToISO8601Duration(workHours),
				})
				nextAssignUID++
			}
			for _, c := range t.Collaborators {
				if c.UserID == "" {
					continue
				}
				resUID := ensureResource(c.UserID)
				workHours := float64(t.DurationHalfDays) * 4.0 * float64(c.AllocationPct) / 100.0
				doc.Assignments = append(doc.Assignments, mspdiAssignment{
					UID:         nextAssignUID,
					TaskUID:     uid,
					ResourceUID: resUID,
					Units:       math.Round(float64(c.AllocationPct)) / 100.0,
					Work:        hoursToISO8601Duration(workHours),
				})
				nextAssignUID++
			}
		}
	}

	// Emit standalone milestones that have no zero-duration task representation so MS Project renders them.
	rootCount := 0
	for _, t := range bundle.Tasks {
		if t.WBSDepth <= 1 {
			rootCount++
		}
	}
	nextTaskUID := len(bundle.Tasks) + 1
	for _, m := range bundle.Milestones {
		if mlsHasZeroTask[m.ID] {
			continue
		}
		rootCount++
		wbs := strconv.Itoa(rootCount)
		slot := m.TargetSlot
		if slot > 0 {
			slot--
		}
		pct := 0
		if m.Status == project.MilestoneAchieved {
			pct = 100
		}
		mt := mspdiTask{
			UID:             nextTaskUID,
			ID:              nextTaskUID,
			Name:            StripInvalidXMLChars(m.Name),
			Type:            0,
			IsNull:          0,
			WBS:             wbs,
			OutlineNumber:   wbs,
			OutlineLevel:    1,
			Priority:        500,
			Start:           slotToMSPDIDateTime(slot, true),
			Finish:          slotToMSPDIDateTime(slot, true),
			Duration:        "PT0H0M0S",
			DurationFormat:  7,
			Milestone:       1,
			Summary:         0,
			PercentComplete: pct,
			ConstraintType:  4,
			ConstraintDate:  slotToMSPDIDateTime(slot, true),
			Notes:           StripInvalidXMLChars(m.Description),
		}
		doc.Tasks = append(doc.Tasks, mt)
		nextTaskUID++
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Flush(); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func buildMSPDICalendar(name string, mask uint8, overrides []cpm.OverrideRule) mspdiCalendar {
	stdTimes := []mspdiWorkingTime{
		{FromTime: "08:00:00", ToTime: "12:00:00"},
		{FromTime: "13:00:00", ToTime: "17:00:00"},
	}
	weekDays := make([]mspdiWeekDay, 7)
	for wd := 0; wd < 7; wd++ {
		working := (mask & (1 << uint(wd))) != 0
		item := mspdiWeekDay{DayType: wd + 1}
		if working {
			item.DayWorking = 1
			item.WorkingTimes = stdTimes
		}
		weekDays[wd] = item
	}

	// Coalesce contiguous override dates sharing the same mode & label into clean MSPDI exceptions.
	var exceptions []mspdiException
	for i := 0; i < len(overrides); {
		startOv := overrides[i]
		endOv := startOv
		startDay, err := cpm.ParseISODateToDayIdx(startOv.Date)
		j := i + 1
		if err == nil {
			prevDay := startDay
			for j < len(overrides) {
				nextOv := overrides[j]
				if nextOv.Mode != startOv.Mode || nextOv.Label != startOv.Label {
					break
				}
				nextDay, nErr := cpm.ParseISODateToDayIdx(nextOv.Date)
				if nErr != nil || nextDay != prevDay+1 {
					break
				}
				endOv = nextOv
				prevDay = nextDay
				j++
			}
		}
		ex := mspdiException{
			EnteredByOccurrences: 0,
			TimePeriod: mspdiTimePeriod{
				FromDate: startOv.Date + "T00:00:00",
				ToDate:   endOv.Date + "T23:59:00",
			},
			Type: 1,
			Name: StripInvalidXMLChars(startOv.Label),
		}
		switch startOv.Mode {
		case cpm.OverrideWork:
			ex.DayWorking = 1
			ex.WorkingTimes = stdTimes
		case cpm.OverrideAMWorkPMOff:
			ex.DayWorking = 1
			ex.WorkingTimes = []mspdiWorkingTime{{FromTime: "08:00:00", ToTime: "12:00:00"}}
		case cpm.OverrideAMOffPMWork:
			ex.DayWorking = 1
			ex.WorkingTimes = []mspdiWorkingTime{{FromTime: "13:00:00", ToTime: "17:00:00"}}
		default:
			ex.DayWorking = 0
		}
		exceptions = append(exceptions, ex)
		i = j
	}

	return mspdiCalendar{
		UID:            1,
		Name:           StripInvalidXMLChars(name),
		IsBaseCalendar: 1,
		WeekDays:       weekDays,
		Exceptions:     exceptions,
	}
}

// ============================================================================
// MSPDI XML Reader & Importer
// ============================================================================

// ImportMSPDI parses an MS Project XML (MSPDI) payload and runs dry-run preview or committed import.
// Besides tasks it brings in the project calendar (working week and exceptions) and the baseline unless opts
// leaves them out.
func (s *Service) ImportMSPDI(
	ctx context.Context,
	rc reqctx.RequestContext,
	projectID string,
	rawBytes []byte,
	dryRun bool,
	confirmToken string,
	opts MSPDIImportOptions,
) (*ImportResult, error) {
	parsed, err := ParseMSPDIXML(rawBytes)
	if err != nil {
		return nil, err
	}
	if s.projectSvc == nil {
		return nil, errs.New("PHG_INTEROP_UNAVAILABLE", http.StatusServiceUnavailable, "PROJECT_SERVICE_MISSING", "项目服务暂不可用")
	}
	agg, err := s.projectSvc.LoadRoomAggregate(ctx, rc.TenantID, projectID)
	if err != nil {
		return nil, err
	}

	existingPtrs := make([]*project.Task, len(agg.Tasks))
	for i := range agg.Tasks {
		t := agg.Tasks[i]
		existingPtrs[i] = &t
	}
	existingOrdered := project.SortTasksPreOrderWBS(existingPtrs)
	existingWBSCodes := project.ComputeWBSCodes(existingOrdered)
	existingByWBS := make(map[string]*project.Task, len(existingOrdered))
	for i, t := range existingOrdered {
		existingByWBS[existingWBSCodes[i]] = t
	}

	members, _ := s.loadWorkspaceMembers(ctx, rc.TenantID, agg.Project.WorkspaceID)
	memberLookup := buildMemberLookup(members)

	var warnings []string

	calPlan, calWarnings := planMSPDICalendar(parsed, agg.Calendar, !opts.SkipCalendar)
	warnings = append(warnings, calWarnings...)
	// Baseline durations without an explicit Duration are measured on the calendar the schedule will use.
	scheduleCal := agg.Calendar
	if calPlan != nil && calPlan.preview.Apply {
		scheduleCal = calPlan.compiled
	}
	baselineNum := pickMSPDIBaselineNumber(parsed.Tasks)
	constraintSkipped := make(map[int][]string)

	// Index MSPDI resources & assignments.
	resByUID := make(map[int]mspdiResource, len(parsed.Resources))
	for _, r := range parsed.Resources {
		resByUID[r.UID] = r
	}
	assignsByTaskUID := make(map[int][]mspdiAssignment)
	for _, a := range parsed.Assignments {
		if a.ResourceUID > 0 {
			assignsByTaskUID[a.TaskUID] = append(assignsByTaskUID[a.TaskUID], a)
		}
	}

	minutesPerDay := parsed.MinutesPerDay
	if minutesPerDay <= 0 {
		minutesPerDay = 480
	}

	// First pass: collect real tasks, build WBS hierarchy from OutlineLevel, and map Task UID -> WBS code.
	type rawTaskItem struct {
		mt       mspdiTask
		staged   *stagedImportTask
		baseline importBaselineWindow
	}
	var items []rawTaskItem
	uidToWBS := make(map[int]string, len(parsed.Tasks))
	ancStack := [5]int{-1, -1, -1, -1, -1}
	var counters [6]int
	prevDepth := 0
	rowSeq := 0

	for _, mt := range parsed.Tasks {
		if mt.IsNull == 1 {
			continue
		}
		// Skip MS Project UID 0 / OutlineLevel 0 project summary root.
		if mt.UID == 0 || mt.OutlineLevel == 0 {
			continue
		}
		title := strings.TrimSpace(mt.Name)
		if title == "" {
			continue
		}
		rowSeq++
		if rowSeq > MaxImportRows {
			return nil, errs.New(CodeRowLimitExceeded, http.StatusUnprocessableEntity, "MSPDI_TASK_LIMIT_EXCEEDED",
				fmt.Sprintf("MS Project 导入单次最多支持 %d 条任务", MaxImportRows))
		}

		depth := mt.OutlineLevel
		if depth < 1 {
			depth = 1
		}

		st := &stagedImportTask{
			rowNumber:       rowSeq,
			depth:           depth,
			parentStagedIdx: -1,
			title:           title,
			description:     strings.TrimSpace(mt.Notes),
			itemType:        project.ItemTypeTask,
			status:          project.StatusTodo,
			priority:        mspdiPriorityToPhaseGrid(mt.Priority),
			hasPriority:     mt.Priority > 0,
			durHalfDays:     2,
			cStartSlot:      -1,
			allocationPct:   100,
		}

		if err := validateTitleLength(title); err != nil {
			st.conflictReason = err.Error()
		}

		if depth > 5 {
			st.conflictReason = fmt.Sprintf("任务「%s」大纲层级为 %d，超出 PhaseGrid 最大 5 层 WBS 限制", title, depth)
			st.depth = 5
		} else {
			if depth > prevDepth+1 {
				// Normalize skipped outline levels gracefully.
				depth = prevDepth + 1
				st.depth = depth
			}
			if depth > 1 && ancStack[depth-2] >= 0 {
				st.parentStagedIdx = ancStack[depth-2]
			}
			if depth > prevDepth {
				for k := prevDepth + 1; k <= depth; k++ {
					counters[k] = 0
				}
			} else if depth < prevDepth {
				for k := depth + 1; k <= 5; k++ {
					counters[k] = 0
				}
			}
			counters[depth]++
			var sb strings.Builder
			for k := 1; k <= depth; k++ {
				if k > 1 {
					sb.WriteByte('.')
				}
				sb.WriteString(strconv.Itoa(max(1, counters[k])))
			}
			wbs := sb.String()
			if cleanON := strings.TrimSpace(mt.OutlineNumber); cleanON != "" && cleanON != "0" {
				if segs, ok := parseDotWBS(cleanON); ok && len(segs) == depth {
					wbs = cleanON
				}
			}
			st.wbsCode = wbs
		}

		// Match existing task by WBS code for idempotent update support.
		if st.wbsCode != "" {
			if ex, ok := existingByWBS[st.wbsCode]; ok {
				st.matchedTask = ex
			}
		}

		// Duration & Milestone.
		durHalfDays, durOK := parseISO8601DurationToHalfDays(mt.Duration, minutesPerDay)
		if mt.Milestone == 1 {
			st.durHalfDays = 0
			st.hasDuration = true
			st.isMilestoneFlag = true
			st.milestoneName = title
			st.hasMilestone = true
		} else if durOK {
			st.durHalfDays = durHalfDays
			st.hasDuration = true
			if durHalfDays == 0 && mt.Summary == 0 {
				st.isMilestoneFlag = true
			}
		}

		// Progress & Status.
		pct := mt.PercentComplete
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		st.progressPct = pct
		st.hasProgress = true
		switch {
		case pct >= 100:
			st.status = project.StatusDone
			st.hasStatus = true
		case pct > 0:
			st.status = project.StatusInProgress
			st.hasStatus = true
		default:
			st.status = project.StatusTodo
			st.hasStatus = true
		}

		// Dates (ActualStart / ActualFinish / ConstraintDate / Start).
		if mt.ActualStart != "" {
			if slot, sErr := parseFlexibleDateToSlot(mt.ActualStart, false); sErr == nil && slot >= 0 {
				cp := slot
				st.actualStartSlot = &cp
				st.hasActualStart = true
			}
		}
		if mt.ActualFinish != "" {
			if slot, sErr := parseMSPDIFinishToSlot(mt.ActualFinish); sErr == nil && slot >= 0 {
				cp := slot
				st.actualEndSlot = &cp
				st.hasActualEnd = true
			}
		}
		if st.actualStartSlot != nil && st.actualEndSlot != nil && *st.actualEndSlot < *st.actualStartSlot {
			st.actualEndSlot = st.actualStartSlot
		}

		// PhaseGrid can only pin a start: honour Must Start On (2) and Start No Earlier Than (4). Every other
		// constraint is scheduled as soon as possible, anchored at the task's Start when it has no predecessors.
		hasPreds := len(mt.PredecessorLinks) > 0
		if mt.Summary == 0 {
			pinned := false
			switch mt.ConstraintType {
			case 2, 4:
				if mt.ConstraintDate != "" {
					if slot, sErr := parseFlexibleDateToSlot(mt.ConstraintDate, false); sErr == nil && slot >= 0 {
						st.cStartSlot = slot
						st.hasCStart = true
						pinned = true
					}
				}
			case 0:
			default:
				constraintSkipped[mt.ConstraintType] = append(constraintSkipped[mt.ConstraintType], title)
			}
			if !pinned && !hasPreds && mt.Start != "" {
				if slot, sErr := parseFlexibleDateToSlot(mt.Start, false); sErr == nil && slot >= 0 {
					st.cStartSlot = slot
					st.hasCStart = true
				}
			}
		}

		// Resource assignments -> primary assignee + collaborators.
		if mt.Summary == 0 {
			for _, a := range assignsByTaskUID[mt.UID] {
				res, ok := resByUID[a.ResourceUID]
				if !ok {
					continue
				}
				var uidPtr *string
				if res.EmailAddress != "" {
					uidPtr = resolveMemberID(res.EmailAddress, memberLookup)
				}
				if uidPtr == nil && res.Name != "" {
					uidPtr = resolveMemberID(res.Name, memberLookup)
				}
				if uidPtr == nil {
					if res.Name != "" {
						warnings = append(warnings, fmt.Sprintf("资源「%s」未匹配到当前工作空间成员，已跳过指派", res.Name))
					}
					continue
				}
				unitsPct := int(math.Round(a.Units * 100.0))
				if unitsPct <= 0 {
					unitsPct = 100
				}
				if st.assigneeID == nil {
					st.assigneeID = uidPtr
					st.hasAssignee = true
					if unitsPct < 10 {
						unitsPct = 10
					}
					if unitsPct > 200 {
						unitsPct = 200
					}
					st.allocationPct = unitsPct
					st.hasAllocation = true
				} else if *uidPtr != *st.assigneeID {
					if unitsPct > 100 {
						unitsPct = 100
					}
					st.collaborators = append(st.collaborators, project.TaskCollaborator{
						UserID:        *uidPtr,
						AllocationPct: unitsPct,
					})
				}
			}
		}

		myIdx := len(items)
		if st.depth >= 1 && st.depth <= 5 && st.conflictReason == "" {
			ancStack[st.depth-1] = myIdx
			for k := st.depth; k < 5; k++ {
				ancStack[k] = -1
			}
			prevDepth = st.depth
		}
		if st.wbsCode != "" {
			uidToWBS[mt.UID] = st.wbsCode
		}
		var bw importBaselineWindow
		if baselineNum >= 0 {
			for _, b := range mt.Baselines {
				if b.Number == baselineNum {
					bw = mspdiBaselineWindow(b, minutesPerDay, scheduleCal)
					break
				}
			}
		}
		items = append(items, rawTaskItem{mt: mt, staged: st, baseline: bw})
	}

	// Second pass: resolve PredecessorLink UIDs into WBS predecessor specs.
	staged := make([]*stagedImportTask, len(items))
	for i, it := range items {
		st := it.staged
		for _, pl := range it.mt.PredecessorLinks {
			if pl.CrossProject == 1 {
				warnings = append(warnings, fmt.Sprintf("任务「%s」包含跨项目外部依赖（UID=%d），已跳过", st.title, pl.PredecessorUID))
				continue
			}
			predWBS, ok := uidToWBS[pl.PredecessorUID]
			if !ok {
				if st.conflictReason == "" {
					st.conflictReason = fmt.Sprintf("前置依赖 UID=%d 在 XML 中不存在", pl.PredecessorUID)
				}
				break
			}
			depType := mspdiCodeToDepType(pl.Type)
			// MSPDI LinkLag is stored in tenths of minutes: 1 half-day = 4h = 240 min = 2400 tenths of minutes.
			lagHalfDays := int(math.Round(float64(pl.LinkLag) / 2400.0))
			if lagHalfDays < -730 || lagHalfDays > 730 {
				if st.conflictReason == "" {
					st.conflictReason = fmt.Sprintf("前置依赖滞后天数（%d 半天）超出允许范围", lagHalfDays)
				}
				break
			}
			st.preds = append(st.preds, parsedPredSpec{
				predRef:     predWBS,
				depType:     depType,
				lagHalfDays: lagHalfDays,
			})
		}
		staged[i] = st
	}

	for _, ct := range slices.Sorted(maps.Keys(constraintSkipped)) {
		titles := constraintSkipped[ct]
		sample := strings.Join(titles[:min(3, len(titles))], "」「")
		warnings = append(warnings, fmt.Sprintf("%d 个任务使用了「%s」约束（如「%s」），序格只支持开始时间约束，已按尽早开始排期",
			len(titles), mspdiConstraintName(ct), sample))
	}

	var blPlan *importBaselinePlan
	if baselineNum >= 0 {
		windows := make([]importBaselineWindow, len(items))
		for i, it := range items {
			windows[i] = it.baseline
		}
		blPlan = s.planMSPDIBaseline(ctx, rc.TenantID, projectID, agg, windows, staged, baselineNum, !opts.SkipBaseline)
	}

	contentHash := computeParamsHash([]byte("mspdi"), rawBytes, opts.hashBytes())
	plan := &importPlan{
		format:        "mspdi",
		confirmAction: "project.import_mspdi",
		contentHash:   contentHash,
		tasks:         staged,
		warnings:      warnings,
		calendar:      calPlan,
		baseline:      blPlan,
	}

	return s.planAndExecuteImport(ctx, rc, projectID, plan, dryRun, confirmToken)
}

// ParseMSPDIXML validates and unmarshals raw MSPDI XML bytes using Go stdlib encoding/xml.
func ParseMSPDIXML(raw []byte) (*mspdiProject, error) {
	if len(raw) == 0 {
		return nil, errs.New(CodeInvalidMSPDI, http.StatusUnprocessableEntity, "EMPTY_XML", "上传的 MS Project XML 文件为空")
	}
	if len(raw) > MaxMSPDIImportBytes {
		return nil, errs.New(CodeFileTooLarge, http.StatusRequestEntityTooLarge, "MSPDI_TOO_LARGE",
			fmt.Sprintf("MS Project XML 文件大小超出 %d MiB 上限", MaxMSPDIImportBytes/(1024*1024)))
	}
	// Detect proprietary binary .mpp OLE2 Compound File magic header.
	if len(raw) >= 8 && raw[0] == 0xD0 && raw[1] == 0xCF && raw[2] == 0x11 && raw[3] == 0xE0 {
		return nil, errs.New(CodeMPPUnsupported, http.StatusUnprocessableEntity, "MPP_BINARY_UNSUPPORTED", MPPGuidanceMessage)
	}
	// Strip UTF-8 BOM if present.
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '<' {
		return nil, errs.New(CodeInvalidMSPDI, http.StatusUnprocessableEntity, "NOT_XML_DOCUMENT", "文件内容不是合法的 XML 文档")
	}

	var doc mspdiProject
	if err := xml.Unmarshal(trimmed, &doc); err != nil {
		return nil, errs.New(CodeInvalidMSPDI, http.StatusUnprocessableEntity, "MALFORMED_MSPDI_XML", "解析 MS Project XML 失败，请确认文件为标准 MSPDI XML 格式").WithCause(err)
	}
	if !strings.EqualFold(doc.XMLName.Local, "Project") {
		return nil, errs.New(CodeInvalidMSPDI, http.StatusUnprocessableEntity, "MISSING_PROJECT_ROOT", "XML 根节点必须为 <Project>（标准 MS Project MSPDI 格式）")
	}
	return &doc, nil
}

// ============================================================================
// MSPDI Conversion Helpers
// ============================================================================

func slotToMSPDIDateTime(slot int, isFinish bool) string {
	if slot < 0 {
		slot = 0
	}
	iso, half := cpm.SlotToISODate(slot)
	if isFinish {
		if half == "AM" {
			return iso + "T12:00:00"
		}
		return iso + "T17:00:00"
	}
	if half == "PM" {
		return iso + "T13:00:00"
	}
	return iso + "T08:00:00"
}

func slotToMSPDIFinishDateTime(startSlot, endSlot int) string {
	if endSlot <= startSlot {
		return slotToMSPDIDateTime(startSlot, false)
	}
	eff := endSlot - 1
	if eff < 0 {
		eff = 0
	}
	return slotToMSPDIDateTime(eff, true)
}

func halfDaysToISO8601Duration(halfDays int) string {
	if halfDays <= 0 {
		return "PT0H0M0S"
	}
	return fmt.Sprintf("PT%dH0M0S", halfDays*4)
}

func hoursToISO8601Duration(hours float64) string {
	if hours <= 0 {
		return "PT0H0M0S"
	}
	totalMins := int(math.Round(hours * 60.0))
	h := totalMins / 60
	m := totalMins % 60
	return fmt.Sprintf("PT%dH%dM0S", h, m)
}

var iso8601DurRe = regexp.MustCompile(`^P(?:(\d+(?:\.\d+)?)D)?(?:T(?:(\d+(?:\.\d+)?)H)?(?:(\d+(?:\.\d+)?)M)?(?:(\d+(?:\.\d+)?)S)?)?$`)

func parseISO8601DurationToHalfDays(raw string, minutesPerDay int) (int, bool) {
	s := strings.TrimSpace(strings.ToUpper(raw))
	if s == "" {
		return 0, false
	}
	m := iso8601DurRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	if minutesPerDay <= 0 {
		minutesPerDay = 480
	}
	hoursPerDay := float64(minutesPerDay) / 60.0
	hoursPerHalfDay := hoursPerDay / 2.0
	if hoursPerHalfDay <= 0 {
		hoursPerHalfDay = 4.0
	}

	var totalHours float64
	if m[1] != "" {
		d, _ := strconv.ParseFloat(m[1], 64)
		totalHours += d * hoursPerDay
	}
	if m[2] != "" {
		h, _ := strconv.ParseFloat(m[2], 64)
		totalHours += h
	}
	if m[3] != "" {
		minVal, _ := strconv.ParseFloat(m[3], 64)
		totalHours += minVal / 60.0
	}
	if m[4] != "" {
		secVal, _ := strconv.ParseFloat(m[4], 64)
		totalHours += secVal / 3600.0
	}
	if totalHours <= 0 {
		return 0, true
	}
	hd := int(math.Round(totalHours / hoursPerHalfDay))
	if hd == 0 {
		hd = 1
	}
	if hd > 1460 {
		hd = 1460
	}
	return hd, true
}

// depTypeToMSPDICode encodes PhaseGrid DepType into standard MSPDI PredecessorLink Type (0=FF, 1=FS, 2=SF, 3=SS).
func depTypeToMSPDICode(dt cpm.DepType) int {
	switch dt {
	case cpm.DepFF:
		return 0
	case cpm.DepFS:
		return 1
	case cpm.DepSF:
		return 2
	case cpm.DepSS:
		return 3
	default:
		return 1
	}
}

func mspdiCodeToDepType(code *int) cpm.DepType {
	if code == nil {
		return cpm.DepFS
	}
	switch *code {
	case 0:
		return cpm.DepFF
	case 1:
		return cpm.DepFS
	case 2:
		return cpm.DepSF
	case 3:
		return cpm.DepSS
	default:
		return cpm.DepFS
	}
}

func phaseGridPriorityToMSPDI(p string) int {
	switch p {
	case project.PriorityLow:
		return 200
	case project.PriorityHigh:
		return 750
	case project.PriorityUrgent:
		return 900
	default:
		return 500
	}
}

func mspdiPriorityToPhaseGrid(v int) string {
	if v <= 0 {
		return project.PriorityMedium
	}
	switch {
	case v >= 850:
		return project.PriorityUrgent
	case v >= 650:
		return project.PriorityHigh
	case v <= 300:
		return project.PriorityLow
	default:
		return project.PriorityMedium
	}
}
