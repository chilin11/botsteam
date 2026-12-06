package core

// Attachment is public metadata only. Content and private storage names never
// travel through task JSON or events. WorkspacePath is the project-relative
// copy the Bot can read with its tools, empty until the turn saved it.
type Attachment struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	MIMEType      string `json:"mime_type"`
	Size          int64  `json:"size"`
	Kind          string `json:"kind"`
	WorkspacePath string `json:"workspace_path,omitempty"`
}

const (
	MaxAttachments = 4
	// Any file up to this size is accepted and copied into the project
	// workspace (local or SSH). Only smaller known formats are also inlined.
	MaxAttachmentBytes = 100 << 20
	// Rich understanding (vision / extracted text) is only attempted below this.
	MaxAttachmentInlineBytes = 8 << 20
	MaxAttachmentTextBytes   = 128 << 10
	// Base64 is 4/3 larger. Reserve ample room for the ordinary prompt and
	// JSON escaping below Pi's strict 8 MiB record limit.
	MaxAttachmentImageBytes = 4 << 20
	// AttachmentUploadDir is the workspace folder receiving copies of chat
	// attachments, one subfolder per conversation.
	AttachmentUploadDir = ".botsteam-uploads"
)

// AttachmentScope is the immutable draft destination. An empty project-chat
// conversation denotes a NEW conversation, never whichever thread is latest.
type AttachmentScope struct {
	ProjectID      string
	ConversationID string
	Channel        string
	EmployeeID     string
}
