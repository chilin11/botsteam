package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Loop runtime tools let a conversation's main Bot schedule repeated work when
// the user asks for it ("check every hour until 18:00"). They reuse the exact
// same CreateLoopJob/SetLoopJobActive paths as the Loop panel: Go stays the only
// scheduler, every fire is a separate task in a dedicated Loop conversation,
// and the user sees/stops the plan in the panel. Members and Loop iterations
// cannot create or stop plans, so a schedule can never replicate itself.

type loopCreateArgs struct {
	Title        string `json:"title"`
	Task         string `json:"task"`
	Workflow     string `json:"workflow"`
	Bot          string `json:"bot"`
	EveryMinutes int    `json:"every_minutes"`
	Runs         int    `json:"runs"`
	EndsAt       string `json:"ends_at"`
	MaxTokens    int64  `json:"max_tokens"`
	StopWhen     string `json:"stop_when"`
}

type loopToolView struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Status       string `json:"status"`
	Running      bool   `json:"running,omitempty"`
	Bot          string `json:"bot,omitempty"`
	Workflow     string `json:"workflow,omitempty"`
	EveryMinutes int    `json:"every_minutes,omitempty"`
	Runs         int    `json:"runs_done"`
	MaxRuns      int    `json:"max_runs,omitempty"`
	EndsAt       string `json:"ends_at,omitempty"`
	MaxTokens    int64  `json:"max_tokens,omitempty"`
	TokensUsed   int64  `json:"tokens_used,omitempty"`
	NextRunAt    string `json:"next_run_at,omitempty"`
	LastOutcome  string `json:"last_outcome,omitempty"`
	LastError    string `json:"last_error,omitempty"`
	CreatedByBot bool   `json:"created_by_bot,omitempty"`
}

const loopLocalLayout = "2006-01-02T15:04:05-07:00"

func loopLocal(t time.Time) string { return t.Local().Format(loopLocalLayout) }

func loopView(j *core.LoopJob, names map[string]string) loopToolView {
	v := loopToolView{ID: j.ID, Title: j.Title, Status: j.Status, Running: j.CurrentTaskID != "", Runs: j.Runs, LastOutcome: j.LastOutcome, LastError: j.LastError, MaxTokens: j.MaxTokens, TokensUsed: j.TokensUsed, CreatedByBot: j.CreatedByTaskID != ""}
	if j.Workflow != nil {
		v.Workflow = j.Workflow.Name
	} else if v.Bot = names[j.EmployeeID]; v.Bot == "" {
		v.Bot = j.EmployeeID
	}
	if j.Mode == "interval" {
		v.EveryMinutes = j.IntervalSeconds / 60
	} else {
		v.MaxRuns = j.MaxRuns
	}
	if j.EndsAt != nil {
		v.EndsAt = loopLocal(*j.EndsAt)
	}
	if j.Status == "active" && !j.NextRunAt.IsZero() {
		v.NextRunAt = loopLocal(j.NextRunAt)
	}
	return v
}

// loopToolTask re-checks on every call what the extension used to register the
// tools: identity comes from the Run, never from model arguments.
func (e *Engine) loopToolTask(ctx context.Context, t *core.Task) (*core.Project, error) {
	p, err := e.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return nil, err
	}
	if !core.LoopToolsAvailable(t, p) {
		if p != nil && core.IsDirectorylessProject(p) {
			return nil, errors.New("Loop plans need a project directory; ask the user to add one first")
		}
		return nil, errors.New("only the conversation's main Bot can manage Loop plans; delegated steps and Loop runs cannot")
	}
	if own, err := e.store.LoopJobForConversation(ctx, t.ConversationID); err != nil {
		return nil, err
	} else if own != nil {
		return nil, errors.New("a Loop run cannot create or stop Loop plans")
	}
	return p, nil
}

func (e *Engine) loopListTool(ctx context.Context, t *core.Task) (any, error) {
	p, err := e.loopToolTask(ctx, t)
	if err != nil {
		return nil, err
	}
	jobs, err := e.store.ListLoopJobs(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	type member struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	bots := []member{}
	if rows, err := e.store.ListEmployees(ctx); err == nil {
		for _, m := range rows {
			names[m.ID] = m.Name
			if m.IsEnabled() && !m.IsACPEmployee() {
				bots = append(bots, member{m.ID, m.Name})
			}
		}
	}
	views := make([]loopToolView, 0, len(jobs))
	for i := range jobs {
		views = append(views, loopView(&jobs[i], names))
	}
	type flow struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		WhenToUse string `json:"when_to_use,omitempty"`
	}
	flows := []flow{}
	if rows, err := e.store.ListWorkflows(ctx); err == nil {
		for i := range rows {
			if e.store.CheckWorkflowMembers(ctx, &rows[i]) == nil {
				flows = append(flows, flow{rows[i].ID, rows[i].Name, store.BoundText(rows[i].Description, 200)})
			}
		}
	}
	return map[string]any{"now": loopLocal(time.Now()), "loops": views, "bots": bots, "workflows": flows,
		"note": "Times are this computer's local time. Loops run only while the App is running and the computer is awake; missed times are skipped."}, nil
}

// parseLoopEnd accepts RFC 3339 or a local wall-clock time without offset.
func parseLoopEnd(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return &t, nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("ends_at %q: use local YYYY-MM-DDTHH:MM or RFC 3339", raw)
}

// loopRequestID is deterministic per task and arguments, so a replayed tool
// call returns the plan it already created instead of scheduling a duplicate.
func loopRequestID(taskID string, raw json.RawMessage) string {
	sum := sha256.Sum256(append([]byte(taskID+"\x00"), raw...))
	h := hex.EncodeToString(sum[:16])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func (e *Engine) loopCreateTool(ctx context.Context, t *core.Task, raw json.RawMessage) (any, error) {
	p, err := e.loopToolTask(ctx, t)
	if err != nil {
		return nil, err
	}
	var args loopCreateArgs
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	task, title := strings.TrimSpace(args.Task), strings.TrimSpace(args.Title)
	if len(task) > maxWorkflowGoal || len(title) > 200 || len(args.StopWhen) > 4096 {
		return nil, fmt.Errorf("task ≤%d bytes, title ≤200, stop_when ≤4096", maxWorkflowGoal)
	}
	req := CreateLoopJobRequest{RequestID: loopRequestID(t.ID, raw), ProjectID: p.ID, Title: title, Goal: task, MaxTokens: args.MaxTokens, CreatedByTaskID: t.ID}
	switch {
	case args.EveryMinutes > 0 && args.Runs > 0:
		return nil, errors.New("give either every_minutes (a schedule) or runs (back-to-back repetitions), not both")
	case args.EveryMinutes > 0:
		if int64(args.EveryMinutes) > int64(1<<31-1)/60 {
			return nil, errors.New("every_minutes is too large")
		}
		req.Mode, req.IntervalSeconds = "interval", args.EveryMinutes*60
		if strings.TrimSpace(args.StopWhen) != "" {
			return nil, errors.New("stop_when applies only to runs (count) Loops; a schedule ends at ends_at or when stopped")
		}
	case args.Runs > 0:
		req.Mode, req.MaxRuns, req.Criteria = "count", args.Runs, strings.TrimSpace(args.StopWhen)
	default:
		return nil, errors.New("set every_minutes (≥1) for a schedule or runs (≥1) for repetitions")
	}
	if req.EndsAt, err = parseLoopEnd(args.EndsAt); err != nil {
		return nil, err
	}
	if ref := strings.TrimSpace(args.Workflow); ref != "" {
		if strings.TrimSpace(args.Bot) != "" {
			return nil, errors.New("a workflow Loop runs through the project's coordinator; omit bot")
		}
		w, err := e.store.FindWorkflow(ctx, ref)
		if err != nil {
			return nil, err
		}
		if w == nil {
			return nil, fmt.Errorf("workflow %q not found; loop_list shows saved workflows", ref)
		}
		req.WorkflowID = w.ID
	} else {
		if task == "" {
			return nil, errors.New("task required: what each run must do (include commands/paths it needs)")
		}
		req.AssignedEmployeeID = strings.TrimSpace(args.Bot)
		if req.AssignedEmployeeID == "" {
			req.AssignedEmployeeID = t.AssignedEmployeeID
		}
	}
	job, err := e.CreateLoopJob(ctx, req)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	if emp, _ := e.store.GetEmployee(ctx, job.EmployeeID); emp != nil {
		names[emp.ID] = emp.Name
	}
	return map[string]any{"ok": true, "loop": loopView(job, names), "now": loopLocal(time.Now()),
		"note": "Scheduled. Each run is a new task in its own Loop conversation of this project, running automatically without asking for approval; runs only while the App is running and the computer is awake. Tell the user when it runs and that they can view or stop it under Loop in the sidebar."}, nil
}

func (e *Engine) loopStopTool(ctx context.Context, t *core.Task, raw json.RawMessage) (any, error) {
	p, err := e.loopToolTask(ctx, t)
	if err != nil {
		return nil, err
	}
	var args struct {
		LoopID string `json:"loop_id"`
	}
	if err := decodeArgs(raw, &args); err != nil {
		return nil, err
	}
	job, err := e.store.GetLoopJob(ctx, strings.TrimSpace(args.LoopID))
	if err != nil {
		return nil, err
	}
	if job == nil || job.ProjectID != p.ID {
		return nil, fmt.Errorf("Loop %q not found in this project; use loop_list", args.LoopID)
	}
	if job.Status != "active" {
		return map[string]any{"ok": true, "loop": loopView(job, nil), "note": "Already not active; only the user can resume a Loop."}, nil
	}
	stopped, err := e.SetLoopJobActive(ctx, job.ID, job.Revision, false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "loop": loopView(stopped, nil), "note": "Future runs paused and any current run was asked to stop. The user can resume it in the Loop panel."}, nil
}
