package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	ErrExecutionChanged   = errors.New("workspace_binding_changed")
	ErrExecutionLease     = errors.New("stale_lease")
	ErrExecutionSelection = errors.New("stale_selection")
	ErrExecutionTask      = errors.New("task_workspace_changed")
	ErrExecutionBusy      = errors.New("workspace_busy")
	executionScope        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	executionOID          = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

const bindingColumns = `id,project_id,coalesce(conversation_id,''),scope,kind,generation,project_binding_revision,repository_identity,repository_root,common_dir,canonical_root,worktree_identity,base_commit,base_tree,base_branch,observed_head,workspace_rev,state,lease_owner,lease_purpose,lease_epoch,lease_expires_at,revision,last_error_code,created_at,updated_at,removed_at`
const bindingCAS = `id=? AND generation=? AND revision=? AND lease_epoch=? AND lease_owner=?`
const projectCurrent = `project_binding_revision=coalesce((SELECT binding_revision FROM project_permissions WHERE project_id=execution_bindings.project_id),0)`
const noActiveRuns = `NOT EXISTS(SELECT 1 FROM run_execution r WHERE r.binding_id=execution_bindings.id AND r.released_at IS NULL)`
const noActiveOperations = `NOT EXISTS(SELECT 1 FROM execution_operations o WHERE o.binding_id=execution_bindings.id AND o.state IN ('preparing','applying','needs_reconciliation'))`

func validExecutionOID(v string) bool {
	return executionOID.MatchString(v) && strings.Trim(v, "0") != ""
}
func executionOne(res sql.Result, err, conflict error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return conflict
	}
	return nil
}
func scanExecution(row scanner) (core.ExecutionBinding, error) {
	var b core.ExecutionBinding
	var created, updated int64
	var expires, removed sql.NullInt64
	err := row.Scan(&b.ID, &b.ProjectID, &b.ConversationID, &b.Scope, &b.Kind, &b.Generation, &b.ProjectBindingRevision, &b.RepositoryIdentity, &b.RepositoryRoot, &b.CommonDir, &b.CanonicalRoot, &b.WorktreeIdentity, &b.BaseCommit, &b.BaseTree, &b.BaseBranch, &b.ObservedHead, &b.WorkspaceRev, &b.State, &b.LeaseOwner, &b.LeasePurpose, &b.LeaseEpoch, &expires, &b.Revision, &b.LastErrorCode, &created, &updated, &removed)
	if err != nil {
		return b, err
	}
	b.CreatedAt = time.UnixMilli(created).UTC()
	b.UpdatedAt = time.UnixMilli(updated).UTC()
	if expires.Valid {
		at := time.UnixMilli(expires.Int64).UTC()
		b.LeaseExpiresAt = &at
	}
	if removed.Valid {
		at := time.UnixMilli(removed.Int64).UTC()
		b.RemovedAt = &at
	}
	return b, nil
}
func (s *Store) ExecutionBinding(ctx context.Context, id string) (core.ExecutionBinding, error) {
	return scanExecution(s.db.QueryRowContext(ctx, `SELECT `+bindingColumns+` FROM execution_bindings WHERE id=?`, id))
}
func (s *Store) LiveExecutionBindings(ctx context.Context) ([]core.ExecutionBinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+bindingColumns+` FROM execution_bindings WHERE state<>'removed' ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []core.ExecutionBinding
	for rows.Next() {
		b, err := scanExecution(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, b)
	}
	return result, rows.Err()
}
func (s *Store) CreateExecutionBinding(ctx context.Context, b core.ExecutionBinding) (core.ExecutionBinding, error) {
	return createExecutionBinding(ctx, s.db, b)
}
func createExecutionBinding(ctx context.Context, db rowQuerier, b core.ExecutionBinding) (core.ExecutionBinding, error) {
	parent := filepath.Dir(b.CanonicalRoot)
	if b.ID == "" || !executionScope.MatchString(b.Scope) || !executionScope.MatchString(b.ProjectID) || b.Kind != core.BindingManaged || b.RepositoryIdentity == "" ||
		!validExecutionOID(b.BaseCommit) || !validExecutionOID(b.BaseTree) || !filepath.IsAbs(b.RepositoryRoot) || !filepath.IsAbs(b.CommonDir) ||
		!filepath.IsAbs(b.CanonicalRoot) || filepath.Clean(b.CanonicalRoot) != b.CanonicalRoot || filepath.Base(b.CanonicalRoot) != b.Scope ||
		filepath.Base(parent) != b.ProjectID || filepath.Base(filepath.Dir(parent)) != "worktrees" || b.RepositoryRoot == b.CanonicalRoot {
		return core.ExecutionBinding{}, ErrExecutionChanged
	}
	var registeredRoot string
	if err := db.QueryRowContext(ctx, `SELECT root_path FROM projects WHERE id=?`, b.ProjectID).Scan(&registeredRoot); err != nil {
		return core.ExecutionBinding{}, err
	}
	real, err := filepath.EvalSymlinks(registeredRoot)
	if err != nil || real != b.RepositoryRoot {
		return core.ExecutionBinding{}, ErrExecutionChanged
	}
	now := time.Now().UnixMilli()
	row := db.QueryRowContext(ctx, `INSERT INTO execution_bindings(id,project_id,conversation_id,scope,kind,generation,project_binding_revision,repository_identity,repository_root,common_dir,canonical_root,base_commit,base_tree,base_branch,state,created_at,updated_at)
 SELECT ?,?,nullif(?,''),?,?,?,?,?,?,?,?,?,?,?,'preparing',?,? FROM projects p WHERE p.id=? AND p.root_path=? AND p.workspace_json='' AND coalesce((SELECT binding_revision FROM project_permissions WHERE project_id=p.id),0)=?
 AND (?='' OR EXISTS(SELECT 1 FROM conversations c WHERE c.project_id=p.id AND c.id=? AND NOT EXISTS(SELECT 1 FROM tasks WHERE conversation_id=c.id AND status IN ('pending','running'))))
 AND (?='' OR ?>coalesce((SELECT max(generation) FROM execution_bindings WHERE project_id=p.id AND conversation_id=?),0))
 AND NOT EXISTS(SELECT 1 FROM managed_restore_roots WHERE owner=p.id AND scope=?) RETURNING `+bindingColumns,
		b.ID, b.ProjectID, b.ConversationID, b.Scope, b.Kind, b.Generation, b.ProjectBindingRevision, b.RepositoryIdentity, b.RepositoryRoot, b.CommonDir, b.CanonicalRoot, b.BaseCommit, b.BaseTree, b.BaseBranch, now, now, b.ProjectID, registeredRoot, b.ProjectBindingRevision, b.ConversationID, b.ConversationID, b.ConversationID, b.Generation, b.ConversationID, b.Scope)
	result, err := scanExecution(row)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrExecutionChanged
	}
	return result, err
}
func (s *Store) ReadyExecutionBinding(ctx context.Context, b core.ExecutionBinding, identity, head string) error {
	if identity == "" || !validExecutionOID(head) {
		return ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE execution_bindings SET worktree_identity=?,observed_head=?,state='ready',revision=revision+1,updated_at=? WHERE `+bindingCAS+` AND state='preparing' AND base_commit=? AND `+projectCurrent, identity, head, time.Now().UnixMilli(), b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, head)
	if err = executionOne(res, err, ErrExecutionChanged); err != nil {
		return err
	}
	res, err = tx.ExecContext(ctx, `INSERT INTO managed_restore_roots(identity,owner,scope) SELECT worktree_identity,project_id,scope FROM execution_bindings WHERE id=?`, b.ID)
	if err = executionOne(res, err, ErrExecutionChanged); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) TransitionExecutionBinding(ctx context.Context, b core.ExecutionBinding, next core.ExecutionBindingState, code string) error {
	now := time.Now().UnixMilli()
	extra := ""
	switch {
	case next == core.BindingQuarantined && b.State != core.BindingRemoved && b.State != core.BindingQuarantined && code != "":
	case b.State == core.BindingReady && next == core.BindingRetained:
		extra = ` AND ` + projectCurrent
	case b.State == core.BindingRetained && next == core.BindingRemoving:
		extra = ` AND ` + projectCurrent + ` AND ` + noActiveRuns + ` AND ` + noActiveOperations + ` AND NOT EXISTS(SELECT 1 FROM restore_operations r WHERE r.identity=execution_bindings.worktree_identity AND r.state NOT IN ('preview','rejected')) AND NOT EXISTS(SELECT 1 FROM tasks t WHERE t.conversation_id=execution_bindings.conversation_id AND t.status IN ('running','pending'))`
	case b.State == core.BindingRemoving && next == core.BindingRemoved:
		extra = ` AND ` + noActiveRuns
	default:
		return ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE execution_bindings SET state=?,last_error_code=?,removed_at=CASE WHEN ?='removed' THEN ? END,revision=revision+1,updated_at=? WHERE `+bindingCAS+` AND state=?`+extra, next, code, next, now, now, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.State)
	if err = executionOne(res, err, ErrExecutionChanged); err != nil {
		return err
	}
	if next == core.BindingRemoved {
		if _, err = tx.ExecContext(ctx, `UPDATE conversation_execution SET mode='closed',binding_id=NULL,generation=0,revision=revision+1,updated_at=? WHERE binding_id=? AND generation=?`, now, b.ID, b.Generation); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Reconciliation is explicit: TTL expiry is never proof of process cleanup.
func (s *Store) ReconcileExecutionBinding(ctx context.Context, b core.ExecutionBinding, verifiedIdentity, head string) error {
	if verifiedIdentity == "" || !validExecutionOID(head) {
		return ErrExecutionChanged
	}
	res, err := s.db.ExecContext(ctx, `UPDATE execution_bindings SET state='retained',lease_owner='',lease_purpose='',lease_expires_at=NULL,observed_head=?,workspace_rev=workspace_rev+1,last_error_code='',revision=revision+1,updated_at=? WHERE `+bindingCAS+` AND state='quarantined' AND worktree_identity=? AND `+projectCurrent+` AND `+noActiveRuns+` AND `+noActiveOperations, head, time.Now().UnixMilli(), b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, verifiedIdentity)
	return executionOne(res, err, ErrExecutionChanged)
}
