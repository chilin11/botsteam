package engine

import (
	"context"

	"botsteam/internal/core"
)

// UnattendedTask reports whether the task belongs to Loop-owned work that runs
// without the user watching: a Loop iteration, a bounded Loop task, or any member
// under them. Lookup failures count as unattended, which only adds approvals.
func (e *Engine) UnattendedTask(ctx context.Context, task *core.Task) bool {
	if e == nil || e.store == nil || task == nil {
		return false
	}
	t := task
	for depth := 0; ; depth++ {
		if t.Loop != nil {
			return true
		}
		if t.ParentID == "" || depth >= 32 {
			break
		}
		parent, err := e.store.GetTask(ctx, t.ParentID)
		if err != nil || parent == nil {
			return true
		}
		t = parent
	}
	if t.ConversationID == "" {
		return false
	}
	job, err := e.store.LoopJobForConversation(ctx, t.ConversationID)
	return err != nil || job != nil
}
