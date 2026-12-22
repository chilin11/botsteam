package engine

import (
	"context"

	"botsteam/internal/core"
)

// UnattendedTask reports whether the task belongs to Loop-owned work that runs
// without the user watching: a Loop iteration, a bounded Loop task, or any member
// under them. Lookup failures count as unattended: callers use it to refuse work.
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

// AutoApproveTask reports whether the task runs without any confirmation: Persist
// or Loop work, or any member under it. Lookup failures never grant that.
func (e *Engine) AutoApproveTask(ctx context.Context, task *core.Task) bool {
	if e == nil || e.store == nil || task == nil {
		return false
	}
	t := task
	for depth := 0; ; depth++ {
		if t.Persist || t.Loop != nil {
			return true
		}
		if t.ParentID == "" {
			break
		}
		parent, err := e.store.GetTask(ctx, t.ParentID)
		if err != nil || parent == nil || depth >= 32 {
			return false
		}
		t = parent
	}
	if t.ConversationID == "" {
		return false
	}
	job, err := e.store.LoopJobForConversation(ctx, t.ConversationID)
	return err == nil && job != nil
}

// autoRunPrompt is task-message data appended to Loop and Persist instructions.
const autoRunPrompt = "\n\nThis work runs automatically: tool permissions are already approved and nobody answers questions. Do not ask for confirmation or wait for a decision; choose the sensible option within the goal and state the assumption in your report."

// autoAnswer replaces a user's reply so an automatic run never waits.
const autoAnswer = "[Automatic reply, not from the user] This run is automatic and nobody is available to answer. Choose the sensible option within the goal yourself, continue, and state the assumption in your report."
