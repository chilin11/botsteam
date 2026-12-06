package engine

import (
	"botsteam/internal/core"
	"context"
	"errors"
)

// DirectStopRequest selects either an entire single-Bot project conversation
// (including Bot changes), or a standalone Direct Bot queue without a conversation.
type DirectStopRequest struct {
	ProjectID      string `json:"project_id"`
	EmployeeID     string `json:"assigned_employee_id"`
	ConversationID string `json:"conversation_id"`
}

func (e *Engine) StopDirect(ctx context.Context, req DirectStopRequest) ([]string, error) {
	if req.ProjectID == "" || req.EmployeeID == "" {
		return nil, errors.New("project_id and assigned_employee_id required")
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, ErrClosed
	}
	active, err := e.store.ListActiveTasksByProject(ctx, req.ProjectID)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	if req.ConversationID != "" {
		// Check history too: a completed Leader/Loop root still makes this a
		// mixed team conversation, not a single-Bot stop scope.
		history, getErr := e.store.ListTasksByProject(ctx, req.ProjectID)
		if getErr != nil {
			e.mu.Unlock()
			return nil, getErr
		}
		for _, t := range history {
			if t.ConversationID == req.ConversationID && t.ParentID == "" && (t.Mode != core.ModeDirect || t.Loop != nil) {
				e.mu.Unlock()
				return nil, errors.New("conversation contains team or Loop roots; use the team stop scope")
			}
		}
	}
	tasks, ids := []core.Task{}, []string{}
	for _, t := range active {
		root := t.Mode == core.ModeDirect && t.ParentID == "" && t.Loop == nil
		match := req.ConversationID != "" && t.ConversationID == req.ConversationID
		if req.ConversationID == "" {
			match = t.Channel == core.ChannelDirect && t.AssignedEmployeeID == req.EmployeeID
		}
		if root && match {
			tasks = append(tasks, t)
			ids = append(ids, t.ID)
		}
	}
	// One transaction: no cleanup failure can leave another queued target unmarked.
	if err = e.store.InterruptControls(ctx, ids, "Direct chat stopped by user"); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	jobs := []*job{}
	for _, t := range tasks {
		if j := e.jobs[t.ID]; j != nil {
			j.cancel()
			jobs = append(jobs, j)
		} else {
			// No registered job owns it under e.mu: settle it as never started.
			h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", "Stopped by user before execution", "", nil, "", "No verified final result", 1)
			err = errors.Join(err, e.store.FinalizeTask(ctx, t.ID, "", core.TaskCancelled, core.RunAborted, h.Summary, "user_interrupted", h))
		}
	}
	e.mu.Unlock()
	return ids, errors.Join(err, e.drain(ctx, jobs))
}
