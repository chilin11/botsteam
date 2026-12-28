package engine

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Loop plans own a conversation; each fire is an ordinary, separately settled
// task. Waiting never holds a Pi process, execution slot or workspace lane.
type CreateLoopJobRequest struct {
	PlanFirst          bool   `json:"plan_first,omitempty"`
	RequestID          string `json:"request_id"`
	ProjectID          string `json:"project_id"`
	Title              string `json:"title"`
	Goal               string `json:"goal"`
	Criteria           string `json:"criteria"`
	AssignedEmployeeID string `json:"assigned_employee_id"`
	WorkflowID         string `json:"workflow_id"`
	Mode               string `json:"mode"` // count or interval
	MaxRuns            int    `json:"max_runs"`
	IntervalSeconds    int    `json:"interval_seconds"`
	// Optional: no new iteration starts at or after this time.
	EndsAt *time.Time `json:"ends_at,omitempty"`
	// Optional: pause once finished iterations used this many tokens; 0 = no limit.
	MaxTokens int64 `json:"max_tokens,omitempty"`
	// Set only by the loop_create runtime tool, never by the HTTP API body.
	CreatedByTaskID string `json:"-"`
}

const loopUsageLimitReached = "Usage limit reached. Resuming allows the same amount again."

func sameLoopEnd(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// A workflow already defines the work. An omitted extra instruction uses only
// its frozen name; no completion target is invented. Replays use the same snapshot.
func loopJobGoal(goal string, workflow *core.Workflow) string {
	if goal = strings.TrimSpace(goal); goal != "" || workflow == nil {
		return goal
	}
	return fmt.Sprintf("Run the saved workflow %q according to its defined steps.", workflow.Name)
}

func (e *Engine) CreateLoopJob(ctx context.Context, req CreateLoopJobRequest) (*core.LoopJob, error) {
	if req.PlanFirst {
		return nil, errPlanMode
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.initErr != nil {
		return nil, e.initErr
	}
	id := ""
	if req.RequestID != "" {
		if len(req.RequestID) != 36 {
			return nil, errors.New("request_id must be a UUID")
		}
		if decoded, err := hex.DecodeString(strings.ReplaceAll(req.RequestID, "-", "")); err != nil || len(decoded) != 16 {
			return nil, errors.New("request_id must be a UUID")
		}
		id = "loop-" + req.RequestID
		prior, err := e.store.GetLoopJob(ctx, id)
		if err != nil {
			return nil, err
		}
		if prior != nil {
			if prior.ProjectID != req.ProjectID || prior.Goal != loopJobGoal(req.Goal, prior.Workflow) || prior.Criteria != strings.TrimSpace(req.Criteria) || prior.Mode != req.Mode || prior.MaxRuns != req.MaxRuns || prior.IntervalSeconds != req.IntervalSeconds || prior.WorkflowID != req.WorkflowID || req.WorkflowID == "" && prior.EmployeeID != req.AssignedEmployeeID || !sameLoopEnd(prior.EndsAt, req.EndsAt) || prior.MaxTokens != req.MaxTokens || prior.CreatedByTaskID != req.CreatedByTaskID {
				return nil, store.ErrLoopConflict
			}
			return prior, nil
		}
	}
	p, err := e.store.GetProject(ctx, req.ProjectID)
	if err != nil {
		return nil, err
	}
	if p == nil || core.IsDirectorylessProject(p) {
		return nil, errors.New("Loop requires an existing project workspace")
	}
	if e.fencedLocked(p.ID, "") {
		return nil, ErrProjectStopping
	}
	mode, employeeID := core.ModeDirect, req.AssignedEmployeeID
	if req.WorkflowID != "" {
		if employeeID != "" && employeeID != p.LeaderEmployeeID {
			return nil, errors.New("a workflow Loop runs through its project coordinator; omit assigned_employee_id")
		}
		mode, employeeID = core.ModeLeader, p.LeaderEmployeeID
	}
	emp, err := e.teamEmployee(ctx, employeeID)
	if err != nil {
		return nil, err
	}
	config, err := e.freezeLoop(ctx, SubmitTaskRequest{Description: req.Goal, Loop: &core.LoopConfig{Criteria: req.Criteria, MaxRounds: 1, WorkflowID: req.WorkflowID}}, mode, core.ChannelProject, emp, true)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	job := &core.LoopJob{ID: id, ProjectID: p.ID, Title: strings.TrimSpace(req.Title), Goal: loopJobGoal(req.Goal, config.Workflow), Criteria: strings.TrimSpace(req.Criteria), EmployeeID: employeeID, RunMode: mode, Mode: req.Mode, MaxRuns: req.MaxRuns, IntervalSeconds: req.IntervalSeconds, Status: "active", NextRunAt: now, RootPath: p.RootPath, Workspace: p.Workspace, WorkflowID: req.WorkflowID, Workflow: config.Workflow, MaxTokens: req.MaxTokens, CreatedByTaskID: req.CreatedByTaskID}
	if job.Title == "" && config.Workflow != nil {
		job.Title = config.Workflow.Name
	}
	// Intervals wait for the first due time, just like /loop. Count mode starts now.
	if job.Mode == "interval" {
		if job.IntervalSeconds < 60 || int64(job.IntervalSeconds) > int64((1<<63-1)/time.Second) {
			return nil, errors.New("interval must be at least 60 seconds and fit a duration")
		}
		job.NextRunAt = now.Add(time.Duration(job.IntervalSeconds) * time.Second)
	}
	if req.EndsAt != nil {
		end := req.EndsAt.UTC()
		if end.IsZero() || !job.NextRunAt.Before(end) {
			return nil, fmt.Errorf("end time must be after the first run (%s)", job.NextRunAt.Local().Format("2006-01-02 15:04"))
		}
		job.EndsAt = &end
	}
	if err = e.store.CreateLoopJob(ctx, job); err != nil {
		return nil, err
	}
	e.signalLocked()
	return job, nil
}

// SetLoopJobActive uses the displayed revision: a delayed click cannot restart
// a Loop whose status changed in the meantime. Stop fences future fires first,
// then uses the existing conversation-wide cancellation/drain path.
func (e *Engine) SetLoopJobActive(ctx context.Context, id string, revision int, active bool) (*core.LoopJob, error) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, ErrClosed
	}
	if e.initErr != nil {
		e.mu.Unlock()
		return nil, e.initErr
	}
	job, err := e.store.GetLoopJob(ctx, id)
	if err != nil || job == nil {
		e.mu.Unlock()
		if err == nil {
			err = store.ErrLoopNotFound
		}
		return nil, err
	}
	if job.Revision != revision {
		e.mu.Unlock()
		return nil, store.ErrLoopConflict
	}
	if active {
		if job.Status != "paused" || job.CurrentTaskID != "" {
			e.mu.Unlock()
			return nil, errors.New("wait for the current execution to finish cleaning up; only a paused Loop can resume")
		}
		if job.Mode == "count" && job.Runs >= job.MaxRuns {
			e.mu.Unlock()
			return nil, errors.New("execution count is exhausted; create a new Loop to run more")
		}
		if e.fencedLocked(job.ProjectID, job.ConversationID) {
			e.mu.Unlock()
			return nil, ErrProjectStopping
		}
		job.Status, job.LastError, job.NextRunAt = "active", "", time.Now().UTC()
		if job.Mode == "interval" {
			job.NextRunAt = job.NextRunAt.Add(time.Duration(job.IntervalSeconds) * time.Second)
		}
		if job.PastEnd(job.NextRunAt) {
			e.mu.Unlock()
			return nil, errors.New("this Loop's end time has passed; create a new Loop to run more")
		}
		// Resuming after the limit is the user's go-ahead for the same amount again.
		if job.OverUsage() {
			job.TokensUsed = 0
		}
	} else {
		job.Status, job.NextRunAt, job.LastError = "paused", time.Time{}, "Stopped by user."
	}
	job.AttentionTaskID = ""
	err = e.store.UpdateLoopJob(ctx, job)
	if err == nil {
		e.signalLocked()
	}
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !active {
		_, err = e.StopConversation(ctx, job.ProjectID, job.ConversationID)
		if err != nil {
			return nil, err
		}
	}
	return e.store.GetLoopJob(ctx, id)
}

// Called under Engine.mu by every conversation/project stop, even when the
// schedule is idle. A stop must stop the plan, not just today's iteration.
func (e *Engine) pauseLoopJobsLocked(ctx context.Context, projectID, conversationID string) error {
	jobs, err := e.store.ListLoopJobs(ctx, projectID)
	if err != nil {
		return err
	}
	for i := range jobs {
		job := &jobs[i]
		if (job.Status != "active" && job.AttentionTaskID == "") || conversationID != "" && job.ConversationID != conversationID {
			continue
		}
		job.Status, job.NextRunAt, job.LastError = "paused", time.Time{}, "Stopped by user."
		job.AttentionTaskID = ""
		if err = e.store.UpdateLoopJob(ctx, job); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) loopScheduler() {
	defer close(e.loopDone)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastPoll := time.Now().UTC()
	lastIdleSweep := time.Time{}
	for {
		e.mu.Lock()
		changed := e.changed
		e.mu.Unlock()
		select {
		case <-e.loopStop:
			return
		case <-ticker.C:
		case <-changed:
		}
		ctx, cancel := context.WithTimeout(context.Background(), e.opts.CleanupTimeout)
		now := time.Now().UTC()
		if err := e.rebaseAfterSchedulerGap(ctx, lastPoll, now); err == nil {
			_ = e.DispatchLoops(ctx, now)
		}
		if e.IdleCompactionConfig().Enabled && (lastIdleSweep.IsZero() || now.Sub(lastIdleSweep) >= 30*time.Second) {
			lastIdleSweep = now
			sweepCtx, sweepCancel := context.WithCancel(context.Background())
			go func() {
				defer sweepCancel()
				select {
				case <-e.loopStop:
					sweepCancel()
				case <-sweepCtx.Done():
				}
			}()
			e.SweepIdleCompactions(sweepCtx, now)
			sweepCancel()
		}
		lastPoll = now
		cancel()
	}
}

// DispatchLoops is also the deterministic clock seam used by integration tests.
// Admission and durable iteration creation share the Engine lock with stops,
// deletes and regular submissions. No missed-tick queue, no overlapping fires.
func (e *Engine) DispatchLoops(ctx context.Context, now time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	if e.initErr != nil {
		return e.initErr
	}
	jobs, err := e.store.ListLoopJobs(ctx, "")
	if err != nil {
		return err
	}
	for i := range jobs {
		job := &jobs[i]
		if job.CurrentTaskID != "" {
			if e.jobs[job.CurrentTaskID] != nil {
				continue
			}
			children, err := e.store.ListSubtasks(ctx, job.CurrentTaskID)
			if err != nil {
				return err
			}
			live := false
			for _, child := range children {
				if e.jobs[child.ID] != nil {
					live = true
					break
				}
			}
			if live {
				continue
			}
			if err = e.settleLoopIterationLocked(ctx, job, now); err != nil {
				return err
			}
		}
		// An end time stops admitting new iterations; a running one finished above.
		// A late (busy/asleep) fire is judged by the actual start time.
		if start := job.NextRunAt; job.Status == "active" && job.CurrentTaskID == "" && (job.PastEnd(start) || !start.After(now) && job.PastEnd(now)) {
			job.Status, job.NextRunAt, job.LastError = "completed", time.Time{}, ""
			if err = e.store.UpdateLoopJob(ctx, job); err != nil {
				return err
			}
			continue
		}
		if job.Status != "active" || job.CurrentTaskID != "" || job.NextRunAt.After(now) || e.fencedLocked(job.ProjectID, job.ConversationID) {
			continue
		}
		if job.Mode == "interval" && now.Sub(job.NextRunAt) >= job.Interval() {
			if err = e.skipLoopTickLocked(ctx, job, now); err != nil {
				return err
			}
			continue
		}
		p, err := e.store.GetProject(ctx, job.ProjectID)
		if err != nil {
			return err
		}
		if p == nil || p.RootPath != job.RootPath || !reflect.DeepEqual(p.Workspace, job.Workspace) || job.RunMode == core.ModeLeader && p.LeaderEmployeeID != job.EmployeeID {
			job.Status, job.LastError, job.NextRunAt = "paused", "Project workspace or coordinator changed; create a new Loop for the new target.", time.Time{}
			if err = e.store.UpdateLoopJob(ctx, job); err != nil {
				return err
			}
			continue
		}
		emp, err := e.teamEmployee(ctx, job.EmployeeID)
		if err == nil && job.Workflow != nil {
			err = e.store.CheckWorkflowMembers(ctx, job.Workflow)
		}
		if err != nil {
			job.Status, job.LastError, job.NextRunAt = "paused", err.Error(), time.Time{}
			if err = e.store.UpdateLoopJob(ctx, job); err != nil {
				return err
			}
			continue
		}
		if e.chatCompactingLocked(&core.Task{ProjectID: job.ProjectID, ConversationID: job.ConversationID, AssignedEmployeeID: job.EmployeeID, Channel: core.ChannelProject}) {
			if job.Mode == "interval" {
				if err = e.skipLoopTickLocked(ctx, job, now); err != nil {
					return err
				}
			}
			continue
		}
		var admission *loopAdmission
		if job.Mode == "interval" {
			admission, err = e.reserveLoopLaneLocked(p)
			if err != nil {
				job.Status, job.LastError, job.NextRunAt = "paused", "Workspace unavailable; inspect the project before resuming.", time.Time{}
				if err = e.store.UpdateLoopJob(ctx, job); err != nil {
					return err
				}
				continue
			}
			if admission == nil {
				if err = e.skipLoopTickLocked(ctx, job, now); err != nil {
					return err
				}
				continue
			}
		}
		task := &core.Task{ID: core.NewID("task")}
		if err = e.store.StartLoopIteration(store.WithExecutionAdmission(ctx, nil, !e.ManagedExecutionAvailable()), job, task, now); err != nil {
			if admission != nil {
				e.dropLoopAdmissionLocked(admission)
			}
			if errors.Is(err, store.ErrLoopConflict) {
				continue
			}
			job.Status, job.LastError, job.NextRunAt = "paused", "Unable to start iteration; check the Bot and project configuration before resuming.", time.Time{}
			if errors.Is(err, ErrModelNotConfigured) || errors.Is(err, ErrEmployeeDisabled) {
				job.LastError = err.Error()
			}
			if err = e.store.UpdateLoopJob(ctx, job); err != nil {
				return err
			}
			continue
		}
		j := e.newJobLocked(context.Background(), task)
		j.admitted = emp
		j.loopAdmission = admission
		go e.run(j)
	}
	return nil
}

func (e *Engine) settleLoopIterationLocked(ctx context.Context, job *core.LoopJob, now time.Time) error {
	task, err := e.store.GetTask(ctx, job.CurrentTaskID)
	if err != nil {
		return err
	}
	if task == nil {
		return fmt.Errorf("Loop %s lost its current task", job.ID)
	}
	phase, err := e.store.TaskCleanupPhase(ctx, task.ID)
	if err != nil {
		return err
	}
	if phase != "" {
		if job.Status != "paused" || job.LastError == "" {
			job.Status, job.LastError, job.NextRunAt = "paused", "Remote cleanup is unresolved; verify it in the Loop session before resuming.", time.Time{}
			return e.store.UpdateLoopJob(ctx, job)
		}
		return nil
	}
	if !store.Terminal(task.Status) {
		// Unknown remote execution keeps its pointer and blocks resume until a
		// real cleanup receipt arrives. Never turn quarantine into a fresh run.
		if job.Status != "paused" || job.LastError == "" {
			job.Status, job.LastError, job.NextRunAt = "paused", "Execution or remote cleanup is unresolved; inspect the Loop session before resuming.", time.Time{}
			return e.store.UpdateLoopJob(ctx, job)
		}
		return nil
	}
	outcome, err := e.store.LoopTaskOutcome(ctx, task.ID)
	if err != nil {
		return err
	}
	children, err := e.store.ListSubtasks(ctx, task.ID)
	if err != nil {
		return err
	}
	failedStep := false
	for _, child := range children {
		if child.Status != core.TaskCompleted {
			failedStep = true
			break
		}
	}
	// Interval plans have no round budget. Two consecutive limits require
	// review rather than turning a recurring schedule into unlimited retries.
	repeatedLimit := job.Mode == "interval" && (job.LastOutcome == "quota" || job.LastOutcome == "rate_limit")
	job.LastTaskID, job.LastOutcome, job.CurrentTaskID = task.ID, outcome, ""
	// Stopped and failed iterations spent their tokens too. Usage is read once per
	// iteration, and only for plans that set a limit.
	if job.MaxTokens > 0 {
		usage, err := e.store.TurnUsage(ctx, task.ID)
		if err != nil {
			return err
		}
		if usage.Tokens != nil {
			job.TokensUsed = min(job.TokensUsed+usage.Tokens.Total, core.MaxLoopTokens)
		}
	}
	if !failedStep && !repeatedLimit && e.scheduleLoopReset(job, task, outcome, now) {
		return e.store.UpdateLoopJob(ctx, job)
	}
	if task.Status != core.TaskCompleted || outcome != "COMPLETE" && outcome != "CONTINUE" {
		if outcome == "BLOCKED" && job.Status == "active" {
			job.AttentionTaskID = task.ID
		}
		job.Status, job.NextRunAt = "paused", time.Time{}
		job.LastError = "Execution stopped, failed or needs input. Inspect the Loop session; resuming starts a new iteration, never replays the old one."
	} else if failedStep {
		// The Leader may have finished a failed step itself (user default), but a
		// repeating plan should not silently keep going past a broken step.
		job.Status, job.NextRunAt = "paused", time.Time{}
		job.LastError = "A workflow step did not complete; the coordinator finished this iteration. Future runs are paused for your review; resuming starts a new iteration, never replays the old one."
	} else if job.Status == "active" {
		job.LastError = ""
		switch {
		case job.Mode == "count" && strings.TrimSpace(job.Criteria) != "" && outcome == "COMPLETE":
			job.Status, job.NextRunAt = "completed", time.Time{}
		case job.Mode == "count" && job.Runs >= job.MaxRuns:
			job.Status, job.NextRunAt = "exhausted", time.Time{}
		case job.OverUsage():
			job.Status, job.NextRunAt, job.LastError = "paused", time.Time{}, loopUsageLimitReached
			job.AttentionTaskID = task.ID
		case job.Mode == "count":
			job.NextRunAt = now
		default:
			// Fixed cadence anchored at creation; skip every interval crossed
			// while busy/offline, then wait for the next future tick.
			interval := time.Duration(job.IntervalSeconds) * time.Second
			elapsed := now.Sub(job.CreatedAt)
			job.NextRunAt = now.Add(interval - elapsed%interval)
		}
	}
	return e.store.UpdateLoopJob(ctx, job)
}
