package core

// Attachment is public metadata only. Content and private storage names never
// travel through task JSON or events.
type Attachment struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MIMEType string `json:"mime_type"`
	Size     int64  `json:"size"`
	Kind     string `json:"kind"`
}

const (
	MaxAttachments         = 4
	MaxAttachmentBytes     = 8 << 20
	MaxAttachmentTextBytes = 128 << 10
	// Base64 is 4/3 larger. Reserve ample room for the ordinary prompt and
	// JSON escaping below Pi's strict 8 MiB record limit.
	MaxAttachmentImageBytes = 4 << 20
)

// AttachmentScope is the immutable draft destination. An empty project-chat
// conversation denotes a NEW conversation, never whichever thread is latest.
type AttachmentScope struct {
	ProjectID      string
	ConversationID string
	Channel        string
	EmployeeID     string
}
