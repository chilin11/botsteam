package engine

import (
	"botsteam/internal/store"
	"context"
	"sync"
)

func (e *Engine) AcquireWorkspaceFence(ctx context.Context, project, conversation string) (func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkWorkspaceIdleLocked(ctx, project, conversation); err != nil {
		return nil, err
	}
	key := stopKey(project, conversation)
	e.stopping[key] = true
	return sync.OnceFunc(func() { e.endStop(key) }), nil
}
func (e *Engine) CheckWorkspaceIdle(ctx context.Context, project, conversation string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.checkWorkspaceIdleLocked(ctx, project, conversation)
}
func (e *Engine) checkWorkspaceIdleLocked(ctx context.Context, project, conversation string) error {
	if e.closed || e.initErr != nil || conversation == "" || e.fencedLocked(project, conversation) {
		return store.ErrExecutionBusy
	}
	for _, j := range e.jobs {
		if j.projectID != project {
			continue
		}
		t, err := e.store.GetTask(ctx, j.taskID)
		if err != nil || t == nil || t.ConversationID == conversation {
			return store.ErrExecutionBusy
		}
	}
	for _, c := range e.compactions {
		if c.task.ProjectID == project && c.task.ConversationID == conversation {
			return store.ErrExecutionBusy
		}
	}
	return e.store.WorkspaceBusy(ctx, project, conversation)
}
