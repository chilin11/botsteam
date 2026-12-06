package core

import "time"

// TokenUsage is usage, never context-window occupancy or a currency estimate.
type TokenUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Total      int64 `json:"total"`
}

// ResponseSpeed sums matched per-request output/duration pairs, not wall time.
// Parallel requests contribute their own model time. Nil means no usable pair.
type ResponseSpeed struct {
	OutputTokens  int64 `json:"output_tokens"`
	DurationMS    int64 `json:"duration_ms"`
	MeasuredCalls int   `json:"measured_calls"`
	Partial       bool  `json:"partial"`
}

type BotUsage struct {
	EmployeeID  string         `json:"employee_id"`
	Models      []string       `json:"models"`
	Tasks       int            `json:"tasks"`
	Runs        int            `json:"runs"`
	KnownRuns   int            `json:"known_runs"`
	MissingRuns int            `json:"missing_runs"`
	PartialRuns int            `json:"partial_runs"`
	Tokens      TokenUsage     `json:"tokens"`
	Speed       *ResponseSpeed `json:"speed,omitempty"`
}

// TurnContext is the absolute main-session occupancy at this turn's end, not
// accumulated request usage. Nil token counts remain unknown after compaction.
type TurnContext struct {
	Tokens        *int64 `json:"tokens"`
	ContextWindow *int64 `json:"contextWindow"`
}

// MainRunUsage describes a root Run, not a Bot's aggregate (which can include
// descendants). Diagnostics are independent of the accounting snapshots.
type MainRunUsage struct {
	RunID        string        `json:"run_id"`
	Model        string        `json:"model,omitempty"`
	FirstRequest *RequestInput `json:"first_request,omitempty"`
	MainHandover *bool         `json:"main_handover,omitempty"`
}

// RequestInput contains only observed call-1 prompt counters. A nil component
// was not reported; a measured zero is meaningful.
type RequestInput struct {
	Input      *int64 `json:"input,omitempty"`
	CacheWrite *int64 `json:"cache_write,omitempty"`
	CacheRead  *int64 `json:"cache_read,omitempty"`
}

type TurnUsage struct {
	TaskID    string `json:"task_id"`
	ProjectID string `json:"project_id"`
	// Status is the root's own state. A stopped or failed round still consumed
	// tokens, so it is reported once settled, never only when completed.
	Status         TaskStatus     `json:"status,omitempty"`
	Ready          bool           `json:"ready"`
	Complete       bool           `json:"complete"`
	Tokens         *TokenUsage    `json:"tokens,omitempty"`
	Speed          *ResponseSpeed `json:"speed,omitempty"`
	Bots           []BotUsage     `json:"bots,omitempty"`
	KnownRuns      int            `json:"known_runs,omitempty"`
	MissingRuns    int            `json:"missing_runs,omitempty"`
	PartialRuns    int            `json:"partial_runs,omitempty"`
	TaskIDs        []string       `json:"-"`
	MainEmployeeID string         `json:"main_employee_id,omitempty"`
	MainContext    *TurnContext   `json:"main_context,omitempty"`
	MainRuns       []MainRunUsage `json:"main_runs,omitempty"`
}

// ConversationTurn is one root round of a conversation, in chronological order.
// Tokens is nil while the round is unsettled or when no Run of it is known.
type ConversationTurn struct {
	TaskID      string         `json:"task_id"`
	Status      TaskStatus     `json:"status"`
	CreatedAt   time.Time      `json:"created_at"`
	Ready       bool           `json:"ready"`
	Complete    bool           `json:"complete"`
	Tokens      *TokenUsage    `json:"tokens,omitempty"`
	Speed       *ResponseSpeed `json:"speed,omitempty"`
	Bots        int            `json:"bots,omitempty"`
	KnownRuns   int            `json:"known_runs,omitempty"`
	MissingRuns int            `json:"missing_runs,omitempty"`
	PartialRuns int            `json:"partial_runs,omitempty"`
	TaskIDs     []string       `json:"-"`
}

// ConversationUsage adds up the settled rounds of one conversation with exactly
// the per-round rules of TurnUsage. Live rounds are counted, never estimated.
type ConversationUsage struct {
	TaskID         string `json:"task_id"`
	ProjectID      string `json:"project_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	Rounds         int    `json:"rounds"`
	// CountedRounds contributed to Tokens; LiveRounds are still running or
	// cleaning up; UnknownRounds settled without any usable Run snapshot.
	CountedRounds int                `json:"counted_rounds"`
	LiveRounds    int                `json:"live_rounds"`
	UnknownRounds int                `json:"unknown_rounds"`
	Complete      bool               `json:"complete"`
	Tokens        *TokenUsage        `json:"tokens,omitempty"`
	KnownRuns     int                `json:"known_runs,omitempty"`
	MissingRuns   int                `json:"missing_runs,omitempty"`
	PartialRuns   int                `json:"partial_runs,omitempty"`
	Turns         []ConversationTurn `json:"turns"`
}

// Unsettle hides one round's numbers, e.g. while its processes are still draining.
func (t *ConversationTurn) Unsettle() {
	*t = ConversationTurn{TaskID: t.TaskID, Status: t.Status, CreatedAt: t.CreatedAt, TaskIDs: t.TaskIDs}
}

// Summarize recomputes the totals from Turns. It is the only place the
// conversation total is formed, so it always equals the sum of its rounds.
func (u *ConversationUsage) Summarize() {
	total := TokenUsage{}
	u.Rounds, u.CountedRounds, u.LiveRounds, u.UnknownRounds = len(u.Turns), 0, 0, 0
	u.KnownRuns, u.MissingRuns, u.PartialRuns = 0, 0, 0
	for _, turn := range u.Turns {
		if !turn.Ready {
			u.LiveRounds++
			continue
		}
		u.KnownRuns += turn.KnownRuns
		u.MissingRuns += turn.MissingRuns
		u.PartialRuns += turn.PartialRuns
		if turn.Tokens == nil {
			u.UnknownRounds++
			continue
		}
		u.CountedRounds++
		total.Input += turn.Tokens.Input
		total.Output += turn.Tokens.Output
		total.CacheRead += turn.Tokens.CacheRead
		total.CacheWrite += turn.Tokens.CacheWrite
		total.Total += turn.Tokens.Total
	}
	u.Tokens = nil
	if u.CountedRounds > 0 {
		u.Tokens = &total
	}
	u.Complete = u.Rounds > 0 && u.LiveRounds == 0 && u.UnknownRounds == 0 && u.MissingRuns == 0 && u.PartialRuns == 0
}
