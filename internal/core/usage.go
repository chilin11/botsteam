package core

// TokenUsage is usage, never context-window occupancy or a currency estimate.
type TokenUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Total      int64 `json:"total"`
}

type BotUsage struct {
	EmployeeID  string     `json:"employee_id"`
	Models      []string   `json:"models"`
	Tasks       int        `json:"tasks"`
	Runs        int        `json:"runs"`
	KnownRuns   int        `json:"known_runs"`
	MissingRuns int        `json:"missing_runs"`
	PartialRuns int        `json:"partial_runs"`
	Tokens      TokenUsage `json:"tokens"`
}

// TurnContext is the absolute main-session occupancy at this turn's end, not
// accumulated request usage. Nil token counts remain unknown after compaction.
type TurnContext struct {
	Tokens        *int64 `json:"tokens"`
	ContextWindow *int64 `json:"contextWindow"`
}

type TurnUsage struct {
	TaskID         string       `json:"task_id"`
	ProjectID      string       `json:"project_id"`
	Ready          bool         `json:"ready"`
	Complete       bool         `json:"complete"`
	Tokens         *TokenUsage  `json:"tokens,omitempty"`
	Bots           []BotUsage   `json:"bots,omitempty"`
	KnownRuns      int          `json:"known_runs,omitempty"`
	MissingRuns    int          `json:"missing_runs,omitempty"`
	PartialRuns    int          `json:"partial_runs,omitempty"`
	TaskIDs        []string     `json:"-"`
	MainEmployeeID string       `json:"main_employee_id,omitempty"`
	MainContext    *TurnContext `json:"main_context,omitempty"`
}
