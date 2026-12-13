package events

// Project-level access control (access) domain event constants and payloads (D09 §4.14).
const (
	ProjectMemberAdded       = "project.member_added"       // Payload ProjectMemberPayload
	ProjectMemberRemoved     = "project.member_removed"     // Payload ProjectMemberPayload
	ProjectVisibilityChanged = "project.visibility_changed" // Payload ProjectVisibilityPayload

	TargetProjectMember = "project_member"
)

// ProjectMemberPayload describes a project member override upsert or removal.
// Field names match notify module's listener expectations (userId, role, projectName).
type ProjectMemberPayload struct {
	ProjectID    string `json:"projectId"`
	ProjectName  string `json:"projectName,omitempty"`
	UserID       string `json:"userId"`
	Role         string `json:"role"`
	PreviousRole string `json:"previousRole,omitempty"`
}

// ProjectVisibilityPayload describes a change to a project's visibility mode ('workspace' | 'private').
type ProjectVisibilityPayload struct {
	ProjectID          string `json:"projectId"`
	ProjectName        string `json:"projectName,omitempty"`
	PreviousVisibility string `json:"previousVisibility"`
	Visibility         string `json:"visibility"`
}

func init() {
	AllTypes = append(AllTypes,
		ProjectMemberAdded,
		ProjectMemberRemoved,
		ProjectVisibilityChanged,
	)
}
