package events

// Portfolio module domain event types (D09 §4.9).
const (
	CrossDepDelayed = "crossdep.delayed" // Payload CrossDepDelayedPayload

	TargetCrossDependency = "cross_dependency"
	TargetPortfolio       = "portfolio"
)

// CrossDepDelayedPayload describes an external predecessor slip that delayed a successor task in another project.
type CrossDepDelayedPayload struct {
	SuccessorProjectID string `json:"successorProjectId"`
	SuccessorTaskID    string `json:"successorTaskId"`
	// PredecessorProjectID lets consumers hide PredecessorTitle from recipients who cannot see that project.
	PredecessorProjectID string `json:"predecessorProjectId"`
	PredecessorTitle     string `json:"predecessorTitle"`
	ShiftHalfDays        int    `json:"shiftHalfDays"`
	SuccessorAssigneeID  string `json:"successorAssigneeId,omitempty"`
}

func init() {
	AllTypes = append(AllTypes, CrossDepDelayed)
}
