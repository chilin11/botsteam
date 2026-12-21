package engine

import (
	"context"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/store"
)

// captureTurnSnapshot captures a best-effort read-only hidden Git Ref snapshot
// for local root turns so Turn Diff covers shell commands and ACP edits too.
func captureTurnSnapshot(db *store.Store, p *core.Project, t *core.Task, root, stage string) {
	if p == nil || t == nil || t.ParentID != "" || root == "" || remoteProject(p) || core.IsDirectorylessProject(p) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	captureBoundary(ctx, db, t, root, stage)
}

// startTurnSnapshot starts a local root turn snapshot asynchronously so the
// pre-turn Git tree capture overlaps with runtime startup and ACP handshake.
// Call wait before writing task attachments or sending a prompt to the agent,
// and defer stop so early errors or cancellations never leak the goroutine.
func startTurnSnapshot(ctx context.Context, db *store.Store, p *core.Project, t *core.Task, root, stage string) (wait func(), stop func()) {
	if p == nil || t == nil || t.ParentID != "" || root == "" || remoteProject(p) || core.IsDirectorylessProject(p) {
		return func() {}, func() {}
	}
	snapCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		captureBoundary(snapCtx, db, t, root, stage)
	}()
	return sync.OnceFunc(func() { <-done }), sync.OnceFunc(func() { cancel(); <-done })
}

func captureBoundary(ctx context.Context, db *store.Store, t *core.Task, root, stage string) error {
	tree, err := gitref.CaptureTurnRef(ctx, root, t.ID, stage)
	if err != nil || db == nil {
		return err
	}
	b := store.TurnBoundary{Tree: tree}
	if st, err := gitref.InspectRestore(ctx, root); err == nil {
		if rev, err := db.ProjectBindingRevision(ctx, t.ProjectID); err == nil {
			b.Identity, b.Head, b.Index, b.Binding = st.Identity, st.Head, st.Index, rev
		}
	}
	return db.SaveTurnBoundary(ctx, t.ID, stage, b)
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
	out.IsGit, out.IsWorktree = gitref.WorktreeStatus(ctx, p.RootPath)
	tasks, err := e.store.WorkspaceActivity(ctx, projectID)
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
			active[t.TaskID] = true
		}
		if t.HasChangedFiles {
			scope := t.ConversationID
			if scope == "" {
				scope = t.TaskID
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

// TaskRestoreBinding validates the producing task, not just whichever workspace
// happens to be selected now. A restarted restore may only be inspected.
func (e *Engine) TaskRestoreBinding(ctx context.Context, t *core.Task, lease *core.ExecutionBinding, reconcile bool) (*core.ExecutionBinding, error) {
	ref, err := e.store.TaskExecution(ctx, t.ID)
	if err != nil || ref.BindingID == "" {
		return nil, err
	}
	current, err := e.store.ConversationExecution(ctx, t.ProjectID, t.ConversationID)
	if err != nil || current.Ref != ref || current.Mode != "managed_worktree" {
		return nil, store.ErrExecutionTask
	}
	b, err := e.store.ExecutionBinding(ctx, ref.BindingID)
	if err != nil || b.ProjectID != t.ProjectID || b.ConversationID != t.ConversationID || b.Generation != ref.Generation || b.ProjectBindingRevision != ref.ProjectBindingRevision {
		return nil, store.ErrExecutionChanged
	}
	switch b.State {
	case core.BindingReady, core.BindingRetained:
		if lease != nil {
			return nil, store.ErrExecutionLease
		}
	case core.BindingLeased:
		if lease == nil || lease.ID != b.ID || lease.LeasePurpose != "restore" || e.store.ValidateExecutionLease(ctx, *lease) != nil {
			return nil, store.ErrExecutionLease
		}
	case core.BindingQuarantined:
		if !reconcile || b.LeasePurpose != "restore" {
			return nil, store.ErrExecutionChanged
		}
	default:
		return nil, store.ErrExecutionChanged
	}
	if busy, err := e.store.ExecutionBusy(ctx, b.ID); err != nil || busy || e.opts.PreviewActive != nil && e.opts.PreviewActive(b.ID, b.Generation) {
		return nil, store.ErrExecutionBusy
	}
	if _, err = e.verifyBinding(ctx, b); err != nil {
		return nil, err
	}
	return &b, nil
}
func (e *Engine) CheckBoundRestoreSafety(ctx context.Context, b core.ExecutionBinding) (*WorkspaceSafety, error) {
	busy, err := e.store.ExecutionBusy(ctx, b.ID)
	if err != nil {
		return nil, err
	}
	git, linked := gitref.WorktreeStatus(ctx, b.CanonicalRoot)
	return &WorkspaceSafety{ProjectID: b.ProjectID, IsGit: git, IsWorktree: linked, SafeToRollback: git && linked && !busy}, nil
}
