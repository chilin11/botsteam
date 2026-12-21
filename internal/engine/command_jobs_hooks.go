package engine

import (
	"context"
	"errors"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/runlog"
	"botsteam/internal/store"
)

// FinishCommandToolOutput is the run_events tool_execution_end hook. It closes
// only legacy output; the supervised stream may outlive both tool and task.
func (e *Engine) FinishCommandToolOutput(taskID, callID string) {
	e.commandHub.Finish(taskID, callID)
}

// RestoreCommandOutput rehydrates a finished supervised stream before the
// command-output HTTP/SSE handler checks for a missing buffer. It never creates
// a live subscription from SQLite or overwrites newer in-memory output.
func (e *Engine) RestoreCommandOutput(ctx context.Context, taskID, callID string) error {
	if e.commandHub == nil {
		return nil
	}
	if _, ok := e.commandHub.Snapshot(taskID, callID); ok {
		return nil
	}
	j, err := e.store.CommandJobForOutput(ctx, taskID, callID)
	if errors.Is(err, store.ErrCommandJobNotFound) {
		return nil
	}
	if err != nil || j.EndedAt == nil {
		return err
	}
	h := e.commandHub
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.streams[commandHubKey(taskID, callID)] == nil {
		s := h.streamLocked(taskID, callID)
		s.supervised, s.done = true, true
		s.buf, s.truncated, s.totalBytes, s.updatedAt = []byte(j.Tail.Output), j.Tail.Truncated, j.Tail.Bytes, time.Now()
	}
	return nil
}

// CommandToolBackgroundReceipt reports the durable detach fact for evidence.
// A later terminal exit does not rewrite the original tool's running receipt.
func (e *Engine) CommandToolBackgroundReceipt(ctx context.Context, taskID, runID, callID string) (bool, error) {
	j, err := e.store.CommandJobForOutput(ctx, taskID, callID)
	if errors.Is(err, store.ErrCommandJobNotFound) {
		return false, nil
	}
	return err == nil && j.RunID == runID && j.Background, err
}

// MarkCommandJobOriginReady is a post-run cleanup hook, NOT an agent_settled
// event handler. Call it only after observing that event, cleanup succeeded and
// the originating Run was durably settled. Signal candidate work only after
// the original job leaves the shared admission gate.
func (e *Engine) MarkCommandJobOriginReady(ctx context.Context, runID string) error {
	return e.store.MarkCommandJobOriginReady(ctx, runID)
}

func (e *Engine) RevokeCommandJobOrigin(ctx context.Context, runID string) error {
	return errors.Join(e.store.RevokeCommandJobOrigin(ctx, runID), e.RevokeRunLogs(runID))
}

// admitCommandContinuation provides the common in-process admission section
// for a future verified runtime adapter. reserve must synchronously register
// the new Run slot under e.mu using c.ID, or return without dispatching. It
// must not send anything to a model here. The adapter must acquire the durable
// send fence before any outbound handoff. No unverified runtime calls this.
// We conservatively treat activity elsewhere in the same project as busy too.
func (e *Engine) admitCommandContinuation(ctx context.Context, candidate store.CommandContinuation, origin store.CommandJob, reserve func(store.CommandContinuation, *core.Task) error) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.initErr != nil || reserve == nil {
		return false, nil
	}
	task, err := e.store.GetTask(ctx, origin.TaskID)
	if err != nil || task == nil || task.ProjectID != origin.Owner.ProjectID || e.fencedLocked(task.ProjectID, task.ConversationID) {
		return false, err
	}
	for _, j := range e.jobs { // includes queued input, children, approvals/questions and cleanup
		if j.projectID == task.ProjectID {
			return false, nil
		}
	}
	for _, c := range e.compactions {
		if c.task.ProjectID == task.ProjectID {
			return false, nil
		}
	}
	if candidate.JobID != origin.ID || candidate.ExitRevision != origin.Revision {
		return false, store.ErrCommandJobConflict
	}
	var c store.CommandContinuation
	if candidate.State == "claimed" {
		c, err = e.store.ResumeCommandContinuation(ctx, candidate)
	} else {
		c, err = e.store.ClaimCommandContinuation(ctx, candidate.JobID, candidate.ExitRevision)
	}
	if err != nil {
		return false, err
	}
	if err = reserve(c, task); err != nil {
		return false, err // same unsent reservation may be recovered; no network call yet
	}
	return true, nil
}

// RunLogManager is local to this engine. Only the authenticated runtime
// bridge supplies the host data directory, never a command argument.
func (m *CommandJobs) RunLogManager(dataDir string) *runlog.Manager {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.logs == nil && !m.closed {
		m.logs = runlog.NewManager(dataDir)
	}
	return m.logs
}

func (e *Engine) RevokeRunLogs(runID string) error {
	m := e.CommandJobs()
	if m == nil {
		return nil
	}
	m.mu.Lock()
	logs := m.logs
	m.mu.Unlock()
	if logs == nil {
		return nil
	}
	return logs.RevokeRun(runID)
}
