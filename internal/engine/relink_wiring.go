package engine

import (
	"context"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// WithProjectRelinkFence uses the same admission lock as submit, retry, Loop
// scheduling, history deletion and compaction. Keep the lock until the binding
// transaction and broker invalidation have both finished.
func (e *Engine) WithProjectRelinkFence(ctx context.Context, source, authority string, targets []string, work func() error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.initErr != nil {
		return store.ErrRelinkBusy
	}
	ids := map[string]bool{source: true}
	for _, id := range targets {
		ids[id] = true
	}
	for id := range ids {
		for key, stopped := range e.stopping {
			if stopped && (key == id || strings.HasPrefix(key, id+"\x00")) {
				return &store.RelinkBusyProject{ProjectID: id}
			}
		}
		for _, j := range e.jobs {
			if j.projectID == id {
				return &store.RelinkBusyProject{ProjectID: id}
			}
		}
		for _, c := range e.compactions {
			if c.task.ProjectID == id {
				return &store.RelinkBusyProject{ProjectID: id}
			}
		}
		active, err := e.store.HasActiveCommandJobs(ctx, id)
		if err != nil {
			return err
		}
		if active {
			return &store.RelinkBusyProject{ProjectID: id}
		}
		loops, err := e.store.ListLoopJobs(ctx, id)
		if err != nil {
			return err
		}
		for _, j := range loops {
			if j.Status == "active" || j.CurrentTaskID != "" {
				return &store.RelinkBusyProject{ProjectID: id}
			}
		}
	}
	for _, a := range e.remoteUnknownAuthority {
		if authority != "" && a == authority {
			return &store.RelinkBusyProject{ProjectID: source}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return work()
}

// AcknowledgeCommandJobCleanup is a user-verified quarantine release. Hold
// admission until the store commits the acknowledgement and its audit event.
func (e *Engine) AcknowledgeCommandJobCleanup(ctx context.Context, taskID, jobID string, revision int64) (CommandJobResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.initErr != nil || e.jobs[taskID] != nil || e.CommandJobs().liveCommand(jobID) != nil {
		return CommandJobResult{}, store.ErrCommandJobConflict
	}
	job, err := e.store.AcknowledgeCommandJobCleanup(ctx, taskID, jobID, revision)
	if err != nil {
		return CommandJobResult{}, err
	}
	e.signalLocked()
	return commandJobResult(job), nil
}

func verifyRunSession(emp *core.Employee, config *piruntime.Config) error {
	if emp.IsACPEmployee() || config.SessionFile == "" {
		return nil
	}
	return piruntime.EnsureSessionCWD(config.SessionDir, config.SessionFile, config.SessionID, config.WorkDir)
}

func (e *Engine) finishCommandOrigin(ctx context.Context, runID string, cancelled, ready bool) error {
	if cancelled {
		return e.RevokeCommandJobOrigin(ctx, runID)
	}
	if ready {
		return e.MarkCommandJobOriginReady(ctx, runID)
	}
	return nil
}
