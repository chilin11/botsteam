package engine

import (
	"context"

	"botsteam/internal/core"
)

// skipIdleReview settles a review gate without starting a model when no upstream
// task produced observable changes. This saves a full reviewer run (zero tokens).
func (e *Engine) skipIdleReview(ctx context.Context, t *core.Task) (bool, error) {
	deps := make([]*core.Task, 0, len(t.DependencyTaskIDs))
	for _, id := range t.DependencyTaskIDs {
		dep, err := e.store.GetTask(ctx, id)
		if err != nil {
			return false, err
		}
		if dep == nil {
			return false, nil
		}
		deps = append(deps, dep)
	}
	if len(deps) == 0 || reviewHasWork(deps) {
		return false, nil
	}
	cleanup, cancel := e.cleanupContext()
	defer cancel()
	summary := reviewSkippedPrefix + " No upstream write/edit or shell activity was observed, so there was nothing to review; the reviewer model was not started."
	h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", summary, "", nil, "Engine skipped the review gate: no observed upstream changes.", "", 1)
	return true, e.store.FinalizeTask(cleanup, t.ID, "", core.TaskCompleted, core.RunSettled, summary, "", h)
}
