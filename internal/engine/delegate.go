package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func (e *Engine) DelegateSubtask(ctx context.Context, parentTaskID, assignedBotID, title, description string, upstreamHandoff *core.HandoffContract, dependencyTaskIDs ...string) (*core.Task, error) {
	return e.delegateSubtask(ctx, parentTaskID, assignedBotID, title, description, upstreamHandoff, nil, dependencyTaskIDs...)
}

func (e *Engine) delegateSubtask(ctx context.Context, parentTaskID, assignedBotID, title, description string, upstreamHandoff *core.HandoffContract, assessment *WorkAssessment, dependencyTaskIDs ...string) (*core.Task, error) {
	return e.delegateSubtaskMode(ctx, parentTaskID, assignedBotID, title, description, upstreamHandoff, assessment, false, dependencyTaskIDs...)
}

func (e *Engine) delegateSubtaskMode(ctx context.Context, parentTaskID, assignedBotID, title, description string, upstreamHandoff *core.HandoffContract, assessment *WorkAssessment, readOnly bool, dependencyTaskIDs ...string) (*core.Task, error) {
	submittedAt := time.Now()
	if err := assessment.validate(); err != nil {
		return nil, err
	}
	if err := validateReadOnly(readOnly, assessment); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.initErr != nil {
		return nil, e.initErr
	}
	parent, err := e.store.GetTask(ctx, parentTaskID)
	if err != nil {
		return nil, err
	}
	if parent == nil {
		return nil, fmt.Errorf("parent task %s not found", parentTaskID)
	}
	if err := e.dispatchAllowed(ctx, parent.ID, assessment); err != nil {
		return nil, err
	}
	if e.fencedLocked(parent.ProjectID, parent.ConversationID) {
		return nil, ErrProjectStopping
	}
	parentJob := e.jobs[parent.ID]
	if parentJob != nil && parentJob.planning > 0 {
		return nil, store.ErrPlanRevision
	}
	if parentJob != nil && parentJob.ctx.Err() != nil {
		return nil, parentJob.ctx.Err()
	}
	if store.Terminal(parent.Status) {
		return nil, errors.New("cannot delegate from a terminal task")
	}
	if workflowLoop(parent) {
		return nil, errWorkflowLoopOnly
	}
	var receipt *PlanReceipt
	if assessment != nil {
		if parentJob == nil || parent.Mode != core.ModeLeader {
			return nil, errors.New("assessed delegation requires an active coordinator and a member target")
		}
		id, hash := singlePlanIdentity(assignedBotID, title, description, upstreamHandoff, dependencyTaskIDs, assessment, readOnly)
		existing, err := e.store.TaskPlan(ctx, parent.ID, id)
		if err != nil {
			return nil, err
		}
		if existing != "" {
			var prior PlanReceipt
			if json.Unmarshal([]byte(existing), &prior) != nil || prior.Hash != hash || len(prior.Tasks) != 1 {
				return nil, errors.New("invalid stored single assignment")
			}
			return e.store.GetTask(ctx, prior.Tasks[0].TaskID)
		}
		receipt = &PlanReceipt{ID: id, Summary: title, Hash: hash}
	}
	target, err := e.delegationEmployeeFor(ctx, parent, parentJob, assignedBotID, false, assessment, readOnly)
	if err != nil {
		return nil, err
	}
	emp := target.Employee
	if assessment != nil && emp.Role == "leader" {
		return nil, errors.New("assessed delegation requires a member target")
	}
	children, err := e.store.ListSubtasks(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	// Assessed singles already use their persisted receipt above. For ordinary
	// singles only coalesce identical, still-live requests under this parent.
	if assessment == nil && emp.ID == assignedBotID && parent.Mode == core.ModeLeader && parent.Loop == nil {
		var planned map[string]bool
		for i := range children {
			c := &children[i]
			if c.AssignedEmployeeID != emp.ID || c.Title != title || c.Description != description || c.Kind != "" || store.Terminal(c.Status) || takeoverStopped(c.Control) {
				continue
			}
			if c.ReadOnly != readOnly || !slices.Equal(c.DependencyTaskIDs, dependencyTaskIDs) || e.jobs[c.ID] == nil || e.jobs[c.ID].ctx.Err() != nil {
				continue
			}
			if c.InputHandoff != nil || upstreamHandoff != nil {
				// Compare the actual snapshots, not just the source task IDs.
				want, wantErr := json.Marshal(upstreamHandoff)
				got, gotErr := json.Marshal(c.InputHandoff)
				if wantErr != nil || gotErr != nil || !slices.Equal(want, got) {
					continue
				}
			}
			if planned == nil {
				nodes, err := e.planNodes(ctx, parent.ID)
				if err != nil {
					return nil, err
				}
				planned = make(map[string]bool, len(nodes))
				for _, n := range nodes {
					planned[n.TaskID] = true
				}
			}
			if !planned[c.ID] {
				return e.store.GetTask(ctx, c.ID)
			}
		}
	}
	if len(children) >= 32 {
		return nil, errors.New("task delegation budget exceeded (32 children)")
	}
	if assessment != nil && assessment.Escalates != "" {
		for _, dependency := range dependencyTaskIDs {
			if dependency == assessment.Escalates {
				return nil, errors.New("an incomplete escalation source is not a successful dependency; omit it")
			}
		}
	}
	if handoff, err := e.assessmentHandoff(ctx, parent, emp, assessment, map[string]bool{}); err != nil {
		return nil, err
	} else if handoff != nil {
		if upstreamHandoff != nil {
			return nil, errors.New("escalation handoff is copied by Go; omit the model-supplied handoff")
		}
		upstreamHandoff = handoff
	}
	child := &core.Task{
		ID:                 core.NewID("task"),
		ProjectID:          parent.ProjectID,
		ParentID:           parent.ID,
		Title:              title,
		Description:        description,
		AssignedEmployeeID: emp.ID,
		Mode:               core.ModeDirect,
		Status:             core.TaskPending,
		ReadOnly:           readOnly,
		InputHandoff:       upstreamHandoff,
		DependencyTaskIDs:  dependencyTaskIDs,
	}
	var payload []byte
	if receipt != nil {
		receipt.Tasks = []PlanNode{{Key: "work", TaskID: child.ID, EmployeeID: emp.ID, Title: title, ReadOnly: readOnly, Assessment: assessment, Level: emp.TaskLevel}}
		payload, _ = json.Marshal(receipt)
	}
	err = e.store.CreateDispatchTasks(ctx, []*core.Task{child}, string(payload))
	if err != nil {
		return nil, fmt.Errorf("create child task: %w", err)
	}
	if receipt == nil {
		owner := emp.ID
		if emp.ID != assignedBotID {
			owner += " (configured fallback for " + assignedBotID + ")"
		}
		_ = e.emit(ctx, child.ID, "", "task_created", fmt.Sprintf("Delegated from %s to %s: %s", parent.ID, owner, child.Title))
	}
	childContext := context.Background()
	if parentJob != nil {
		childContext = e.dispatchContext(parentJob, parent)
	}
	j := e.newJobLocked(acpChildContext(childContext, child, target.allowACP), child)
	j.submittedAt = submittedAt
	j.admitted = emp
	if parentJob != nil && parentJob.approved {
		j.barrier = parentJob.barrier
		if !emp.IsACPEmployee() {
			j.timings = &phaseClock{}
		}
	}
	if parentJob != nil {
		select {
		case parentJob.yield <- struct{}{}:
		default:
		}
	}
	go e.run(j)

	return child, nil
}
