package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// stopKey scopes a team-stop fence: a whole project, or one conversation in it.
func stopKey(projectID, conversationID string) string {
	if conversationID == "" {
		return projectID
	}
	return projectID + "\x00" + conversationID
}

// fencedLocked reports whether a project-wide or this conversation's stop is draining.
func (e *Engine) fencedLocked(projectID, conversationID string) bool {
	return e.stopping[projectID] || (conversationID != "" && e.stopping[stopKey(projectID, conversationID)])
}

func (e *Engine) CancelTask(ctx context.Context, id string) error {
	_, err := e.InterruptTask(ctx, id, InterruptRequest{})
	return err
}
func (e *Engine) beginStop(ctx context.Context, projectID, conversationID string) ([]*job, []core.Task, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, nil, ErrClosed
	}
	key := stopKey(projectID, conversationID)
	if e.fencedLocked(projectID, conversationID) {
		return nil, nil, ErrProjectStopping
	}
	p, err := e.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		return nil, nil, fmt.Errorf("project %s not found", projectID)
	}
	if err = e.pauseLoopJobsLocked(ctx, projectID, conversationID); err != nil {
		return nil, nil, err
	}
	e.stopping[key] = true
	active, err := e.store.ListActiveTasksByProject(ctx, projectID)
	if err != nil {
		delete(e.stopping, key)
		return nil, nil, err
	}
	// Team stop excludes independent direct conversations in this workspace.
	team := make([]core.Task, 0, len(active))
	list := []*job{}
	for _, task := range active {
		if task.Channel == core.ChannelDirect || (conversationID != "" && task.ConversationID != conversationID) {
			continue // other conversations of this project keep running
		}
		team = append(team, task)
		if j := e.jobs[task.ID]; j != nil {
			j.cancel()
			list = append(list, j)
		}
	}
	return list, team, nil
}
func (e *Engine) endStop(key string) {
	e.mu.Lock()
	delete(e.stopping, key)
	e.signalLocked()
	e.mu.Unlock()
}
func (e *Engine) drain(ctx context.Context, jobs []*job) error {
	var all error
	for _, j := range jobs {
		select {
		case <-ctx.Done():
			return errors.Join(all, ctx.Err())
		case <-j.done:
			all = errors.Join(all, j.err)
		}
	}
	return all
}
func (e *Engine) stop(ctx context.Context, projectID, conversationID string, keepFence bool) ([]core.HandoffContract, error) {
	jobs, tasks, err := e.beginStop(ctx, projectID, conversationID)
	if err != nil {
		return nil, err
	}
	key := stopKey(projectID, conversationID)
	err = e.drain(ctx, jobs)
	if ctx.Err() != nil {
		go func() { _ = e.drain(context.Background(), jobs); e.endStop(key) }()
		return nil, err
	}
	if !keepFence || err != nil {
		defer e.endStop(key)
	}
	wips := []core.HandoffContract{}
	for _, t := range tasks {
		latest, getErr := e.store.GetTask(ctx, t.ID)
		if getErr != nil {
			err = errors.Join(err, getErr)
			continue
		}
		if latest == nil {
			err = errors.Join(err, fmt.Errorf("stopped task %s disappeared", t.ID))
			continue
		}
		if !store.Terminal(latest.Status) {
			h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", "Cancelled before dispatch", "", nil, "", "No final output", 1)
			if getErr = e.store.FinalizeTask(ctx, t.ID, "", core.TaskCancelled, core.RunAborted, h.Summary, "cancelled", h); getErr != nil {
				err = errors.Join(err, getErr)
				continue
			}
			latest.Handoff = h
		}
		if latest.Handoff != nil {
			wips = append(wips, *latest.Handoff)
		}
	}
	if keepFence && err != nil {
		e.endStop(key)
	}
	return wips, err
}
func (e *Engine) StopAllTasks(ctx context.Context, projectID string) ([]core.HandoffContract, error) {
	return e.stop(ctx, projectID, "", false)
}

// StopConversation stops one project-chat conversation; other conversations and
// direct chats in the same project keep running.
func (e *Engine) StopConversation(ctx context.Context, projectID, conversationID string) ([]core.HandoffContract, error) {
	return e.stop(ctx, projectID, conversationID, false)
}
func (e *Engine) PivotWorkflow(ctx context.Context, projectID, newGoal string) (*core.Task, error) {
	if strings.TrimSpace(newGoal) == "" {
		return nil, errors.New("new goal required")
	}
	// Do not drain existing work for a replacement that cannot start.
	p, err := e.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("project %s not found", projectID)
	}
	if _, err = e.submitEmployee(ctx, p.LeaderEmployeeID, core.ModeLeader, false, remoteProject(p)); err != nil {
		return nil, err
	}
	wips, err := e.stop(ctx, projectID, "", true)
	if err != nil {
		return nil, err
	}
	defer e.endStop(projectID)
	var b strings.Builder
	b.WriteString("New user goal (preserve in full):\n" + newGoal + "\n\nPrior WIP (bounded, unverified):\n")
	budget := 16 * 1024
	for _, w := range wips {
		row := fmt.Sprintf("%s: %s\n", w.SourceTaskID, store.BoundText(w.Summary, 2048))
		if len(row) > budget {
			b.WriteString("[additional WIP omitted; inspect task_result]\n")
			break
		}
		budget -= len(row)
		b.WriteString(row)
	}
	return e.submit(ctx, SubmitTaskRequest{ProjectID: projectID, Title: "[Pivot] " + store.BoundText(newGoal, 512), Description: b.String(), Mode: core.ModeLeader}, true)
}
