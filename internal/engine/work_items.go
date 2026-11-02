package engine

import (
	"context"
	"encoding/json"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// memberWorkItem follows only the existing explicit user-continuation contract.
// Ordinary messages, reassignment, workspace changes and broken/cyclic chains
// never join histories merely because they happen in the same conversation.
func (e *Engine) memberWorkItem(ctx context.Context, task *core.Task) string {
	fallback := task.ParentID
	if e.store == nil || fallback == "" {
		return fallback
	}
	parent, err := e.store.GetTask(ctx, fallback)
	if err != nil || parent == nil || parent.ParentID != "" || parent.Mode != core.ModeLeader || parent.ProjectID != task.ProjectID || parent.ConversationID != task.ConversationID {
		return fallback
	}
	workspace, err := e.store.TaskWorkspace(ctx, parent.ID)
	if err != nil {
		return fallback
	}
	current := parent
	seen := map[string]bool{current.ID: true}
	for hops := 0; hops <= 8; hops++ {
		control, err := e.store.TaskControl(ctx, current.ID)
		if err != nil || control == nil {
			return fallback
		}
		if control.RetryOf == "" {
			return current.ID
		}
		if hops == 8 || seen[control.RetryOf] {
			return fallback
		}
		previous, err := e.store.GetTask(ctx, control.RetryOf)
		if err != nil || previous == nil || !store.Terminal(previous.Status) || previous.ParentID != "" || previous.Kind != "" || previous.Mode != parent.Mode || previous.ProjectID != parent.ProjectID || previous.ConversationID != parent.ConversationID || previous.Channel != parent.Channel || previous.AssignedEmployeeID != parent.AssignedEmployeeID {
			return fallback
		}
		previousWorkspace, err := e.store.TaskWorkspace(ctx, previous.ID)
		if err != nil || !sameWorkItemWorkspace(workspace, previousWorkspace) {
			return fallback
		}
		// RetryTask writes both sides atomically. A naked/malformed retry_of is
		// not sufficient authority to share a member's history.
		previousControl, err := e.store.TaskControl(ctx, previous.ID)
		if err != nil || previousControl == nil || previousControl.ReplacementID != current.ID {
			return fallback
		}
		seen[previous.ID] = true
		current = previous
	}
	return fallback // do not guess the root of an overlong chain
}

func sameWorkItemWorkspace(a, b *core.WorkspaceRef) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Kind == b.Kind && a.AuthorityID == b.AuthorityID && a.OS == b.OS && a.PathFlavor == b.PathFlavor && a.CanonicalRoot == b.CanonicalRoot && a.RootIdentity == b.RootIdentity
}

func (p sessionPlan) mode() string {
	switch p.kind {
	case sessionFresh:
		return "fresh"
	case sessionNewTurn:
		return "resume"
	case sessionDelegated:
		return "delegation"
	default:
		return "none"
	}
}

// This diagnostic never claims a provider cache hit and does not feed accounting.
func (e *Engine) emitSessionContext(ctx context.Context, taskID, runID string, plan sessionPlan, baseline string, promptBytes int) {
	payload := struct {
		Mode        string `json:"mode"`
		Reason      string `json:"reason"`
		WorkItemID  string `json:"work_item_id"`
		Baseline    string `json:"baseline"`
		Remote      bool   `json:"remote"`
		PromptBytes int    `json:"prompt_bytes"`
	}{plan.mode(), plan.reason, plan.workItemID, baseline, plan.remote, promptBytes}
	if raw, err := json.Marshal(payload); err == nil {
		_ = e.emit(ctx, taskID, runID, "session_context", string(raw))
	}
}
