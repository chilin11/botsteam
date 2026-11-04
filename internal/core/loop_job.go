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
	NextRunAt       time.Time     `json:"next_run_at"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`
	Revision        int           `json:"revision"`
	RootPath        string        `json:"root_path"`
	Workspace       *WorkspaceRef `json:"workspace,omitempty"`
	WorkflowID      string        `json:"workflow_id"`
	Workflow        *Workflow     `json:"workflow,omitempty"`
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
