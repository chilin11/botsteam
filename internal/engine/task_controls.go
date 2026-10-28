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
	j := e.jobs[id]
	if j != nil {
		j.cancel()
	}
	e.mu.Unlock()
	if j == nil {
		h := BuildHandoff(id, task.AssignedEmployeeID, "", "Stopped by user before execution", "", nil, "", "No verified final result", 1)
		err = e.store.FinalizeTask(ctx, id, "", core.TaskCancelled, core.RunAborted, h.Summary, "user_interrupted", h)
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
func (e *Engine) dispatchAllowed(ctx context.Context, parentID string) error {
	c, err := e.store.TaskControl(ctx, parentID)
	if err != nil {
		return err
	}
	if c.DispatchPaused {
		return errors.New("dispatch paused by user interruption; summarize existing outcomes only; user must explicitly continue as a new request")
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
	if e.stopping[source.ProjectID] {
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
	emp, err := e.store.GetEmployee(ctx, member)
	if err != nil || emp == nil {
		return nil, errors.New("selected Bot not found")
	}
	description := source.Description + "\n\nExplicit user continuation of " + id + ". Inspect current files; prior partial work is not verified. Do not assume the previous model session continues.\nPrior WIP (unverified):\n" + store.BoundText(source.ResultSummary, 4000) + "\nUser changes:\n" + strings.TrimSpace(req.Instructions)
	next := &core.Task{ID: core.NewID("task"), ProjectID: source.ProjectID, AssignedEmployeeID: member, Title: "Continue: " + store.BoundText(source.Title, 400), Description: description, Mode: core.ModeDirect, Channel: source.Channel, Status: core.TaskPending}
	if err = e.store.RetryTask(ctx, id, req.Revision, next); err != nil {
		return nil, fmt.Errorf("continue task: %w", err)
	}
	j := e.newJobLocked(context.Background(), next)
	go e.run(j)
	return next, nil
}

var errDependencyInterrupted = errors.New("upstream interrupted by user")

func (e *Engine) setPhase(j *job, phase string) {
	e.mu.Lock()
	j.phase = phase
	runID := j.runID
	e.mu.Unlock()
	if j.ctx.Err() == nil {
		raw, _ := json.Marshal(map[string]string{"phase": phase})
		_ = e.emit(j.ctx, j.taskID, runID, "task_phase", string(raw))
	}
}
func (e *Engine) TaskView(t *core.Task) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if j := e.jobs[t.ID]; j != nil {
		t.RunID = j.runID
		t.Phase = j.phase
		if t.Phase == "" {
			t.Phase = "queued"
		}
	}
}
