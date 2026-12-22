package engine

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

type SubmitTaskRequest struct {
	Persist              bool                        `json:"persist,omitempty"`
	PlanFirst            bool                        `json:"plan_first,omitempty"`
	Workflow             json.RawMessage             `json:"workflow,omitempty"`
	WorkflowID           json.RawMessage             `json:"workflow_id,omitempty"`
	WorkspaceExpectation *store.ExecutionExpectation `json:"workspace_expectation,omitempty"`
	ProjectID            string                      `json:"project_id"`
	Title                string                      `json:"title"`
	Description          string                      `json:"description"`
	Channel              string                      `json:"channel,omitempty"`
	Mode                 core.ExecutionMode          `json:"mode,omitempty"`
	AssignedEmployeeID   string                      `json:"assigned_employee_id,omitempty"`
	ParentTaskID         string                      `json:"parent_task_id,omitempty"`
	ConversationID       string                      `json:"conversation_id,omitempty"` // project chat thread; empty uses the latest
	Loop                 *core.LoopConfig            `json:"loop,omitempty"`
	AttachmentIDs        []string                    `json:"attachment_ids,omitempty"`
	ClientSubmissionID   string                      `json:"client_submission_id,omitempty"` // optional 128-bit phone receipt
}

func (e *Engine) SubmitTask(ctx context.Context, req SubmitTaskRequest) (*core.Task, error) {
	return e.submit(ctx, req, false)
}
func (e *Engine) submit(ctx context.Context, req SubmitTaskRequest, insideFence bool) (*core.Task, error) {
	submittedAt := time.Now()
	if strings.TrimSpace(req.ProjectID) == "" || strings.TrimSpace(req.Title) == "" {
		return nil, errors.New("project_id and title required")
	}
	if req.Persist && (req.Loop != nil || len(req.Workflow) != 0 || len(req.WorkflowID) != 0) {
		return nil, errors.New("Persist is only available for chat tasks, not Loops or workflows")
	}
	if req.PlanFirst {
		if req.Loop != nil || len(req.Workflow) != 0 || len(req.WorkflowID) != 0 {
			return nil, errPlanMode
		}
		if req.ParentTaskID != "" || req.Mode == core.ModeDirect || req.Channel == core.ChannelDirect {
			return nil, errPlanTeam
		}
	}
	if req.ParentTaskID != "" {
		return nil, errors.New("children must be created by the active coordinator via delegation")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.initErr != nil {
		return nil, fmt.Errorf("engine recovery: %w", e.initErr)
	}
	if e.fencedLocked(req.ProjectID, req.ConversationID) && !insideFence {
		return nil, ErrProjectStopping
	}
	p, err := e.store.GetProject(ctx, req.ProjectID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("project %s not found", req.ProjectID)
	}
	channel := req.Channel
	if channel == "" {
		channel = core.ChannelProject
	}
	if channel != core.ChannelProject && channel != core.ChannelDirect {
		return nil, errors.New("invalid conversation channel")
	}
	if req.PlanFirst && core.IsDirectorylessProject(p) {
		return nil, errPlanTeam
	}
	if core.IsDirectorylessProject(p) && !e.admitDirectoryless(ctx, p, channel, req.Mode, req.AssignedEmployeeID, req.ConversationID) {
		return nil, errors.New("directoryless chat requires its selected Bot in the direct channel and direct mode")
	}
	mode := req.Mode
	if channel == core.ChannelDirect {
		if mode == core.ModeLeader || req.AssignedEmployeeID == "" {
			return nil, errors.New("direct conversation requires a selected Bot in direct mode")
		}
		mode = core.ModeDirect
	}
	if mode == "" {
		if req.AssignedEmployeeID != "" && req.AssignedEmployeeID != p.LeaderEmployeeID {
			mode = core.ModeDirect
		} else {
			mode = p.Mode
		}
	}
	id := req.AssignedEmployeeID
	if id == "" {
		if mode == core.ModeLeader {
			id = p.LeaderEmployeeID
		} else {
			id = p.DefaultEmployeeID
		}
	}
	if req.PlanFirst {
		if mode != core.ModeLeader || id != p.LeaderEmployeeID {
			return nil, errPlanTeam
		}
		if err = e.planAdmission(ctx, p, id, req); err != nil {
			return nil, err
		}
	}
	if err = e.executionAdmission(ctx, p, req, id, channel); err != nil {
		return nil, err
	}
	emp, err := e.submitEmployee(ctx, id, mode, req.Loop != nil, remoteProject(p)) // acp.go
	if err != nil {
		return nil, err
	}
	if mode == core.ModeLeader && (emp.Role != "leader" || emp.ID != p.LeaderEmployeeID) {
		return nil, errors.New("team mode requires the project's configured coordinator")
	}
	if req.Loop, err = e.freezeLoop(ctx, req, mode, channel, emp, false); err != nil {
		return nil, err
	}
	taskID := core.NewID("task")
	if req.ClientSubmissionID != "" {
		if len(req.ClientSubmissionID) != 32 || strings.ToLower(req.ClientSubmissionID) != req.ClientSubmissionID {
			return nil, errors.New("invalid client submission ID")
		}
		if _, err := hex.DecodeString(req.ClientSubmissionID); err != nil {
			return nil, errors.New("invalid client submission ID")
		}
		// CreateDispatchTasks uses a plain INSERT in a transaction. A collision cannot
		// replace a task, bind attachments twice, or reach dispatch.
		taskID = "task_mobile_" + req.ClientSubmissionID
	}
	t := &core.Task{Persist: req.Persist, PlanFirst: req.PlanFirst, ID: taskID, ProjectID: p.ID, Title: req.Title, Description: req.Description, AssignedEmployeeID: id, Mode: mode, Channel: channel, ConversationID: req.ConversationID, Status: core.TaskPending, Loop: req.Loop}
	t.AttachmentIDs = append([]string(nil), req.AttachmentIDs...)
	if e.chatCompactingLocked(t) {
		return nil, ErrContextBusy
	}
	if err = e.store.CreateDispatchTasks(store.WithExecutionAdmission(ctx, req.WorkspaceExpectation, !e.ManagedExecutionAvailable()), []*core.Task{t}, ""); err != nil {
		return nil, err
	}
	if err = e.emit(ctx, t.ID, "", "task_created", t.Title); err != nil {
		cleanup, cancel := e.cleanupContext()
		defer cancel()
		return nil, errors.Join(err, e.store.FinalizeTask(cleanup, t.ID, "", core.TaskFailed, core.RunFailed, "Task creation audit failed", err.Error(), nil))
	}
	j := e.newJobLocked(acpRootContext(ctx, t, p), t)
	j.submittedAt = submittedAt
	if t.PlanFirst {
		j.planning = 1
	}
	j.admitted = emp
	go e.run(j)
	return t, nil
}

// ExecuteTask registers an existing pending task in the same dispatch fence as SubmitTask.
func (e *Engine) ExecuteTask(ctx context.Context, id string) error {
	submittedAt := time.Now()
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return ErrClosed
	}
	if _, ok := e.jobs[id]; ok {
		e.mu.Unlock()
		return errors.New("task already dispatched")
	}
	t, err := e.store.GetTask(ctx, id)
	if err != nil {
		e.mu.Unlock()
		return err
	}
	if t == nil {
		e.mu.Unlock()
		return fmt.Errorf("task %s not found", id)
	}
	if drafts, err := e.store.Drafts(ctx, id); err != nil || len(drafts) > 0 {
		e.mu.Unlock()
		return store.ErrPlanRevision
	}
	if e.chatCompactingLocked(t) {
		e.mu.Unlock()
		return ErrContextBusy
	}
	if store.Terminal(t.Status) {
		e.mu.Unlock()
		return errors.New("task is already terminal")
	}
	if e.fencedLocked(t.ProjectID, t.ConversationID) {
		e.mu.Unlock()
		return ErrProjectStopping
	}
	emp, err := e.dispatchEmployee(ctx, t.AssignedEmployeeID)
	if err == nil && workflowLoop(t) {
		err = e.store.CheckWorkflowMembers(ctx, t.Loop.Workflow)
	}
	if err != nil {
		e.mu.Unlock()
		return err
	}
	j := e.newJobLocked(ctx, t)
	j.submittedAt = submittedAt
	j.admitted = emp
	e.mu.Unlock()
	e.run(j)
	return j.err
}
