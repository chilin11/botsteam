package core

import "time"

// LoopJob is a durable plan. Its configuration and execution target are frozen
// at creation; each iteration is a separate, serial root Task.
type LoopJob struct {
	ID              string        `json:"id"`
	ProjectID       string        `json:"project_id"`
	ConversationID  string        `json:"conversation_id"`
	Title           string        `json:"title"`
	Goal            string        `json:"goal"`
	Criteria        string        `json:"criteria"`
	EmployeeID      string        `json:"employee_id"`
	RunMode         ExecutionMode `json:"run_mode"`
	Mode            string        `json:"mode"` // count or interval
	MaxRuns         int           `json:"max_runs"`
	IntervalSeconds int           `json:"interval_seconds"`
	Runs            int           `json:"runs"`
	Status          string        `json:"status"` // active, paused, completed or exhausted
	CurrentTaskID   string        `json:"current_task_id"`
	LastTaskID      string        `json:"last_task_id"`
	LastOutcome     string        `json:"last_outcome"`
	LastError       string        `json:"last_error"`
	AttentionTaskID string        `json:"-"` // iteration awaiting user review: explicitly BLOCKED, or it reached the usage limit
	NextRunAt       time.Time     `json:"next_run_at"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`
	Revision        int           `json:"revision"`
	RootPath        string        `json:"root_path"`
	Workspace       *WorkspaceRef `json:"workspace,omitempty"`
	WorkflowID      string        `json:"workflow_id"`
	Workflow        *Workflow     `json:"workflow,omitempty"`
	// EndsAt (optional) is the time after which no new iteration starts; an
	// iteration already running finishes normally. Frozen like other config.
	EndsAt *time.Time `json:"ends_at,omitempty"`
	// MaxTokens (optional, 0 = no limit) pauses the plan once its finished
	// iterations used this many tokens. Frozen like other config; the running
	// iteration is never cut off.
	MaxTokens int64 `json:"max_tokens,omitempty"`
	// TokensUsed is scheduling state, counted only for plans with a limit: every
	// iteration settled since creation, or since the last resume after the limit.
	TokensUsed int64 `json:"tokens_used,omitempty"`
	// CreatedByTaskID records the chat task whose Bot created this plan via
	// loop_create; empty for plans created by the user in the Loop panel.
	CreatedByTaskID string `json:"created_by_task_id,omitempty"`
}

// PastEnd reports whether a run due at t would start at/after the end time.
func (j *LoopJob) PastEnd(t time.Time) bool {
	return j != nil && j.EndsAt != nil && !t.Before(*j.EndsAt)
}

// MaxLoopTokens keeps limits exact in every JSON client.
const MaxLoopTokens = int64(1<<53 - 1)

// OverUsage reports whether the plan's optional usage limit is reached.
func (j *LoopJob) OverUsage() bool {
	return j != nil && j.MaxTokens > 0 && j.TokensUsed >= j.MaxTokens
}

// LoopToolsAvailable: only a conversation's own main Bot (a root task outside
// any Loop, in a project with a workspace) may create, list or stop Loop
// plans. Members and Loop iterations never schedule further work.
func LoopToolsAvailable(t *Task, p *Project) bool {
	return t != nil && p != nil && t.ParentID == "" && t.Loop == nil && !IsDirectorylessProject(p)
}

// Interval never overflows a Duration. Invalid/unrepresentable intervals return
// zero; the store rejects them before a plan can be persisted.
func (j *LoopJob) Interval() time.Duration {
	const maxSeconds = int64(1<<63-1) / int64(time.Second)
	if j == nil || j.IntervalSeconds < 60 || int64(j.IntervalSeconds) > maxSeconds {
		return 0
	}
	return time.Duration(j.IntervalSeconds) * time.Second
}
