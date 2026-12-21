package engine

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
)

// A host must explicitly provide a broker capable of separating PolicyRoot
// from Root. Never invoke the legacy PrepareRun for a managed workspace.
type ManagedRunSetup func(context.Context, *core.Task, *core.Project, *core.Employee, string, core.ExecutionTarget) (RunSetup, error)

func (e *Engine) ManagedExecutionAvailable() bool {
	return e.opts.Worktrees != nil && e.opts.PrepareManagedRun != nil && e.execution.recoveryErr == nil
}
func (e *Engine) Worktrees() *worktree.Manager { return e.opts.Worktrees }

func (e *Engine) verifyBinding(ctx context.Context, b core.ExecutionBinding) (*worktree.Info, error) {
	if e.opts.Worktrees == nil {
		return nil, store.ErrExecutionChanged
	}
	p, err := e.store.GetProject(ctx, b.ProjectID)
	if err != nil {
		return nil, err
	}
	if p == nil || core.IsDirectorylessProject(p) {
		return nil, store.ErrExecutionChanged
	}
	if remoteProject(p) {
		return nil, store.ErrIsolationRemote
	}
	revision, err := e.store.ProjectBindingRevision(ctx, b.ProjectID)
	if err != nil || revision != b.ProjectBindingRevision {
		return nil, store.ErrExecutionChanged
	}
	info, err := e.opts.Worktrees.Verify(ctx, b.ProjectID, p.RootPath, b.Scope)
	if err != nil {
		return nil, errors.Join(store.ErrExecutionChanged, err)
	}
	if info.RepositoryIdentity != b.RepositoryIdentity || info.RepositoryRoot != b.RepositoryRoot || info.CommonDir != b.CommonDir || info.CanonicalRoot != b.CanonicalRoot || info.WorktreeIdentity != b.WorktreeIdentity {
		return nil, store.ErrExecutionChanged
	}
	owner, scope, err := e.store.ManagedRoot(ctx, b.WorktreeIdentity)
	if err != nil || owner != b.ProjectID || scope != b.Scope {
		return nil, store.ErrExecutionChanged
	}
	return info, nil
}
func (e *Engine) ResolveViewTarget(ctx context.Context, project, conversation string, ref core.ExecutionRef) (*core.ExecutionTarget, error) {
	if e.execution.recoveryErr != nil {
		return nil, store.ErrExecutionChanged
	}
	if conversation == "" || ref.BindingID == "" {
		return nil, store.ErrExecutionSelection
	}
	x, err := e.store.ConversationExecution(ctx, project, conversation)
	if err != nil {
		return nil, err
	}
	if x.Ref.BindingID != ref.BindingID || x.Ref.Generation != ref.Generation || x.Ref.SelectionRevision != ref.SelectionRevision || x.Mode != "managed_worktree" {
		return nil, store.ErrExecutionSelection
	}
	b, err := e.store.ExecutionBinding(ctx, ref.BindingID)
	if err != nil {
		return nil, err
	}
	if b.ProjectID != project || b.ConversationID != conversation || b.Generation != ref.Generation || b.ProjectBindingRevision != x.Ref.ProjectBindingRevision {
		return nil, store.ErrExecutionChanged
	}
	switch b.State {
	case core.BindingReady, core.BindingRetained:
	case core.BindingLeased:
		if b.LeasePurpose != "execute" || b.LeaseOwner != e.execution.owner || b.LeaseExpiresAt == nil || !b.LeaseExpiresAt.After(time.Now()) {
			return nil, store.ErrExecutionLease
		}
	default:
		return nil, store.ErrExecutionBusy
	}
	if _, err = e.verifyBinding(ctx, b); err != nil {
		return nil, err
	}
	current, err := e.store.ConversationExecution(ctx, project, conversation)
	if err != nil || current != x {
		return nil, store.ErrExecutionSelection
	}
	live, err := e.store.ExecutionBinding(ctx, b.ID)
	if err != nil || live.Generation != b.Generation || live.ProjectID != b.ProjectID || live.ConversationID != b.ConversationID || live.WorktreeIdentity != b.WorktreeIdentity || live.CanonicalRoot != b.CanonicalRoot || live.RepositoryIdentity != b.RepositoryIdentity || live.RepositoryRoot != b.RepositoryRoot || live.CommonDir != b.CommonDir || live.ProjectBindingRevision != b.ProjectBindingRevision || live.LeaseEpoch != b.LeaseEpoch {
		return nil, store.ErrExecutionChanged
	}
	// Releasing this same execution epoch changes no file-view identity.
	// Run authorization still requires the live holder in CheckExecutionRun.
	released := b.State == core.BindingLeased && b.LeasePurpose == "execute" && live.State == core.BindingRetained && live.LeaseOwner == "" && live.LeasePurpose == "" && live.LeaseExpiresAt == nil && live.WorkspaceRev == b.WorkspaceRev+1
	if !released && (live.State != b.State || live.LeaseOwner != b.LeaseOwner || live.LeasePurpose != b.LeasePurpose) {
		return nil, store.ErrExecutionChanged
	}
	if live.State == core.BindingLeased && (live.LeaseExpiresAt == nil || !live.LeaseExpiresAt.After(time.Now())) {
		return nil, store.ErrExecutionLease
	}
	return &core.ExecutionTarget{Ref: x.Ref, ProjectID: project, ConversationID: conversation, Root: b.CanonicalRoot, PolicyRoot: b.RepositoryRoot, WorktreeIdentity: b.WorktreeIdentity, LeaseEpoch: b.LeaseEpoch}, nil
}
func (e *Engine) ResolveTaskTarget(ctx context.Context, id string) (*core.ExecutionTarget, error) {
	ref, err := e.store.TaskExecution(ctx, id)
	if err != nil || ref.BindingID == "" {
		return nil, err
	}
	t, err := e.store.GetTask(ctx, id)
	if err != nil || t == nil {
		return nil, store.ErrExecutionTask
	}
	target, err := e.ResolveViewTarget(ctx, t.ProjectID, t.ConversationID, ref)
	if err != nil || target.Ref != ref {
		return nil, errors.Join(store.ErrExecutionTask, err)
	}
	return target, nil
}
func (e *Engine) ResolveRunTarget(ctx context.Context, id string) (*core.ExecutionTarget, error) {
	holder, err := e.store.RunExecution(ctx, id)
	if err != nil || holder.BindingID == "" {
		return nil, err
	}
	if holder.Released {
		return nil, store.ErrExecutionLease
	}
	target, err := e.ResolveTaskTarget(ctx, holder.TaskID)
	if err != nil || target == nil || target.Ref.BindingID != holder.BindingID || target.Ref.Generation != holder.Generation || target.LeaseEpoch != holder.LeaseEpoch {
		return nil, store.ErrExecutionLease
	}
	if err = e.store.CheckExecutionRun(ctx, holder, e.execution.owner); err != nil {
		return nil, err
	}
	return target, nil
}
func (e *Engine) ValidateTarget(ctx context.Context, target core.ExecutionTarget) error {
	next, err := e.ResolveViewTarget(ctx, target.ProjectID, target.ConversationID, target.Ref)
	if err != nil {
		return err
	}
	if *next != target {
		return store.ErrExecutionChanged
	}
	return nil
}

// Historical review only uses this returned repository as an object database.
func (e *Engine) ReviewRoot(ctx context.Context, t core.Task) (root string, historical bool, err error) {
	ref, err := e.store.TaskExecution(ctx, t.ID)
	if err != nil || ref.BindingID == "" {
		return "", false, err
	}
	if target, err := e.ResolveTaskTarget(ctx, t.ID); err == nil && target != nil {
		return target.Root, false, nil
	}
	b, err := e.store.ExecutionBinding(ctx, ref.BindingID)
	if err != nil || b.Generation != ref.Generation || b.ProjectID != t.ProjectID || b.ConversationID != t.ConversationID || !store.Terminal(t.Status) {
		return "", true, store.ErrExecutionChanged
	}
	p, err := e.store.GetProject(ctx, t.ProjectID)
	if err != nil || p == nil || remoteProject(p) {
		return "", true, store.ErrExecutionChanged
	}
	root, err = filepath.EvalSymlinks(p.RootPath)
	if err != nil || root != b.RepositoryRoot {
		return "", true, store.ErrExecutionChanged
	}
	main, _, err := gitref.InspectCheckout(ctx, root)
	if err != nil || main.Identity != b.RepositoryIdentity || main.CommonDir != b.CommonDir {
		return "", true, store.ErrExecutionChanged
	}
	return root, true, nil
}

type executionTargetKey struct{}

func PreparedExecution(ctx context.Context) (core.ExecutionTarget, bool) {
	if ctx == nil {
		return core.ExecutionTarget{}, false
	}
	target, ok := ctx.Value(executionTargetKey{}).(core.ExecutionTarget)
	return target, ok
}

// Switching CWD must also refresh the prompt. Session IDs and fork history
// remain conversation-scoped; only local Pi consumes this information.
func (e *Engine) piWorkspaceChange(ctx context.Context, t *core.Task, plan *sessionPlan, target *core.ExecutionTarget, root string) (string, error) {
	if plan.kind != sessionNewTurn || t.ConversationID == "" || plan.marker.TaskID == "" {
		return "", nil
	}
	var current core.ExecutionRef
	if target != nil {
		current = target.Ref
	}
	prior, err := e.store.TaskExecution(ctx, plan.marker.TaskID)
	if err != nil && target != nil {
		return "", err
	}
	if prior == current {
		return "", nil
	}
	plan.marker.RulesSHA = ""
	return "\n\nWorkspace changed. Use only the current working directory for this turn; recheck files and do not reuse previous paths or verification. Current directory: " + root, nil
}
