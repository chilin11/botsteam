package engine

import (
	"context"

	"botsteam/internal/core"
)

// Root turns serialize within one conversation through actual cleanup; child
// tasks remain parallel and direct Bot chats keep their own scope.
func (e *Engine) waitDirectTurn(ctx context.Context, task *core.Task, waiting func()) error {
	if task.ParentID != "" || (task.Channel == core.ChannelDirect && task.Mode != core.ModeDirect) {
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.mu.Lock()
		changed := e.changed
		live := make([]string, 0, len(e.activeRuns))
		for id, job := range e.jobs {
			if job.projectID == task.ProjectID && job.runID != "" {
				live = append(live, id)
			}
		}
		e.mu.Unlock()
		prior, err := e.store.EarlierDirectTurns(ctx, task, live)
		if err != nil || len(prior) == 0 {
			return err
		}
		waiting()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
