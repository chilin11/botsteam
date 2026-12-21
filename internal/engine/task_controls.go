package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type InterruptRequest struct {
	ExpectedRunID string `json:"expected_run_id"`
	Reason        string `json:"reason"`
}

func (e *Engine) InterruptTask(ctx context.Context, id string, req InterruptRequest) (*core.Task, error) {
	if len(req.Reason) > 1024 || len(req.ExpectedRunID) > 128 {
		return nil, errors.New("interruption input exceeds limit")
	}
	if req.Reason == "" {
		req.Reason = "User interrupted this task; do not automatically repeat it"
	}
	e.mu.Lock()
	task, err := e.store.GetTask(ctx, id)
	if err != nil || task == nil {
		e.mu.Unlock()
		return nil, errors.New("task not found")
	}
	if store.Terminal(task.Status) {
		e.mu.Unlock()
		return task, nil
	}
	control, err := e.store.InterruptControl(ctx, id, req.ExpectedRunID, req.Reason)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	if !control.UserInterrupted {
		e.mu.Unlock()
		return e.store.GetTask(ctx, id)
	}
	if task.Channel == core.ChannelProject && task.ConversationID != "" {
		if err = e.pauseLoopJobsLocked(ctx, task.ProjectID, task.ConversationID); err != nil {
			e.mu.Unlock()
			return nil, err
		}
	}
	e.notifyTaskLocked(id, task.ParentID)
	j := e.jobs[id]
	if j != nil {
		j.cancel()
	}
	e.mu.Unlock()
	if j == nil {
		h := BuildHandoff(id, task.AssignedEmployeeID, "", "Stopped by user before execution", "", nil, "", "No verified final result", 1)
		err = e.store.FinalizeTask(ctx, id, "", core.TaskCancelled, core.RunAborted, h.Summary, "user_interrupted", h)
		e.mu.Lock()
		e.notifyTaskLocked(id, task.ParentID)
		e.signalLocked()
		e.mu.Unlock()
	} else {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-j.done:
			err = j.err
		}
	}
	if err != nil {
		return nil, err
	}
	return e.store.GetTask(ctx, id)
}
func (e *Engine) dispatchAllowed(ctx context.Context, parentID string, assessments ...*WorkAssessment) error {
	c, err := e.store.TaskControl(ctx, parentID)
	if err != nil {
		return err
	}
	if c.DispatchPaused {
		return errors.New("dispatch paused by user interruption; summarize existing outcomes only; user must explicitly continue as a new request")
	}
	parent, err := e.store.GetTask(ctx, parentID)
	if err != nil {
		return err
	}
	// A workflow Loop's next round reruns every step, which is itself the
	// recovery path for a failed step; user stops still pause dispatch above.
	if parent != nil && parent.Mode == core.ModeLeader && parent.ParentID == "" && !workflowLoop(parent) {
		children, err := e.store.ListSubtasks(ctx, parentID)
		if err != nil {
			return err
		}
		if len(leaderTakeoverCandidates(children, c)) > 0 {
			if len(assessments) == 0 {
				return errLeaderTakeoverRequired
			}
			for _, assessment := range assessments {
				if assessment == nil || assessment.Escalates == "" {
					return errLeaderTakeoverRequired
				}
				source, err := e.store.GetTask(ctx, assessment.Escalates)
				if err != nil {
					return err
				}
				if source == nil || source.ParentID != parentID || source.ProjectID != parent.ProjectID || source.Status != core.TaskFailed || !needsCapabilityEscalation(source, source.ResultSummary) || takeoverStopped(source.Control) || e.jobs[source.ID] != nil {
					return errLeaderTakeoverRequired
				}
			}
			// The existing assessmentHandoff guard still checks target level,
			// one-continuation budget and handoff before any task is created.
		}
	}
	return nil
}

type RetryRequest struct {
	Revision     int    `json:"revision"`
	EmployeeID   string `json:"assigned_employee_id"`
	Instructions string `json:"instructions"`
}

func (e *Engine) RetryTask(ctx context.Context, id string, req RetryRequest) (*core.Task, error) {
	if len(req.Instructions) > 12000 {
		return nil, errors.New("retry instructions exceed limit")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	source, err := e.store.GetTask(ctx, id)
	if err != nil || source == nil {
		return nil, errors.New("task not found")
	}
	if drafts, err := e.store.Drafts(ctx, id); err != nil || len(drafts) > 0 && drafts[0].State != "approved" {
		return nil, errors.New("plan_first_resubmit_required")
	}
	if source.Loop != nil && source.Loop.JobID != "" {
		return nil, errors.New("resume this plan from Loop tasks; individual scheduled iterations cannot be retried")
	}
	if e.fencedLocked(source.ProjectID, source.ConversationID) {
		return nil, ErrProjectStopping
	}
	if !store.Terminal(source.Status) {
		return nil, errors.New("wait until this task has stopped")
	}
	c, err := e.store.TaskControl(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.ReplacementID != "" {
		return e.store.GetTask(ctx, c.ReplacementID)
	}
	if req.Revision != c.Revision {
		return nil, store.ErrControlConflict
	}
	member := req.EmployeeID
	if member == "" {
		member = source.AssignedEmployeeID
	}
	emp, err := e.dispatchEmployee(ctx, member)
	if err != nil {
		return nil, err
	}
	leader, err := e.continuationLeaderLocked(ctx, source)
	if err != nil {
		return nil, err
	}
	if source.Kind == core.TaskKindReview {
		if leader == nil {
			return nil, errors.New("cannot continue a review gate without its waiting coordinator")
		}
		source.ReadOnly = true // legacy gates may not have persisted this flag
	}
	description, err := e.continuationBrief(ctx, source, req.Instructions)
	if err != nil {
		return nil, err
	}
	// Continuing a Leader turn with the same Leader keeps team coordination; a
	// reassigned continuation runs directly with the selected Bot.
	mode := core.ModeDirect
	if source.Mode == core.ModeLeader && member == source.AssignedEmployeeID {
		mode = core.ModeLeader
	}
	title := strings.TrimPrefix(source.Title, "Continue: ")
	next := &core.Task{Persist: source.Persist, ID: core.NewID("task"), ProjectID: source.ProjectID, AssignedEmployeeID: member, Title: "Continue: " + store.BoundText(title, 400), Description: description, Mode: mode, Channel: source.Channel, ConversationID: source.ConversationID, ReadOnly: source.ReadOnly, Status: core.TaskPending}
	parentCtx := context.Background()
	if leader != nil {
		// The Leader is still waiting for members: run the continuation as its
		// sibling now. waitChildren includes it before resuming, and the replaced
		// source is no longer a takeover candidate, so nobody does the work twice.
		next.ParentID, next.Kind, next.DependencyTaskIDs, next.InputHandoff = source.ParentID, source.Kind, source.DependencyTaskIDs, source.InputHandoff
		parentCtx = leader.ctx
	}
	if e.chatCompactingLocked(next) {
		return nil, ErrContextBusy
	}
	if emp.IsACPEmployee() || interactiveWorkbench(ctx) {
		project, err := e.store.GetProject(ctx, next.ProjectID)
		if err != nil {
			return nil, err
		}
		if leader == nil {
			parentCtx = acpRootContext(ctx, next, project)
		} else if interactiveWorkbench(ctx) {
			// A user-created continuation is a new brief, not the original
			// coordinator assignment. Don't mint a fallback grant from its parent.
			parentCtx = acpChildContext(parentCtx, next, emp.IsACPEmployee())
		}
		if emp.IsACPEmployee() {
			if err := e.acpRunAllowed(parentCtx, next, emp, remoteProject(project)); err != nil {
				return nil, err
			}
		}
	}
	if err = e.store.RetryTask(store.WithExecutionAdmission(ctx, nil, !e.ManagedExecutionAvailable()), id, req.Revision, next); err != nil {
		return nil, fmt.Errorf("continue task: %w", err)
	}
	e.notifyTaskLocked(id, source.ParentID)
	j := e.newJobLocked(parentCtx, next)
	j.admitted = emp
	if leader != nil && leader.approved && !emp.IsACPEmployee() {
		j.timings = &phaseClock{}
		j.barrier = leader.barrier
	}
	go e.run(j)
	return next, nil
}

var errLeaderFinishingScope = errors.New("the coordinator is already finishing this member's remaining work in the current turn; continue after the turn ends if anything is still missing")

// continuationLeaderLocked returns the live Leader job a member continuation
// should join. Joining requires the Leader to be parked waiting for members
// (not yet resuming); otherwise a queued root continuation would only start
// after the Leader turn. Once the Leader is running again it already owns a
// failed member's scope as a takeover, so a second copy is refused.
func (e *Engine) continuationLeaderLocked(ctx context.Context, source *core.Task) (*job, error) {
	if source.ParentID == "" {
		return nil, nil
	}
	parent, err := e.store.GetTask(ctx, source.ParentID)
	if err != nil {
		return nil, err
	}
	leader := e.jobs[source.ParentID]
	if parent == nil || parent.ParentID != "" || parent.Mode != core.ModeLeader || store.Terminal(parent.Status) || leader == nil || leader.ctx.Err() != nil {
		return nil, nil
	}
	if leader.phase == "waiting_children" && !leader.childrenSettled {
		return leader, nil
	}
	children, err := e.store.ListSubtasks(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	control, err := e.store.TaskControl(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	for _, candidate := range leaderTakeoverCandidates(children, control) {
		if candidate.ID == source.ID {
			return nil, errLeaderFinishingScope
		}
	}
	return nil, nil
}

// Terminal persistence can precede final job removal. Takeover must wait for
// Pi teardown, event draining and all file leases to settle.
func (e *Engine) childrenSettledLocked(ctx context.Context, parentID string) (bool, error) {
	children, err := e.store.ChildStates(ctx, parentID)
	if err != nil {
		return false, err
	}
	return e.childrenRemovedLocked(children), nil
}
func (e *Engine) childrenRemovedLocked(children []store.ChildState) bool {
	for _, child := range children {
		if !store.Terminal(child.Status) || e.jobs[child.ID] != nil {
			return false
		}
	}
	return true
}

const continuationMarker = "\n\nExplicit user continuation of "
const continuationChanges = "\nUser changes:\n"

// continuationBrief keeps one copy of the original goal. Chained continuations never
// re-embed earlier continuation blocks, so the brief stays bounded: goal, latest WIP,
// the previous user changes, persisted team deliveries and the new instructions.
func (e *Engine) continuationBrief(ctx context.Context, source *core.Task, instructions string) (string, error) {
	goal, earlier := source.Description, ""
	if i := strings.Index(goal, continuationMarker); i >= 0 {
		goal = source.Description[:i]
		if j := strings.LastIndex(source.Description, continuationChanges); j > i {
			earlier = strings.TrimSpace(source.Description[j+len(continuationChanges):])
		}
	}
	var b strings.Builder
	b.WriteString(goal)
	b.WriteString(continuationMarker + source.ID + ". Inspect current files; prior partial work is not verified. Do not assume the previous model session continues.\nPrior WIP (unverified):\n" + store.BoundText(source.ResultSummary, 4000) + "\n")
	if earlier != "" {
		b.WriteString("Earlier user changes (already requested before):\n" + store.BoundText(earlier, 2000) + "\n")
	}
	children, err := e.continuationDeliveries(ctx, source)
	if err != nil {
		return "", err
	}
	if deliveries, omitted := readyDeliveries(children); len(deliveries)+len(omitted) > 0 {
		raw, _ := json.Marshal(map[string]any{"deliveries": deliveries, "omitted_task_ids": omitted})
		b.WriteString("Prior team deliveries (persisted model reports, not verified; reuse finished work instead of redoing it, task_result for omitted IDs):\n" + string(raw) + "\n")
	}
	b.WriteString(strings.TrimPrefix(continuationChanges, "\n") + strings.TrimSpace(instructions))
	return b.String(), nil
}

// continuationDeliveries collects children of the source and of its earlier
// continuations (following retry_of, at most 8 hops), newest attempt last, so a
// chained continuation still sees work finished before the first stop. readyDeliveries
// then bounds the total and lists the rest as omitted IDs for task_result.
func (e *Engine) continuationDeliveries(ctx context.Context, source *core.Task) ([]core.Task, error) {
	chain := []string{source.ID}
	for id, hops := source.ID, 0; hops < 8; hops++ {
		c, err := e.store.TaskControl(ctx, id)
		if err != nil {
			return nil, err
		}
		if c.RetryOf == "" {
			break
		}
		chain = append(chain, c.RetryOf)
		id = c.RetryOf
	}
	all := []core.Task{}
	for i := len(chain) - 1; i >= 0; i-- { // oldest attempt first; newest children win the budget
		rows, err := e.childrenWithDeliveries(ctx, chain[i])
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
	}
	return all, nil
}

var errDependencyInterrupted = errors.New("upstream interrupted by user")

// setPhase records a real phase transition; repeating the current phase (e.g.
// waitDirectTurn waking again while still queued) writes no event row.
func (e *Engine) setPhase(j *job, phase string) {
	e.mu.Lock()
	changed := j.phase != phase
	j.phase = phase
	if phase == "waiting_children" {
		j.childrenSettled = false
	}
	runID := j.runID
	e.mu.Unlock()
	if changed && j.ctx.Err() == nil {
		raw, _ := json.Marshal(map[string]string{"phase": phase})
		_ = e.emit(j.ctx, j.taskID, runID, "task_phase", string(raw))
	}
}

// resetPhase returns a re-admitted job to the implicit "queued" phase without an
// event, so a stale parked/running phase does not outlive its attempt.
func (e *Engine) resetPhase(j *job) {
	e.mu.Lock()
	j.phase = ""
	e.mu.Unlock()
}
func (e *Engine) TaskView(t *core.Task) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t.SteerAfterTurn = false
	if j := e.jobs[t.ID]; j != nil {
		t.RunID = j.runID
		t.Phase = j.phase
		if t.Phase == "" {
			t.Phase = "queued"
		}
	}
}
