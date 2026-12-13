package events

// TaskCore (taskcollab) domain event constants and payloads (D09 §4.2 / §4.4).
const (
	AttachmentAdded   = "attachment.added"   // Payload AttachmentPayload
	AttachmentDeleted = "attachment.deleted" // Payload AttachmentPayload
	TaskWatcherAdded  = "task.watcher_added" // Payload TaskWatcherPayload

	TargetAttachment = "attachment"
)

// AttachmentPayload describes an uploaded or deleted attachment.
type AttachmentPayload struct {
	AttachmentID string `json:"attachmentId"`
	OwnerType    string `json:"ownerType"`
	OwnerID      string `json:"ownerId"`
	FileName     string `json:"fileName"`
	MimeType     string `json:"mimeType"`
	SizeBytes    int64  `json:"sizeBytes"`
	UploadedBy   string `json:"uploadedBy,omitempty"`
}

// TaskWatcherPayload describes a newly subscribed watcher on a task.
type TaskWatcherPayload struct {
	TaskID    string `json:"taskId"`
	TaskTitle string `json:"taskTitle,omitempty"`
	WatcherID string `json:"watcherId"`
}

func init() {
	AllTypes = append(AllTypes,
		AttachmentAdded,
		AttachmentDeleted,
		TaskWatcherAdded,
	)
}
