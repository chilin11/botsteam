package engine

import (
	"context"
	"strings"

	"botsteam/internal/store"
)

// DeleteHistory is atomic with every task admission and maintenance operation.
// A durable terminal task alone does not prove that its process has closed.
func (e *Engine) DeleteHistory(ctx context.Context, projectID, conversationID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	if e.initErr != nil {
		return e.initErr
	}
	for key, stopping := range e.stopping {
		if stopping && (key == projectID || key == stopKey(projectID, conversationID) || conversationID == "" && strings.HasPrefix(key, projectID+"\x00")) {
			return store.ErrHistoryBusy
		}
	}
	ids, err := e.store.HistoryTaskIDs(ctx, projectID, conversationID)
	if err != nil {
		return err
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
		if e.jobs[id] != nil || e.activeRuns[id] != nil || e.compactions[id] != nil {
			return store.ErrHistoryBusy
		}
	}
	if conversationID == "" {
		for _, job := range e.jobs {
			if job.projectID == projectID {
				return store.ErrHistoryBusy
			}
		}
	}
	for _, compact := range e.compactions {
		if compact.task.ProjectID == projectID && (conversationID == "" || selected[compact.task.ID]) {
			return store.ErrHistoryBusy
		}
	}
	if err := e.store.DeleteHistory(ctx, projectID, conversationID); err != nil {
		return err
	}
	e.signalLocked()
	return nil
}
