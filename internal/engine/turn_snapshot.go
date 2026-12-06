package engine

import (
	"context"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
)

// captureTurnSnapshot captures a best-effort read-only hidden Git Ref snapshot
// for local root turns so Turn Diff covers shell commands and ACP edits too.
func captureTurnSnapshot(p *core.Project, t *core.Task, root, stage string) {
	if p == nil || t == nil || t.ParentID != "" || root == "" || remoteProject(p) || core.IsDirectorylessProject(p) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = gitref.CaptureTurnRef(ctx, root, t.ID, stage)
}

// startTurnSnapshot starts a local root turn snapshot asynchronously so the
// pre-turn Git tree capture overlaps with runtime startup and ACP handshake.
// Call wait before writing task attachments or sending a prompt to the agent,
// and defer stop so early errors or cancellations never leak the goroutine.
func startTurnSnapshot(ctx context.Context, p *core.Project, t *core.Task, root, stage string) (wait func(), stop func()) {
	if p == nil || t == nil || t.ParentID != "" || root == "" || remoteProject(p) || core.IsDirectorylessProject(p) {
		return func() {}, func() {}
	}
	snapCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		_, _ = gitref.CaptureTurnRef(snapCtx, root, t.ID, stage)
	}()
	return sync.OnceFunc(func() { <-done }), sync.OnceFunc(func() { cancel(); <-done })
}

// WorkspaceSafety reports whether destructive rollback/restore is safe on projectID.
// Shared working directories with other active or writing sessions are strictly blocked.
type WorkspaceSafety struct {
	ProjectID      string `json:"project_id"`
	IsGit          bool   `json:"is_git"`
	IsWorktree     bool   `json:"is_worktree"`
	SafeToRollback bool   `json:"safe_to_rollback"`
	Reason         string `json:"reason"`
	ActiveSessions int    `json:"active_sessions"`
	SharedWriters  int    `json:"shared_writers"`
}

func (e *Engine) CheckWorkspaceSafety(ctx context.Context, projectID, conversationID string) (*WorkspaceSafety, error) {
	p, err := e.store.GetProject(ctx, projectID)
	if err != nil || p == nil {
		return nil, ErrContextUnavailable
	}
	out := &WorkspaceSafety{ProjectID: projectID}
	if remoteProject(p) || core.IsDirectorylessProject(p) {
		out.Reason = "unsupported_workspace"
		return out, nil
	}
	out.IsGit = gitref.IsGitWorkTree(ctx, p.RootPath)
	out.IsWorktree = gitref.IsLinkedWorktree(ctx, p.RootPath)
	tasks, err := e.store.ListTasksByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	otherWriters := map[string]bool{}
	active := map[string]bool{}
	e.mu.Lock()
	for id, j := range e.jobs {
		if j.projectID == projectID {
			active[id] = true
		}
	}
	e.mu.Unlock()
	for _, t := range tasks {
		if t.ConversationID == conversationID && conversationID != "" {
			continue
		}
		if t.Status == core.TaskRunning || t.Status == core.TaskPending {
			active[t.ID] = true
		}
		if t.Handoff != nil && len(t.Handoff.ChangedFiles) > 0 {
			scope := t.ConversationID
			if scope == "" {
				scope = t.ID
			}
			otherWriters[scope] = true
		}
	}
	out.ActiveSessions = len(active)
	out.SharedWriters = len(otherWriters)
	switch {
	case !out.IsGit:
		out.Reason = "not_git_repository"
	case out.ActiveSessions > 0:
		out.Reason = "active_sessions_running"
	case !out.IsWorktree && out.SharedWriters > 0:
		out.Reason = "shared_directory_has_other_writers"
	case !out.IsWorktree:
		out.Reason = "shared_workspace_read_only_turn_diff"
	default:
		out.SafeToRollback = true
		out.Reason = "isolated_worktree"
	}
	return out, nil
}
