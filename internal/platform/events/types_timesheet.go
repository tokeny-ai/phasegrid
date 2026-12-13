package events

// Timesheet module domain event types (D09 §4.6).
const (
	TimesheetSubmitted = "timesheet.submitted" // Payload TimesheetPeriodPayload
	TimesheetApproved  = "timesheet.approved"  // Payload TimesheetPeriodPayload
	TimesheetRejected  = "timesheet.rejected"  // Payload TimesheetPeriodPayload

	TargetTimesheetPeriod = "timesheet_period"
)

// TimesheetPeriodPayload describes a submitted, approved, or rejected weekly timesheet period.
type TimesheetPeriodPayload struct {
	PeriodID  string `json:"periodId"`
	UserID    string `json:"userId"`
	WeekStart string `json:"weekStart"`
	Reviewer  string `json:"reviewer,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func init() {
	AllTypes = append(AllTypes, TimesheetSubmitted, TimesheetApproved, TimesheetRejected)
}
