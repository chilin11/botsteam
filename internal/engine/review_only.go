package engine

import (
	"context"
	"errors"

	"botsteam/internal/core"
)

func checkReviewMember(t *core.Task, emp *core.Employee) error {
	if t.Kind == core.TaskKindReview && (emp == nil || !emp.IsEnabled() || !hasReviewCapability(emp)) {
		return errors.New("review gate requires an enabled reviewer with review capability")
	}
	return nil
}

func (e *Engine) checkAttemptRuntime(ctx context.Context, t *core.Task, emp *core.Employee, remote bool) error {
	if !emp.IsACPEmployee() {
		return nil
	}
	if remote && len(t.Attachments) != 0 {
		return core.ErrSSHACPAttachments
	}
	return e.acpRunAllowed(ctx, t, emp, remote)
}

// A gate may wait for a slot long after dependency resolution. Only its
// selected model (including fallback settings) survives that wait unchanged.
func (e *Engine) refreshReviewMember(ctx context.Context, t *core.Task, frozen *core.Employee, remote bool) (*core.Employee, error) {
	if t.Kind != core.TaskKindReview {
		return frozen, nil
	}
	live, err := e.store.GetEmployee(ctx, t.AssignedEmployeeID)
	if err != nil {
		return nil, err
	}
	if err := checkReviewMember(t, live); err != nil {
		return nil, err
	}
	live.ProviderID, live.ModelID = frozen.ProviderID, frozen.ModelID
	live.ThinkingLevel, live.FastMode = frozen.ThinkingLevel, frozen.FastMode
	return live, e.checkAttemptRuntime(ctx, t, live, remote)
}

func scopedReviewBrief(scope string) string {
	switch scope {
	case "content":
		return reviewGateBrief + "\n- Review the requested content itself even if there are no file changes. An empty diff does not answer the request."
	case "changes":
		return reviewGateBrief + "\n- Review the delivered changes. Use turn-wide differences only as context; verify attribution and scope."
	default:
		return reviewGateBrief
	}
}
