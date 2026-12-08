package engine

import (
	"context"
	"errors"
	"fmt"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func (e *Engine) waitDependencies(ctx context.Context, t *core.Task) error {
	for {
		e.mu.Lock()
		changed := e.changed
		e.mu.Unlock()
		ready := true
		for _, id := range t.DependencyTaskIDs {
			dep, err := e.store.GetTask(ctx, id)
			if err != nil {
				return err
			}
			if dep == nil {
				return errors.New("dependency owner mismatch or missing")
			}
			ok, depErr := e.validTaskDependency(ctx, t, dep)
			if depErr != nil {
				return depErr
			}
			if !ok {
				return errors.New("dependency owner mismatch or missing")
			}
			if store.Terminal(dep.Status) && dep.Status != core.TaskCompleted {
				if dep.Control != nil && (dep.Control.UserInterrupted || dep.Control.BlockedBy != "") {
					if err := e.store.BlockTask(ctx, t.ID, dep.ID); err != nil {
						return err
					}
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
	for {
		e.mu.Lock()
		changed := e.changed
		ready, err := e.childrenSettledLocked(ctx, parentID)
		if ready && err == nil {
			if j := e.jobs[parentID]; j != nil {
				j.childrenSettled = true
			}
		}
		e.mu.Unlock()
		if err != nil {
			return err
		}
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
