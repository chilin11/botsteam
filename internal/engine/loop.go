package engine

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

type loopResetWait struct {
	Code         string    `json:"code"`
	ResetSeconds int       `json:"reset_seconds"`
	ResumeAt     time.Time `json:"resume_at"`
	observed     *observedChanges
}

var errLoopReset = errors.New("waiting for Loop quota reset")

func (e *Engine) loopReset(code string, seconds int, now time.Time) *loopResetWait {
	const ceiling = 6 * time.Hour
	limit := e.opts.LoopResetLimit
	if limit == 0 || limit > ceiling {
		limit = ceiling
	}
	if (code != "quota" && code != "rate_limit") || seconds <= 0 || seconds > int(limit/time.Second) {
		return nil
	}
	delay := time.Duration(seconds) * time.Second
	jitter := min(limit-delay, time.Duration(1+rand.IntN(5))*time.Second)
	return &loopResetWait{Code: code, ResetSeconds: seconds, ResumeAt: now.Add(delay + jitter).UTC()}
}

func (a *attemptRun) resetAfterLimit(ctx context.Context, result error) *loopResetWait {
	j, t := a.j, a.t
	var f *piruntime.Failure
	if t.Loop == nil || !a.prompted || j.ctx.Err() != nil || !errors.As(result, &f) || (f.Source != "model" && f.Source != "agent") {
		return nil
	}
	if t.Loop.JobID == "" {
		if workflowLoop(t) {
			// A coordinator prompt isn't a workflow round. Never replay a dispatch
			// or retry indefinitely while no new workflow round has been recorded.
			if j.loopReset != nil || max(1, a.workflowRan) >= t.Loop.MaxRounds {
				return nil
			}
		} else if j.loopSubmitted == 0 || j.loopSubmitted >= t.Loop.MaxRounds {
			return nil
		}
	}
	wait := a.e.loopReset(f.Code, f.ResetSeconds, time.Now())
	if wait == nil {
		return nil
	}
	control, err := a.e.store.TaskControl(ctx, t.ID)
	if err != nil || takeoverStopped(control) {
		return nil
	}
	return wait
}

func (e *Engine) waitLoopReset(j *job) error {
	e.setPhase(j, "waiting_quota_reset")
	timer := time.NewTimer(time.Until(j.loopReset.ResumeAt))
	defer timer.Stop()
	select {
	case <-j.ctx.Done():
		return j.ctx.Err()
	case <-timer.C:
	}
	control, err := e.store.TaskControl(j.ctx, j.taskID)
	if err != nil {
		return err
	}
	if takeoverStopped(control) {
		return errors.New("Loop continuation stopped by user")
	}
	return j.ctx.Err()
}

// Scheduled iterations are separate tasks. Only the engine's durable outcome,
// never a reply or a streaming event, may authorize the next admission.
func (e *Engine) scheduleLoopReset(job *core.LoopJob, task *core.Task, outcome string, now time.Time) bool {
	if job.Status != "active" || task.Status != core.TaskFailed || takeoverStopped(task.Control) || job.OverUsage() || job.Mode == "count" && job.Runs >= job.MaxRuns {
		return false
	}
	code, raw, ok := strings.Cut(outcome, ":")
	seconds, err := strconv.Atoi(raw)
	if !ok || err != nil {
		return false
	}
	wait := e.loopReset(code, seconds, now)
	if wait == nil {
		return false
	}
	next := wait.ResumeAt
	if job.Mode == "interval" {
		// No extra fires: skip ticks before reset and keep the original cadence.
		interval := job.Interval()
		if interval <= 0 {
			return false
		}
		if rem := next.Sub(job.CreatedAt) % interval; rem > 0 {
			next = next.Add(interval - rem)
		}
	}
	if job.PastEnd(next) {
		return false
	}
	job.NextRunAt, job.LastOutcome = next, code
	job.LastError = fmt.Sprintf("Waiting for %s reset (%ds); next iteration at %s.", code, seconds, next.Format(time.RFC3339))
	return true
}

// Only an exact final line is a status. Missing or malformed markers never
// count as success and consume the bounded round budget.
func loopStatus(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[i+1:])
	}
	// Still the whole final line, but tolerate Markdown wrapping models often
	// add (**…**, `…`), a trailing period and spacing around the colon, so one
	// formatting slip does not pause an unattended plan.
	text = strings.TrimRight(strings.Trim(text, "*_` \t"), ".。")
	text = strings.ReplaceAll(strings.ToUpper(strings.Trim(text, "*_` \t")), " ", "")
	switch text {
	case "LOOP_STATUS:COMPLETE":
		return "COMPLETE"
	case "LOOP_STATUS:CONTINUE":
		return "CONTINUE"
	case "LOOP_STATUS:BLOCKED":
		return "BLOCKED"
	default:
		return ""
	}
}

// freezeLoop validates a submitted Loop. A single-Bot Loop runs in direct mode;
// a workflow Loop is a Leader team turn on a server-side snapshot taken now, so
// later template edits never change it and a client cannot inject a workflow.
func (e *Engine) freezeLoop(ctx context.Context, req SubmitTaskRequest, mode core.ExecutionMode, channel string, emp *core.Employee, scheduled bool) (*core.LoopConfig, error) {
	if req.Loop == nil {
		return nil, nil
	}
	loop := *req.Loop
	loop.Workflow = nil
	loop.JobID, loop.Iteration = "", 0 // only the server's scheduler may assign ownership
	if len(loop.Criteria) > 4096 || loop.MaxRounds < 1 || !scheduled && (strings.TrimSpace(req.Description) == "" || strings.TrimSpace(loop.Criteria) == "") || loop.WorkflowID == "" && strings.TrimSpace(req.Description) == "" {
		return nil, errors.New("loop requires a task (or saved workflow), valid optional criteria and a positive round count")
	}
	if loop.WorkflowID != "" && len(req.Description) > maxWorkflowGoal {
		return nil, fmt.Errorf("workflow loop goal must be at most %d bytes (each step receives it in full)", maxWorkflowGoal)
	}
	if loop.WorkflowID == "" {
		if mode != core.ModeDirect {
			return nil, errors.New("single-Bot loop requires direct mode")
		}
		return &loop, nil
	}
	if mode != core.ModeLeader || channel != core.ChannelProject || !core.AllowsToolCapability(emp.ToolCapabilities, "planning") {
		return nil, errors.New("workflow loop requires the project's coordinator in team mode with planning tools enabled")
	}
	w, err := e.store.GetWorkflow(ctx, loop.WorkflowID)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, store.ErrWorkflowNotFound
	}
	if err = e.store.CheckWorkflowMembers(ctx, w); err != nil {
		return nil, fmt.Errorf("workflow %q cannot run: %w", w.Name, err)
	}
	loop.Workflow = w
	return &loop, nil
}

// workflowLoopPrompt is task-message data (not system text): the Leader either
// starts the next fixed workflow round or reports the outcome against criteria.
func workflowLoopPrompt(t *core.Task, ran int) string {
	w := t.Loop.Workflow
	if t.Loop.JobID != "" {
		return fmt.Sprintf("\n\nScheduled workflow iteration %d: exactly ONE full round of %q (id %s); rounds already started in this iteration: %d. If zero, call workflow_run. If one, never start another round or use delegate_tasks: report its delivered results. Do not do the steps yourself, except: if leader_takeover_tasks are present, finish that failed scope yourself before reporting. Any failed step pauses the application's future iterations for user review; the application owns repetitions.", t.Loop.Iteration, w.Name, w.ID, ran) + scheduledLoopAssessment(t.Loop.Criteria) + workflowStepsText(w)
	}
	return fmt.Sprintf("\n\nWorkflow Loop: run the user's process %q (id %s) for this goal, at most %d rounds; rounds run so far: %d. Call workflow_run to run a round (optional per-step notes, e.g. what to fix). When a round's results arrive, judge them against the done criteria: met → end with LOOP_STATUS: COMPLETE; needs the user → LOOP_STATUS: BLOCKED; not yet and rounds remain → run another round; no rounds left → LOOP_STATUS: CONTINUE. Don't use delegate_tasks or do the steps yourself, except finishing leader_takeover_tasks yourself when present. Your judgement is not independent verification.\nDone when:\n%s",
		w.Name, w.ID, t.Loop.MaxRounds, ran, t.Loop.Criteria) + workflowStepsText(w)
}

// workflowLoopOutcome maps a settled (non-yielding) Leader reply to the Loop
// result. Only an exact COMPLETE after at least one real round succeeds.
func workflowLoopOutcome(status string, ran, maxRounds int) string {
	switch {
	case ran == 0:
		return "Workflow Loop ended without running its workflow; completion not verified."
	case status == "COMPLETE":
		return ""
	case status == "BLOCKED":
		return "Loop blocked; completion not verified."
	case ran >= maxRounds:
		return "Loop reached its round limit; completion not verified."
	default:
		return "Loop stopped before COMPLETE without starting the next workflow round; completion not verified."
	}
}

const singleLoopPrompt = "\n\nLoop mode: work toward the user's goal, then check the acceptance criteria using available real evidence. Correct failures when possible. Do not claim unperformed checks. At the very end of each round output exactly one separate line: LOOP_STATUS: COMPLETE, LOOP_STATUS: CONTINUE, or LOOP_STATUS: BLOCKED. COMPLETE means you report the criteria met; BLOCKED means a genuine obstacle requiring the user. Explain evidence and remaining work before the status. Your assessment is not independent verification.\nAcceptance criteria:\n"

// Empty criteria means repeat the task, not ask the model to invent a stopping
// goal. COMPLETE settles one iteration; only the scheduler ends the plan.
func scheduledLoopAssessment(criteria string) string {
	if strings.TrimSpace(criteria) != "" {
		return singleLoopPrompt + criteria
	}
	return "\n\nNo early-stop condition is configured. Carry out this iteration's task or saved workflow once. Report what actually happened and any remaining work; do not invent acceptance criteria or add checks just to decide whether to stop. At the very end output one separate line: LOOP_STATUS: COMPLETE (this iteration finished), LOOP_STATUS: CONTINUE (more work can be done in a later iteration), or LOOP_STATUS: BLOCKED (needs the user). COMPLETE does not end the repeating plan. The application alone controls the execution count or interval. Never claim unperformed checks; your report is not independent verification."
}

// loopTurn returns this attempt's Loop instruction (task-message data, never
// system text) and, for workflow Loops, the number of rounds already run.
func (e *Engine) loopTurn(ctx context.Context, t *core.Task) (string, int, error) {
	if t.Loop == nil {
		return "", 0, nil
	}
	if !workflowLoop(t) {
		if t.Loop.JobID != "" {
			return fmt.Sprintf("\n\nScheduled Loop iteration %d. Do one pass only; the application, not you, controls future repetitions. Use prior findings without claiming old checks are new.", t.Loop.Iteration) + autoRunPrompt + scheduledLoopAssessment(t.Loop.Criteria), 0, nil
		}
		return autoRunPrompt + singleLoopPrompt + t.Loop.Criteria, 0, nil
	}
	ran, err := e.workflowRounds(ctx, t.ID)
	if err != nil {
		return "", 0, err
	}
	return autoRunPrompt + workflowLoopPrompt(t, ran), ran, nil
}

// loopProgress is the displayed round: a workflow Loop has one Leader turn
// per round (dispatch-and-yield or evaluate), so it shows the workflow round.
func loopProgress(t *core.Task, round, rounds, workflowRan int) (int, int) {
	if t.Loop != nil && t.Loop.JobID != "" {
		return t.Loop.Iteration, 0
	}
	if workflowLoop(t) {
		return max(workflowRan, 1), t.Loop.MaxRounds
	}
	return round, rounds
}

// loopOutcome reports whether a settled reply ends the Loop and its failure
// text ("" = model-reported completion). Missing markers consume the budget.
func loopOutcome(t *core.Task, status string, round, rounds, workflowRan int) (string, bool) {
	if t.Loop != nil && t.Loop.JobID != "" {
		if workflowLoop(t) && workflowRan == 0 {
			return "Workflow iteration ended without running its workflow; completion not verified.", true
		}
		switch status {
		case "COMPLETE", "CONTINUE":
			return "", true
		case "BLOCKED":
			return "Loop blocked; completion not verified.", true
		default:
			return "Loop iteration returned no valid status; paused for inspection.", true
		}
	}
	if workflowLoop(t) {
		return workflowLoopOutcome(status, workflowRan, t.Loop.MaxRounds), true
	}
	switch {
	case status == "COMPLETE":
		return "", true
	case status == "BLOCKED":
		return "Loop blocked; completion not verified.", true
	case round == rounds:
		return "Loop reached its round limit; completion not verified.", true
	}
	return "", false
}

// workflowStepsText lists the frozen steps so the Leader can brief each key.
func workflowStepsText(w *core.Workflow) string {
	var b strings.Builder
	b.WriteString("\nSteps (key · Bot · does):")
	for _, step := range w.Steps {
		fmt.Fprintf(&b, "\n- %s · %s · %s", step.Key, step.EmployeeID, step.Title)
		if len(step.DependsOn) > 0 {
			fmt.Fprintf(&b, " (after %s)", strings.Join(step.DependsOn, ", "))
		}
	}
	return b.String()
}

func loopSummary(t *core.Task, failure, summary string) string {
	if t.Loop == nil || failure != "" {
		return summary
	}
	prefix := "Loop completion is model-reported, not independently verified.\n"
	if t.Loop.JobID != "" {
		prefix = "Loop iteration assessment is model-reported, not independently verified.\n"
	}
	return store.BoundText(prefix+summary, 8192)
}

func (e *Engine) settledLoopOutcome(ctx context.Context, t *core.Task, runID, text string, round, rounds, workflowRan int) (string, bool, error) {
	status := loopStatus(text)
	failure, done := loopOutcome(t, status, round, rounds, workflowRan)
	if done && t.Loop.JobID != "" {
		if status == "" {
			status = "INVALID"
		}
		if err := e.emit(ctx, t.ID, runID, "loop_outcome", status); err != nil {
			return "", false, err
		}
	}
	return failure, done, nil
}
