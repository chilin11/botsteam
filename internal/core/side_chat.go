package core

import "time"

// EmployeeID identifies a direct chat only. A project chat is keyed by its
// conversation, not by the Bot selected for the next request.
type SideChatScope struct {
	ProjectID      string `json:"project_id"`
	Channel        string `json:"channel"`
	ConversationID string `json:"conversation_id,omitempty"`
	EmployeeID     string `json:"assigned_employee_id,omitempty"`
}

type SideChatSnapshot struct {
	Scope           SideChatScope  `json:"scope"`
	AsOf            time.Time      `json:"as_of"`
	Running         bool           `json:"running"`
	TotalTurns      int            `json:"total_turns"`
	OmittedTurns    int            `json:"omitted_turns"`
	PolicyRevision  int64          `json:"-"`
	HistoryDisabled bool           `json:"history_disabled"`
	Turns           []SideChatTurn `json:"turns,omitempty"`
}

type SideChatTurn struct {
	TaskID      string     `json:"task_id"`
	CreatedAt   time.Time  `json:"created_at"`
	Status      TaskStatus `json:"status"`
	Request     string     `json:"request"`
	FinalReply  string     `json:"final_reply,omitempty"`
	Unconfirmed bool       `json:"unconfirmed"`
	Progress    string     `json:"unconfirmed_progress,omitempty"`
}

const SideChatMaxPrevious = 4

type SideChatPair struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

type SideChatUsage struct {
	Known  bool        `json:"known"`
	Tokens *TokenUsage `json:"tokens,omitempty"`
}
