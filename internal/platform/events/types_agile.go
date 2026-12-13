package events

// Agile module domain event types (D09 §4.7).
const (
	SprintStarted = "sprint.started" // Payload SprintPayload
	SprintClosed  = "sprint.closed"  // Payload SprintPayload

	TargetSprint = "sprint"
)

// SprintPayload describes a started or closed sprint for downstream subscribers (notify, webhooks, reports).
type SprintPayload struct {
	SprintID         string `json:"sprintId"`
	Name             string `json:"name"`
	Goal             string `json:"goal,omitempty"`
	StartDate        string `json:"startDate"`
	EndDate          string `json:"endDate"`
	Status           string `json:"status"`
	CapacityPoints   int    `json:"capacityPoints"`
	TotalPoints      int    `json:"totalPoints"`
	CompletedPoints  int    `json:"completedPoints"`
	RemainingPoints  int    `json:"remainingPoints"`
	TotalTasks       int    `json:"totalTasks"`
	CompletedTasks   int    `json:"completedTasks"`
	RemainingTasks   int    `json:"remainingTasks"`
	UnfinishedAction string `json:"unfinishedAction,omitempty"`
	NextSprintID     string `json:"nextSprintId,omitempty"`
	MovedTaskCount   int    `json:"movedTaskCount,omitempty"`
}

func init() {
	AllTypes = append(AllTypes, SprintStarted, SprintClosed)
}
