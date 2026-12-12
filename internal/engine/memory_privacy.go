package engine

import (
	"context"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// An off epoch can reuse its own native session, but never adopt an older
// JSONL, ACP session or another Bot's unclassified history. Do not delete it.
func (e *Engine) privateMemoryEpoch(ctx context.Context, project string) int64 {
	if e.store == nil {
		return 0
	}
	policy, err := e.store.ProjectMemoryPolicy(ctx, project)
	if err != nil {
		return -1
	}
	if policy.CrossProject == store.MemoryOff {
		return policy.Revision
	}
	return 0
}

func (e *Engine) checkCompactionPrivacy(ctx context.Context, project string, markerEpoch int64) error {
	epoch := e.privateMemoryEpoch(ctx, project)
	if epoch < 0 || (epoch > 0 && markerEpoch != epoch) {
		return ErrContextUnavailable
	}
	return nil
}

func isolateMemoryHistory(plan sessionPlan, epoch int64) sessionPlan {
	if epoch == 0 {
		return plan
	}
	plan.privateEpoch = epoch
	if epoch < 0 || plan.marker.PrivateEpoch != epoch {
		plan.id, plan.file, plan.kind, plan.marker = core.NewID("bt"), "", sessionFresh, sessionMarker{}
		plan.reason = "memory_policy"
	}
	return plan
}
