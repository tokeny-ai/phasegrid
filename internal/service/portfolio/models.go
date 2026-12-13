package portfolio

// Portfolio & Reports module domain error codes.
const (
	CodeInvalidInput       = "PHG_PTF_INVALID_INPUT"
	CodeNotFound           = "PHG_PTF_NOT_FOUND"
	CodeCrossDepNotFound   = "PHG_PTF_CROSSDEP_NOT_FOUND"
	CodeCrossDepDuplicate  = "PHG_PTF_CROSSDEP_DUPLICATE"
	CodeCrossDepSameProj   = "PHG_PTF_CROSSDEP_SAME_PROJECT"
	CodeCrossDepCycle      = "PHG_PTF_CROSSDEP_CYCLE"
	CodeCrossDepSummary    = "PHG_PTF_CROSSDEP_SUMMARY_TARGET"
	CodeProjectReadonly    = "PHG_PTF_PROJECT_READONLY"
	CodeServiceUnavailable = "PHG_PTF_SERVICE_UNAVAILABLE"
)

// Cross-dependency target & link type constants.
const (
	PredTargetTask      = "task"
	PredTargetMilestone = "milestone"

	CrossDepFS = "FS"
	CrossDepSS = "SS"

	// MaxHourlyCostRateCents caps configured hourly cost rate at 1,000,000 CNY/hour.
	MaxHourlyCostRateCents int64 = 100_000_000
	MaxCrossDepLagHalfDays       = 1460
)

// ============================================================================
// Portfolios CRUD DTOs & Commands
// ============================================================================

// PortfolioDTO describes a workspace-scoped project portfolio.
type PortfolioDTO struct {
	ID                  string   `json:"id"`
	WorkspaceID         string   `json:"workspaceId"`
	Name                string   `json:"name"`
	Description         string   `json:"description"`
	OwnerID             string   `json:"ownerId"`
	OwnerName           string   `json:"ownerName"`
	HourlyCostRateCents int64    `json:"hourlyCostRateCents"`
	ProjectIDs          []string `json:"projectIds"`
	ProjectCount        int      `json:"projectCount"`
	AvgHealthScore      int      `json:"avgHealthScore"`
	AvgProgressPct      int      `json:"avgProgressPct"`
	CreatedBy           string   `json:"createdBy"`
	CreatedAtMs         int64    `json:"createdAtMs"`
	UpdatedAtMs         int64    `json:"updatedAtMs"`
}

// CreatePortfolioCmd creates a new portfolio inside a workspace.
type CreatePortfolioCmd struct {
	Name                string   `json:"name"`
	Description         string   `json:"description"`
	HourlyCostRateCents int64    `json:"hourlyCostRateCents"`
	ProjectIDs          []string `json:"projectIds,omitempty"`
}

// UpdatePortfolioCmd partially updates a portfolio's metadata, cost rate, or project set.
type UpdatePortfolioCmd struct {
	Name                *string   `json:"name"`
	Description         *string   `json:"description"`
	OwnerID             *string   `json:"ownerId"`
	HourlyCostRateCents *int64    `json:"hourlyCostRateCents"`
	ProjectIDs          *[]string `json:"projectIds"`
}

// ============================================================================
// Portfolio Overview & Cross-Project Gantt DTOs
// ============================================================================

// OverviewQuery filters the portfolio overview board.
type OverviewQuery struct {
	PortfolioID string
	FolderID    string
	OwnerID     string
	Status      string
}

// PortfolioOverviewDTO aggregates all visible projects in a workspace or portfolio.
type PortfolioOverviewDTO struct {
	WorkspaceID         string                   `json:"workspaceId"`
	PortfolioID         string                   `json:"portfolioId,omitempty"`
	PortfolioName       string                   `json:"portfolioName,omitempty"`
	HourlyCostRateCents int64                    `json:"hourlyCostRateCents"`
	Summary             PortfolioSummaryMetrics  `json:"summary"`
	Projects            []PortfolioProjectCard   `json:"projects"`
	Folders             []FilterOptionDTO        `json:"folders"`
	Owners              []FilterOptionDTO        `json:"owners"`
	GeneratedAtMs       int64                    `json:"generatedAtMs"`
}

// FilterOptionDTO powers SelectDropdown filter pickers on the overview board.
type FilterOptionDTO struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	AvatarColor string `json:"avatarColor,omitempty"`
}

// PortfolioSummaryMetrics summarizes health, progress, milestones, RAID, and hours across projects.
type PortfolioSummaryMetrics struct {
	TotalProjects      int     `json:"totalProjects"`
	ActiveProjects     int     `json:"activeProjects"`
	OnTrackCount       int     `json:"onTrackCount"`
	AtRiskCount        int     `json:"atRiskCount"`
	OffTrackCount      int     `json:"offTrackCount"`
	AvgHealthScore     int     `json:"avgHealthScore"`
	AvgProgressPct     int     `json:"avgProgressPct"`
	TotalMilestones    int     `json:"totalMilestones"`
	AchievedMilestones int     `json:"achievedMilestones"`
	OverdueMilestones  int     `json:"overdueMilestones"`
	AtRiskMilestones   int     `json:"atRiskMilestones"`
	TotalOpenRaids     int     `json:"totalOpenRaids"`
	TotalHighRaids     int     `json:"totalHighRaids"`
	TotalPlannedHours  float64 `json:"totalPlannedHours"`
	TotalLoggedHours   float64 `json:"totalLoggedHours"`
	TotalCrossDeps     int     `json:"totalCrossDeps"`
}

// PortfolioProjectCard is one project entry in the portfolio board & table.
type PortfolioProjectCard struct {
	ProjectID            string               `json:"projectId"`
	Code                 string               `json:"code"`
	Name                 string               `json:"name"`
	Description          string               `json:"description,omitempty"`
	Status               string               `json:"status"`
	HealthStatus         string               `json:"healthStatus"`
	HealthScore          int                  `json:"healthScore"`
	ProgressPct          int                  `json:"progressPct"`
	OwnerID              string               `json:"ownerId"`
	OwnerName            string               `json:"ownerName"`
	OwnerAvatarColor     string               `json:"ownerAvatarColor"`
	FolderID             string               `json:"folderId,omitempty"`
	FolderName           string               `json:"folderName,omitempty"`
	TaskCount            int                  `json:"taskCount"`
	CriticalTaskCount    int                  `json:"criticalTaskCount"`
	CalcStartSlot        int                  `json:"calcStartSlot"`
	CalcEndSlot          int                  `json:"calcEndSlot"`
	StartDate            string               `json:"startDate"`
	EndDate              string               `json:"endDate"`
	HasActiveBaseline    bool                 `json:"hasActiveBaseline"`
	BaselineEndSlot      int                  `json:"baselineEndSlot,omitempty"`
	BaselineEndDate      string               `json:"baselineEndDate,omitempty"`
	BaselineSlipHalfDays int                  `json:"baselineSlipHalfDays"`
	BaselineSlipDays     float64              `json:"baselineSlipDays"`
	MilestonesTotal      int                  `json:"milestonesTotal"`
	MilestonesAchieved   int                  `json:"milestonesAchieved"`
	MilestonesOverdue    int                  `json:"milestonesOverdue"`
	MilestonesAtRisk     int                  `json:"milestonesAtRisk"`
	UpcomingMilestones   []MilestoneBriefDTO  `json:"upcomingMilestones"`
	OpenRaidCount        int                  `json:"openRaidCount"`
	HighRaidCount        int                  `json:"highRaidCount"`
	TopRaids             []RaidBriefDTO       `json:"topRaids,omitempty"`
	PlannedHours         float64              `json:"plannedHours"`
	LoggedHours          float64              `json:"loggedHours"`
	PortfolioIDs         []string             `json:"portfolioIds,omitempty"`
	UpdatedAtMs          int64                `json:"updatedAtMs"`
}

// MilestoneBriefDTO is a compact milestone summary shown on portfolio cards and cross-project Gantt.
type MilestoneBriefDTO struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	TargetSlot    int    `json:"targetSlot"`
	TargetDate    string `json:"targetDate"`
	PredictedSlot int    `json:"predictedSlot"`
	PredictedDate string `json:"predictedDate"`
	SlipHalfDays  int    `json:"slipHalfDays"`
}

// RaidBriefDTO is a compact RAID item summary resiliently loaded when phg_raid_items exists.
type RaidBriefDTO struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Title  string `json:"title"`
	Level  string `json:"level"`
	Status string `json:"status"`
}

// CrossProjectGanttDTO powers the read-only cross-project timeline with expandable milestones & critical tasks.
type CrossProjectGanttDTO struct {
	WorkspaceID       string                  `json:"workspaceId"`
	PortfolioID       string                  `json:"portfolioId,omitempty"`
	MinSlot           int                     `json:"minSlot"`
	MaxSlot           int                     `json:"maxSlot"`
	TodaySlot         int                     `json:"todaySlot"`
	MinDate           string                  `json:"minDate"`
	MaxDate           string                  `json:"maxDate"`
	TodayDate         string                  `json:"todayDate"`
	Projects          []CrossGanttProjectRow  `json:"projects"`
	CrossDependencies []CrossDependencyDTO    `json:"crossDependencies"`
}

// CrossGanttProjectRow represents one project summary bar plus expandable milestones & critical path leaves.
type CrossGanttProjectRow struct {
	ProjectID         string                `json:"projectId"`
	Code              string                `json:"code"`
	Name              string                `json:"name"`
	Status            string                `json:"status"`
	HealthStatus      string                `json:"healthStatus"`
	HealthScore       int                   `json:"healthScore"`
	ProgressPct       int                   `json:"progressPct"`
	OwnerID           string                `json:"ownerId"`
	OwnerName         string                `json:"ownerName"`
	StartSlot         int                   `json:"startSlot"`
	EndSlot           int                   `json:"endSlot"`
	StartDate         string                `json:"startDate"`
	EndDate           string                `json:"endDate"`
	BaselineEndSlot   int                   `json:"baselineEndSlot,omitempty"`
	BaselineEndDate   string                `json:"baselineEndDate,omitempty"`
	TaskCount         int                   `json:"taskCount"`
	CriticalTaskCount int                   `json:"criticalTaskCount"`
	Milestones        []MilestoneBriefDTO   `json:"milestones"`
	CriticalTasks     []CrossGanttTaskItem  `json:"criticalTasks"`
}

// CrossGanttTaskItem is one critical-path leaf task displayed when expanding a project row.
type CrossGanttTaskItem struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	Status           string `json:"status"`
	ProgressPct      int    `json:"progressPct"`
	StartSlot        int    `json:"startSlot"`
	EndSlot          int    `json:"endSlot"`
	StartDate        string `json:"startDate"`
	EndDate          string `json:"endDate"`
	DurationHalfDays int    `json:"durationHalfDays"`
	AssigneeID       string `json:"assigneeId,omitempty"`
	AssigneeName     string `json:"assigneeName,omitempty"`
}

// ============================================================================
// Cross-Project Resource Workload Heatmap DTOs
// ============================================================================

// CrossProjectWorkloadDTO aggregates per-member weekly load across all active workspace projects.
type CrossProjectWorkloadDTO struct {
	WorkspaceID      string                     `json:"workspaceId"`
	PortfolioID      string                     `json:"portfolioId,omitempty"`
	WarnThresholdPct int                        `json:"warnThresholdPct"`
	StartDate        string                     `json:"startDate"`
	EndDate          string                     `json:"endDate"`
	Weeks            []WorkloadWeekBucket       `json:"weeks"`
	Members          []CrossMemberWorkloadRow   `json:"members"`
	Summary          CrossWorkloadSummary       `json:"summary"`
}

// WorkloadWeekBucket describes one Monday-Sunday column of the resource heatmap.
type WorkloadWeekBucket struct {
	WeekStart string `json:"weekStart"` // YYYY-MM-DD (Monday)
	WeekEnd   string `json:"weekEnd"`   // YYYY-MM-DD (Sunday)
	Label     string `json:"label"`     // e.g. "05/04~05/10"
	StartSlot int    `json:"startSlot"`
	EndSlot   int    `json:"endSlot"`
}

// CrossWorkloadSummary gives top-level overload counts.
type CrossWorkloadSummary struct {
	MemberCount           int `json:"memberCount"`
	OverloadedMemberCount int `json:"overloadedMemberCount"`
	OverloadedCellCount   int `json:"overloadedCellCount"`
	PeakLoadPct           int `json:"peakLoadPct"`
}

// CrossMemberWorkloadRow represents one member's weekly cells across all projects.
type CrossMemberWorkloadRow struct {
	UserID            string                   `json:"userId"`
	UserName          string                   `json:"userName"`
	AvatarColor       string                   `json:"avatarColor"`
	PeakLoadPct       int                      `json:"peakLoadPct"`
	OverloadedWeeks   int                      `json:"overloadedWeeks"`
	ActiveProjectCnt  int                      `json:"activeProjectCount"`
	Cells             []CrossWorkloadWeekCell  `json:"cells"`
}

// CrossWorkloadWeekCell is one (member, week) cell in the heatmap.
type CrossWorkloadWeekCell struct {
	WeekStart           string                      `json:"weekStart"`
	PeakLoadPct         int                         `json:"peakLoadPct"`
	AvgLoadPct          int                         `json:"avgLoadPct"`
	OverloadedSlotCount int                         `json:"overloadedSlotCount"`
	IsOverloaded        bool                        `json:"isOverloaded"`
	Tasks               []WorkloadTaskAllocation    `json:"tasks"`
	CollidingTasks      []WorkloadTaskAllocation    `json:"collidingTasks,omitempty"`
}

// WorkloadTaskAllocation details one task's allocation share (as assignee or collaborator) in a week.
type WorkloadTaskAllocation struct {
	ProjectID     string `json:"projectId"`
	ProjectCode   string `json:"projectCode"`
	ProjectName   string `json:"projectName"`
	TaskID        string `json:"taskId"`
	TaskTitle     string `json:"taskTitle"`
	Role          string `json:"role"` // "assignee" | "collaborator"
	AllocationPct int    `json:"allocationPct"`
	StartSlot     int    `json:"startSlot"`
	EndSlot       int    `json:"endSlot"`
	StartDate     string `json:"startDate"`
	EndDate       string `json:"endDate"`
}

// ============================================================================
// Cross-Project Dependencies DTOs & Commands
// ============================================================================

// CrossDependencyDTO describes one external predecessor link across two projects.
type CrossDependencyDTO struct {
	ID                string `json:"id"`
	WorkspaceID       string `json:"workspaceId"`
	PredProjectID     string `json:"predProjectId"`
	PredProjectCode   string `json:"predProjectCode"`
	PredProjectName   string `json:"predProjectName"`
	PredTargetType    string `json:"predTargetType"` // "task" | "milestone"
	PredTargetID      string `json:"predTargetId"`
	PredTargetTitle   string `json:"predTargetTitle"`
	PredTargetStatus  string `json:"predTargetStatus"`
	PredStartSlot     int    `json:"predStartSlot"`
	PredEndSlot       int    `json:"predEndSlot"`
	PredStartDate     string `json:"predStartDate"`
	PredEndDate       string `json:"predEndDate"`
	SuccProjectID     string `json:"succProjectId"`
	SuccProjectCode   string `json:"succProjectCode"`
	SuccProjectName   string `json:"succProjectName"`
	SuccTaskID        string `json:"succTaskId"`
	SuccTaskTitle     string `json:"succTaskTitle"`
	SuccTaskStatus    string `json:"succTaskStatus"`
	SuccStartSlot     int    `json:"succStartSlot"`
	SuccEndSlot       int    `json:"succEndSlot"`
	SuccStartDate     string `json:"succStartDate"`
	SuccEndDate       string `json:"succEndDate"`
	SuccAssigneeID    string `json:"succAssigneeId,omitempty"`
	SuccAssigneeName  string `json:"succAssigneeName,omitempty"`
	DepType           string `json:"depType"` // "FS" | "SS"
	LagHalfDays       int    `json:"lagHalfDays"`
	LastSyncedSlot    int    `json:"lastSyncedSlot"`
	Direction         string `json:"direction,omitempty"` // "upstream" | "downstream" (project-scoped list)
	IsDelayed         bool   `json:"isDelayed"`
	CreatedBy         string `json:"createdBy"`
	CreatedAtMs       int64  `json:"createdAtMs"`
	UpdatedAtMs       int64  `json:"updatedAtMs"`
}

// CreateCrossDepCmd creates a cross-project predecessor -> successor link.
type CreateCrossDepCmd struct {
	PredProjectID  string `json:"predProjectId"`
	PredTargetType string `json:"predTargetType"` // "task" | "milestone"
	PredTargetID   string `json:"predTargetId"`
	SuccProjectID  string `json:"succProjectId"`
	SuccTaskID     string `json:"succTaskId"`
	DepType        string `json:"depType"` // "FS" | "SS"
	LagHalfDays    int    `json:"lagHalfDays"`
}

// CrossDepTargetCatalogDTO provides lightweight picker options for selecting external tasks & milestones.
type CrossDepTargetCatalogDTO struct {
	ProjectID  string                       `json:"projectId"`
	Code       string                       `json:"code"`
	Name       string                       `json:"name"`
	Status     string                       `json:"status"`
	Tasks      []CrossDepTargetOption       `json:"tasks"`
	Milestones []CrossDepTargetOption       `json:"milestones"`
}

// CrossDepTargetOption is a single selectable task or milestone in another project.
type CrossDepTargetOption struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	IsSummary bool   `json:"isSummary,omitempty"`
	StartDate string `json:"startDate,omitempty"`
	EndDate   string `json:"endDate,omitempty"`
}

// ============================================================================
// Reports Center & Earned Value (SPI / CPI) DTOs
// ============================================================================

// ProjectReportDTO is the comprehensive project analytics payload for Reports Center.
type ProjectReportDTO struct {
	ProjectID     string                    `json:"projectId"`
	WorkspaceID   string                    `json:"workspaceId"`
	ProjectCode   string                    `json:"projectCode"`
	ProjectName   string                    `json:"projectName"`
	ProjectStatus string                    `json:"projectStatus"`
	HealthStatus  string                    `json:"healthStatus"`
	HealthScore   int                       `json:"healthScore"`
	ProgressPct   int                       `json:"progressPct"`
	TaskCount     int                       `json:"taskCount"`
	DoneCount     int                       `json:"doneCount"`
	TodayDate     string                    `json:"todayDate"`
	StatusCounts  StatusCountBreakdown      `json:"statusCounts"`
	EVM           EVMReport                 `json:"evm"`
	Variance      ScheduleVarianceSummary   `json:"variance"`
	Burndown      []BurndownPoint           `json:"burndown"`
	CFD           []CFDPoint                `json:"cfd"`
	Milestones    MilestoneAttainmentReport `json:"milestones"`
	Members       []MemberReportRow         `json:"members"`
	Timesheet     TimesheetReportSummary    `json:"timesheet"`
	RAID          RaidReportSummary         `json:"raid"`
	GeneratedAtMs int64                     `json:"generatedAtMs"`
}

// WorkspaceReportDTO aggregates reports across all visible workspace projects (or a portfolio).
type WorkspaceReportDTO struct {
	WorkspaceID   string                    `json:"workspaceId"`
	PortfolioID   string                    `json:"portfolioId,omitempty"`
	PortfolioName string                    `json:"portfolioName,omitempty"`
	ProjectCount  int                       `json:"projectCount"`
	AvgHealth     int                       `json:"avgHealthScore"`
	AvgProgress   int                       `json:"avgProgressPct"`
	TodayDate     string                    `json:"todayDate"`
	StatusCounts  StatusCountBreakdown      `json:"statusCounts"`
	EVM           EVMReport                 `json:"evm"`
	Variance      ScheduleVarianceSummary   `json:"variance"`
	Burndown      []BurndownPoint           `json:"burndown"`
	CFD           []CFDPoint                `json:"cfd"`
	Milestones    MilestoneAttainmentReport `json:"milestones"`
	Members       []MemberReportRow         `json:"members"`
	Timesheet     TimesheetReportSummary    `json:"timesheet"`
	RAID          RaidReportSummary         `json:"raid"`
	Projects      []WorkspaceReportProjRow  `json:"projects"`
	GeneratedAtMs int64                     `json:"generatedAtMs"`
}

// WorkspaceReportProjRow compares individual projects inside the workspace report.
type WorkspaceReportProjRow struct {
	ProjectID        string   `json:"projectId"`
	Code             string   `json:"code"`
	Name             string   `json:"name"`
	Status           string   `json:"status"`
	HealthStatus     string   `json:"healthStatus"`
	HealthScore      int      `json:"healthScore"`
	ProgressPct      int      `json:"progressPct"`
	SPI              float64  `json:"spi"`
	CPI              *float64 `json:"cpi,omitempty"`
	PlannedHours     float64  `json:"plannedHours"`
	EarnedHours      float64  `json:"earnedHours"`
	ActualHours      float64  `json:"actualHours"`
	BaselineSlipDays float64  `json:"baselineSlipDays"`
	MilestoneRatePct int      `json:"milestoneRatePct"`
}

// StatusCountBreakdown holds leaf task counts across the 6 active states.
type StatusCountBreakdown struct {
	Backlog    int `json:"backlog"`
	Todo       int `json:"todo"`
	InProgress int `json:"inProgress"`
	Blocked    int `json:"blocked"`
	InReview   int `json:"inReview"`
	Done       int `json:"done"`
	Total      int `json:"total"`
}

// EVMReport carries Earned Value Management metrics (SPI always; CPI only when hourlyCostRateCents > 0 & AC > 0).
type EVMReport struct {
	PlannedHours        float64  `json:"plannedHours"` // Total BAC in hours
	PVHours             float64  `json:"pvHours"`      // Planned Value up to today
	EVHours             float64  `json:"evHours"`      // Earned Value (planned * progressPct/100)
	ACHours             float64  `json:"acHours"`      // Actual logged hours (from timesheets)
	SPI                 float64  `json:"spi"`          // EV / PV (1.0 when PV == 0)
	SPIStatus           string   `json:"spiStatus"`    // ahead | on_track | at_risk | off_track
	HourlyCostRateCents int64    `json:"hourlyCostRateCents"`
	CostEnabled         bool     `json:"costEnabled"`
	CPI                 *float64 `json:"cpi,omitempty"`             // Omitted when hourlyCostRateCents == 0 or AC == 0 (D09 §7 #5)
	PlannedCostCny      *float64 `json:"plannedCostCny,omitempty"`  // BAC * rate
	EarnedCostCny       *float64 `json:"earnedCostCny,omitempty"`   // EV * rate
	ActualCostCny       *float64 `json:"actualCostCny,omitempty"`   // AC * rate
}

// ScheduleVarianceSummary summarizes baseline and actual-vs-planned schedule variance.
type ScheduleVarianceSummary struct {
	HasActiveBaseline        bool                  `json:"hasActiveBaseline"`
	BaselineEndDate          string                `json:"baselineEndDate,omitempty"`
	CurrentEndDate           string                `json:"currentEndDate,omitempty"`
	BaselineVarianceHalfDays int                   `json:"baselineVarianceHalfDays"`
	BaselineVarianceDays     float64               `json:"baselineVarianceDays"`
	AvgStartVarianceDays     float64               `json:"avgStartVarianceDays"`
	AvgFinishVarianceDays    float64               `json:"avgFinishVarianceDays"`
	TasksWithActualDates     int                   `json:"tasksWithActualDates"`
	OnTimeCompletedTasks     int                   `json:"onTimeCompletedTasks"`
	LateCompletedTasks       int                   `json:"lateCompletedTasks"`
	TaskVariances            []TaskVarianceDetail  `json:"taskVariances"`
}

// TaskVarianceDetail captures per-task planned vs actual vs baseline schedule variance.
type TaskVarianceDetail struct {
	TaskID             string   `json:"taskId"`
	Title              string   `json:"title"`
	Status             string   `json:"status"`
	IsCritical         bool     `json:"isCritical"`
	PlannedStartDate   string   `json:"plannedStartDate"`
	PlannedEndDate     string   `json:"plannedEndDate"`
	ActualStartDate    string   `json:"actualStartDate,omitempty"`
	ActualEndDate      string   `json:"actualEndDate,omitempty"`
	StartVarianceDays  *float64 `json:"startVarianceDays,omitempty"`
	FinishVarianceDays *float64 `json:"finishVarianceDays,omitempty"`
	BaselineSlipDays   *float64 `json:"baselineSlipDays,omitempty"`
}

// BurndownPoint is one date coordinate on the ideal vs actual burndown chart.
type BurndownPoint struct {
	Date                 string   `json:"date"`
	IdealRemainingTasks  float64  `json:"idealRemainingTasks"`
	ActualRemainingTasks *float64 `json:"actualRemainingTasks,omitempty"`
	IdealRemainingHours  float64  `json:"idealRemainingHours"`
	ActualRemainingHours *float64 `json:"actualRemainingHours,omitempty"`
}

// CFDPoint is one daily slice of the Cumulative Flow Diagram.
type CFDPoint struct {
	Date       string `json:"date"`
	Backlog    int    `json:"backlog"`
	Todo       int    `json:"todo"`
	InProgress int    `json:"inProgress"`
	Blocked    int    `json:"blocked"`
	InReview   int    `json:"inReview"`
	Done       int    `json:"done"`
	Total      int    `json:"total"`
}

// MilestoneAttainmentReport summarizes milestone attainment outcomes and rates.
type MilestoneAttainmentReport struct {
	Total             int                       `json:"total"`
	AchievedOnTime    int                       `json:"achievedOnTime"`
	AchievedLate      int                       `json:"achievedLate"`
	AtRisk            int                       `json:"atRisk"`
	Overdue           int                       `json:"overdue"`
	Upcoming          int                       `json:"upcoming"`
	AttainmentRatePct int                       `json:"attainmentRatePct"`
	CompletionRatePct int                       `json:"completionRatePct"`
	Items             []MilestoneAttainmentItem `json:"items"`
}

// MilestoneAttainmentItem details one milestone's target, prediction, and attainment outcome.
type MilestoneAttainmentItem struct {
	ID            string  `json:"id"`
	ProjectID     string  `json:"projectId,omitempty"`
	ProjectCode   string  `json:"projectCode,omitempty"`
	Name          string  `json:"name"`
	Status        string  `json:"status"`
	Outcome       string  `json:"outcome"` // achieved_on_time | achieved_late | at_risk | overdue | upcoming
	TargetDate    string  `json:"targetDate"`
	PredictedDate string  `json:"predictedDate"`
	SlipDays      float64 `json:"slipDays"`
}

// MemberReportRow aggregates task completion, on-time delivery, and hours per member.
type MemberReportRow struct {
	UserID            string  `json:"userId"`
	UserName          string  `json:"userName"`
	AvatarColor       string  `json:"avatarColor"`
	TotalTasks        int     `json:"totalTasks"`
	DoneTasks         int     `json:"doneTasks"`
	InProgressTasks   int     `json:"inProgressTasks"`
	BlockedTasks      int     `json:"blockedTasks"`
	OverdueTasks      int     `json:"overdueTasks"`
	CollaboratorTasks int     `json:"collaboratorTasks"`
	CompletionRatePct int     `json:"completionRatePct"`
	OnTimeDoneTasks   int     `json:"onTimeDoneTasks"`
	OnTimeRatePct     int     `json:"onTimeRatePct"`
	PlannedHours      float64 `json:"plannedHours"`
	LoggedHours       float64 `json:"loggedHours"`
}

// TimesheetReportSummary resiliently summarizes timesheet entries if the timesheet table exists.
type TimesheetReportSummary struct {
	Available        bool                       `json:"available"`
	TotalLoggedHours float64                    `json:"totalLoggedHours"`
	PlannedHours     float64                    `json:"plannedHours"`
	VarianceHours    float64                    `json:"varianceHours"`
	ByCategory       []TimesheetCategoryBucket  `json:"byCategory"`
	ByStatus         []TimesheetStatusBucket    `json:"byStatus"`
	ByMember         []TimesheetMemberBucket    `json:"byMember"`
}

type TimesheetCategoryBucket struct {
	Category string  `json:"category"`
	Label    string  `json:"label"`
	Hours    float64 `json:"hours"`
}

type TimesheetStatusBucket struct {
	Status string  `json:"status"`
	Label  string  `json:"label"`
	Hours  float64 `json:"hours"`
}

type TimesheetMemberBucket struct {
	UserID   string  `json:"userId"`
	UserName string  `json:"userName"`
	Hours    float64 `json:"hours"`
}

// RaidReportSummary resiliently summarizes RAID items if phg_raid_items exists.
type RaidReportSummary struct {
	Available   bool            `json:"available"`
	Total       int             `json:"total"`
	OpenCount   int             `json:"openCount"`
	ClosedCount int             `json:"closedCount"`
	ByType      map[string]int  `json:"byType"`
	ByLevel     map[string]int  `json:"byLevel"`
	TopItems    []RaidBriefDTO  `json:"topItems,omitempty"`
}

// ExportResult holds the rendered binary payload and HTTP headers for report exports.
type ExportResult struct {
	ContentType string
	Filename    string
	Data        []byte
}
