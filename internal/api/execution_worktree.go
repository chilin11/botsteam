package api

import (
	"botsteam/internal/core"
	"botsteam/internal/process"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"time"
)

var errOwnedWorkspace = errors.New("workspace_owned_by_conversation")

func (s *Server) checkProjectWorkspace(ctx context.Context, root string) error {
	bindings, err := s.store.LiveExecutionBindings(ctx)
	if err != nil {
		return err
	}
	for _, b := range bindings {
		if b.ConversationID == "" {
			continue
		}
		if sameProjectDirectory(root, b.CanonicalRoot) {
			return errOwnedWorkspace
		}
		rel, err := filepath.Rel(b.CanonicalRoot, root)
		if err == nil && filepath.IsLocal(rel) {
			return errOwnedWorkspace
		}
	}
	return nil
}
func (s *Server) legacyScope(ctx context.Context, project, repo, scope string) (*worktree.Info, error) {
	b, err := s.store.ExecutionScope(ctx, project, scope)
	if err == nil && b.ConversationID != "" {
		return nil, errOwnedWorkspace
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	info, err := s.worktreeManager().Verify(ctx, project, repo, scope)
	if err != nil {
		return nil, err
	}
	owner, k, err := s.store.ManagedRoot(ctx, info.WorktreeIdentity)
	if err != nil || owner != project || k != scope {
		return nil, store.ErrExecutionChanged
	}
	if b.ID != "" && (b.State != core.BindingReady && b.State != core.BindingRetained || info.WorktreeIdentity != b.WorktreeIdentity || info.RepositoryIdentity != b.RepositoryIdentity || info.CanonicalRoot != b.CanonicalRoot) {
		return nil, store.ErrExecutionChanged
	}
	return info, nil
}
func (s *Server) guardLegacyWorktree(w http.ResponseWriter, r *http.Request, project, repo, scope string) bool {
	ctx := r.Context()
	info, err := s.legacyScope(ctx, project, repo, scope)
	if err != nil {
		writeError(w, 409, err.Error())
		return false
	}
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		writeError(w, 409, store.ErrExecutionBusy.Error())
		return false
	}
	for _, p := range projects {
		if p.RootPath != "" && sameProjectDirectory(p.RootPath, info.CanonicalRoot) {
			writeError(w, 409, store.ErrExecutionBusy.Error())
			return false
		}
	}
	tasks, err := s.store.ListActiveTasksByProject(ctx, project)
	if err != nil || len(tasks) != 0 {
		writeError(w, 409, store.ErrExecutionBusy.Error())
		return false
	}
	if pending, err := s.store.PendingRestore(ctx, project); err != nil || pending != "" {
		writeError(w, 409, "restore_in_progress")
		return false
	}
	if jobs, err := s.store.HasActiveCommandJobs(ctx, project); err != nil || jobs {
		writeError(w, 409, "active_command_jobs")
		return false
	}
	ops, err := s.store.PendingExecutionOperations(ctx)
	if err != nil {
		writeError(w, 409, store.ErrExecutionBusy.Error())
		return false
	}
	for _, op := range ops {
		if op.ProjectID == project {
			writeError(w, 409, store.ErrExecutionBusy.Error())
			return false
		}
	}
	return true
}
func (s *Server) ensureLegacy(ctx context.Context, project, repo, scope string) (*worktree.Info, error) {
	if b, err := s.store.ExecutionScope(ctx, project, scope); err == nil && b.ConversationID != "" {
		return nil, errOwnedWorkspace
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	m := s.worktreeManager()
	plan, err := m.PlanCreate(ctx, project, repo, scope)
	if errors.Is(err, worktree.ErrExists) {
		if _, err = s.legacyScope(ctx, project, repo, scope); err != nil {
			return nil, err
		}
		return m.Ensure(ctx, project, repo, scope)
	}
	if err != nil {
		return nil, err
	}
	rev, err := s.store.ProjectBindingRevision(ctx, project)
	if err != nil {
		return nil, err
	}
	b, err := s.store.CreateExecutionBinding(ctx, core.ExecutionBinding{ID: core.NewID("wb"), ProjectID: project, Scope: scope, Kind: core.BindingManaged, Generation: 1, ProjectBindingRevision: rev, RepositoryIdentity: plan.RepositoryIdentity, RepositoryRoot: plan.RepositoryRoot, CommonDir: plan.CommonDir, CanonicalRoot: plan.CanonicalRoot, BaseCommit: plan.BaseCommit, BaseTree: plan.BaseTree, BaseBranch: plan.BaseBranch})
	if err != nil {
		return nil, err
	}
	info, err := m.EnsureWithOptions(ctx, project, repo, scope, worktree.Options{CreateOnly: true, BaseCommit: b.BaseCommit, RepositoryIdentity: b.RepositoryIdentity})
	if err == nil {
		err = s.store.ReadyExecutionBinding(ctx, b, info.WorktreeIdentity, info.HeadSHA)
	}
	if err != nil {
		return nil, errors.Join(err, s.store.TransitionExecutionBinding(context.WithoutCancel(ctx), b, core.BindingQuarantined, "checkout_unconfirmed"))
	}
	return info, nil
}
func (s *Server) legacyRemove(ctx context.Context, project, repo, scope string) error {
	b, err := s.store.ExecutionScope(ctx, project, scope)
	if errors.Is(err, sql.ErrNoRows) {
		return s.worktreeManager().Remove(ctx, project, repo, scope)
	}
	if err != nil {
		return err
	}
	if b.ConversationID != "" {
		return errOwnedWorkspace
	}
	if b.State == core.BindingReady {
		if err = s.store.TransitionExecutionBinding(ctx, b, core.BindingRetained, ""); err != nil {
			return err
		}
		b.Revision++
		b.State = core.BindingRetained
	}
	if err = s.store.TransitionExecutionBinding(ctx, b, core.BindingRemoving, ""); err != nil {
		return err
	}
	b.Revision++
	b.State = core.BindingRemoving
	if err = s.worktreeManager().Remove(ctx, project, repo, scope); err != nil {
		cleanup := context.WithoutCancel(ctx)
		if mark := s.store.TransitionExecutionBinding(cleanup, b, core.BindingQuarantined, "removal_unconfirmed"); mark != nil {
			return errors.Join(err, mark)
		}
		return err
	}
	return s.store.TransitionExecutionBinding(ctx, b, core.BindingRemoved, "")
}

func (s *Server) legacySetup(ctx context.Context, project, repo, scope string) (string, error) {
	m := s.worktreeManager()
	b, err := s.store.ExecutionScope(ctx, project, scope)
	if errors.Is(err, sql.ErrNoRows) {
		return m.RunApprovedSetup(ctx, project, repo, scope)
	}
	if err != nil {
		return "", err
	}
	if b.ConversationID != "" {
		return "", errOwnedWorkspace
	}
	_, digest, approved := m.InspectScripts(project, repo)
	if !approved || digest == "" {
		return "", errors.New("script_approval_required")
	}
	b, err = s.store.AcquireExecutionLease(ctx, b, core.NewID("setup"), "setup", 3*time.Minute)
	if err != nil {
		return "", err
	}
	op, fresh, err := s.store.BeginExecutionOperation(ctx, b, store.ExecutionOperation{ID: core.NewID("wop"), RequestID: core.NewID("setup"), State: "preparing", Action: "setup", RequestDigest: digest, ManifestJSON: `{"script_sha":"` + digest + `"}`})
	if err != nil || !fresh {
		return "", errors.Join(store.ErrExecutionBusy, err, s.store.TransitionExecutionBinding(context.WithoutCancel(ctx), b, core.BindingQuarantined, "operation_status_unknown"))
	}
	if err = s.store.AdvanceExecutionOperation(ctx, b, op, "applying", "", ""); err != nil {
		return "", err
	}
	op.State = "applying"
	output, runErr := m.RunApprovedSetup(ctx, project, repo, scope)
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, verifyErr := m.Verify(cleanup, project, repo, scope)
	if errors.Is(runErr, process.ErrCleanupUnknown) || verifyErr != nil || info.WorktreeIdentity != b.WorktreeIdentity || info.RepositoryIdentity != b.RepositoryIdentity {
		return "", errors.Join(store.ErrExecutionChanged, runErr, verifyErr, s.store.AdvanceExecutionOperation(cleanup, b, op, "needs_reconciliation", "", "operation_status_unknown"), s.store.TransitionExecutionBinding(cleanup, b, core.BindingQuarantined, "operation_status_unknown"))
	}
	result, code := `{"success":true}`, ""
	if runErr != nil {
		result, code = `{"success":false}`, "setup_failed"
	}
	if err = s.store.AdvanceExecutionOperation(cleanup, b, op, "committed", result, code); err != nil {
		return "", errors.Join(runErr, err)
	}
	return output, errors.Join(runErr, s.store.ReleaseExecutionLease(cleanup, b, info.HeadSHA))
}
