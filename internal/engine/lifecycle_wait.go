package engine

import (
	"context"
	"fmt"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func (e *Engine) waitDependencies(ctx context.Context, t *core.Task) error {
	return e.waitTimedDependencies(ctx, t, nil)
}
func (e *Engine) waitTimedDependencies(ctx context.Context, t *core.Task, c *phaseClock) error {
	defer c.end()
	if len(t.DependencyTaskIDs) == 0 {
		return nil
	}
	e.mu.Lock()
	changed, unwatch := e.watchTasksLocked(t.DependencyTaskIDs...)
	e.mu.Unlock()
	defer unwatch()
	for {
		ready := true
		deps, err := e.store.DependencyStates(ctx, t)
		if err != nil {
			return err
		}
		select {
		case <-changed:
			continue
		default:
		}
		for _, dep := range deps {
			if store.Terminal(dep.Status) && dep.Status != core.TaskCompleted {
				if dep.Control != nil && (dep.Control.UserInterrupted || dep.Control.BlockedBy != "") {
					if err := e.store.BlockTask(ctx, t.ID, dep.ID); err != nil {
						return err
					}
					e.mu.Lock()
					e.notifyTaskLocked(t.ID, t.ParentID)
					e.mu.Unlock()
					return fmt.Errorf("%w: %s", errDependencyInterrupted, dep.ID)
				}
				return fmt.Errorf("%w: dependency %q (%s) ended %s", errDependencyFailed, store.BoundText(dep.Title, 160), dep.ID, dep.Status)
			}
			if dep.Status != core.TaskCompleted {
				ready = false
			}
		}
		if ready {
			return nil
		}
		c.begin("dependency", "")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// waitChildren decides readiness under Engine.mu so RetryTask can attach a user
// continuation as a sibling without racing the Leader's resume: either the new
// child is visible here, or the parent is already marked childrenSettled.
func (e *Engine) waitChildren(ctx context.Context, parentID string) error {
	e.mu.Lock()
	changed, unwatch := e.watchTasksLocked(parentID)
	e.mu.Unlock()
	defer unwatch()
	for {
		children, err := e.store.ChildStates(ctx, parentID)
		if err != nil {
			return err
		}
		e.mu.Lock()
		// A buffered edge invalidates the entire read, including an empty result.
		select {
		case <-changed:
			e.mu.Unlock()
			continue
		default:
		}
		ready := e.childrenRemovedLocked(children)
		if ready {
			if j := e.jobs[parentID]; j != nil {
				j.childrenSettled = true
			}
		}
		e.mu.Unlock()
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
