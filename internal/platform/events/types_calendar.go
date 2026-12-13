package events

// Working-calendar domain event types.
const (
	// CalendarChanged is published once per project whose scheduling calendar changed: the project switched
	// calendars, its calendar was cloned for it, or the working days / date overrides of its calendar were
	// edited. Payload CalendarChangedPayload; ProjectID is the recomputed project.
	CalendarChanged = "calendar.changed"

	TargetCalendar = "calendar"
)

// Calendar change causes carried in CalendarChangedPayload.Cause.
const (
	CalendarCauseUpdate         = "calendar_update" // workspace calendar editor changed working days or overrides
	CalendarCauseProjectSwitch  = "project_switch"  // project switched to another existing calendar
	CalendarCauseProjectClone   = "project_clone"   // project switched to a fresh copy of its calendar
	CalendarCauseOverrideUpsert = "override_upsert" // one date's override set from the project (gantt) view
	CalendarCauseOverrideRemove = "override_remove" // one date's override removed from the project view
)

// CalendarChangedPayload describes the calendar a project schedules against after the change.
type CalendarChangedPayload struct {
	CalendarID         string          `json:"calendarId"`
	CalendarName       string          `json:"calendarName"`
	PreviousCalendarID string          `json:"previousCalendarId,omitempty"` // set when the project switched calendars
	Cause              string          `json:"cause"`
	Date               string          `json:"date,omitempty"` // override_upsert / override_remove
	Mode               string          `json:"mode,omitempty"` // override_upsert
	NewRev             int64           `json:"newRev"`
	ScheduleShifts     []ScheduleShift `json:"scheduleShifts,omitempty"`
}

func init() {
	AllTypes = append(AllTypes, CalendarChanged)
}
