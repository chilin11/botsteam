package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Preserve whether dispatch was ever authorized. A preparing setup has not
// crossed the script boundary; an applying setup needs positive cleanup proof.
func (s *Store) QuarantineWorkspaceOperation(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation) error {
	if op.BindingID != b.ID || op.Generation != b.Generation || op.LeaseEpoch != b.LeaseEpoch || b.State == core.BindingRemoved {
		return ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, `UPDATE execution_operations SET state='needs_reconciliation',error_code=CASE WHEN state='preparing' THEN 'not_started' WHEN state='needs_reconciliation' THEN error_code ELSE 'operation_status_unknown' END,updated_at=? WHERE id=? AND binding_id=? AND generation=? AND lease_epoch=? AND state=? AND state IN ('preparing','applying','needs_reconciliation')`, now, op.ID, b.ID, b.Generation, b.LeaseEpoch, op.State)
	if err = executionOne(res, err, ErrExecutionChanged); err != nil {
		return err
	}
	res, err = tx.ExecContext(ctx, `UPDATE execution_bindings SET state='quarantined',revision=revision+1,last_error_code='operation_status_unknown',updated_at=? WHERE `+bindingCAS+` AND state=?`, now, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.State)
	if err = executionOne(res, err, ErrExecutionChanged); err != nil {
		return err
	}
	return tx.Commit()
}

// Persist the result of supervised setup and release its lease atomically.
func (s *Store) SettleSetup(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, head, receipt string) error {
	if b.LeasePurpose != "setup" || op.Action != "setup" || !validExecutionOID(head) || !json.Valid([]byte(receipt)) {
		return ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, `UPDATE execution_operations SET state='committed',result_json=?,updated_at=? WHERE id=? AND action='setup' AND state='applying' AND generation=? AND binding_id=? AND lease_epoch=?`, receipt, now, op.ID, b.Generation, b.ID, b.LeaseEpoch)
	if err = executionOne(res, err, ErrExecutionLease); err != nil {
		return err
	}
	res, err = tx.ExecContext(ctx, `UPDATE execution_bindings SET state='retained',observed_head=?,workspace_rev=workspace_rev+1,revision=revision+1,updated_at=?,lease_owner='',lease_purpose='',lease_expires_at=NULL WHERE `+leaseCurrent+` AND `+noActiveRuns+` AND `+noActiveOperations, head, now, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.LeasePurpose)
	if err = executionOne(res, err, ErrExecutionLease); err != nil {
		return err
	}
	return tx.Commit()
}

// RecoverWorkspace only records an observation. A completed creation is kept
// retained; recovery must not silently change the user's current selection.
func (s *Store) RecoverWorkspace(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, identity, head, reason string, committed, absent bool) error {
	if b.State != core.BindingQuarantined || b.ID != op.BindingID || b.Generation != op.Generation || op.LeaseEpoch != b.LeaseEpoch || b.ConversationID != op.ConversationID || b.ProjectID != op.ProjectID || op.State != "needs_reconciliation" {
		return ErrExecutionChanged
	}
	if absent && (op.Action != "create" || committed) || !absent && (identity == "" || (identity != b.WorktreeIdentity && !(committed && b.WorktreeIdentity == "")) || !validExecutionOID(head)) {
		return ErrExecutionChanged
	}
	if op.Action != "create" && b.LeasePurpose != op.Action {
		return ErrExecutionChanged
	}
	if committed && op.Action != "create" {
		return ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	state, next := "rejected", core.BindingRetained
	if committed {
		state = "committed"
	}
	if absent {
		next = core.BindingRemoved
	}
	receipt, _ := json.Marshal(map[string]any{"workspace_state": next, "reconciled": true, "replayed": false, "verified_externally": reason == "externally_verified"})
	res, err := tx.ExecContext(ctx, `UPDATE execution_operations SET state=?,result_json=?,error_code=?,updated_at=? WHERE id=? AND binding_id=? AND generation=? AND lease_epoch=? AND action=? AND state='needs_reconciliation' AND manifest_json=? AND request_digest=?`, state, string(receipt), reason, now, op.ID, b.ID, b.Generation, b.LeaseEpoch, op.Action, op.ManifestJSON, op.RequestDigest)
	if err = executionOne(res, err, ErrExecutionChanged); err != nil {
		return err
	}
	if committed && b.WorktreeIdentity == "" {
		if head != b.BaseCommit {
			return ErrExecutionChanged
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO managed_restore_roots(identity,owner,scope) SELECT ?,project_id,scope FROM execution_bindings WHERE id=? AND state='quarantined' AND worktree_identity=''`, identity, b.ID)
		if err = executionOne(res, err, ErrExecutionChanged); err != nil {
			return err
		}
	}
	res, err = tx.ExecContext(ctx, `UPDATE execution_bindings SET worktree_identity=?,state=?,observed_head=?,revision=revision+1,workspace_rev=workspace_rev+1,lease_owner='',lease_purpose='',lease_expires_at=NULL,last_error_code='',removed_at=CASE WHEN ?='removed' THEN ? END,updated_at=? WHERE `+bindingCAS+` AND state='quarantined' AND worktree_identity=? AND `+projectCurrent+` AND `+noActiveRuns+` AND `+noActiveOperations+` AND NOT EXISTS(SELECT 1 FROM tasks WHERE conversation_id=execution_bindings.conversation_id AND status IN ('pending','running')) AND NOT EXISTS(SELECT 1 FROM restore_operations WHERE project_id=execution_bindings.project_id AND state IN ('preparing','prepared','applying','needs_reconciliation'))`, identity, next, head, next, now, now, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.WorktreeIdentity)
	if err = executionOne(res, err, ErrExecutionChanged); err != nil {
		return err
	}
	if err = releaseOwnedRepository(ctx, tx, b.RepositoryIdentity, op.ID); err != nil {
		return err
	}
	return tx.Commit()
}
func releaseOwnedRepository(ctx context.Context, tx *sql.Tx, repo, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE execution_repository_leases SET operation_id=NULL,revision=revision+1,expires_at=0 WHERE repository_identity=? AND operation_id=?`, repo, id)
	return err
}

func (s *Store) WitnessCreation(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, manifest string) error {
	if !json.Valid([]byte(manifest)) {
		return ErrExecutionChanged
	}
	res, err := s.db.ExecContext(ctx, `UPDATE execution_operations SET manifest_json=?,updated_at=? WHERE id=? AND binding_id=? AND generation=? AND action='create' AND state='applying' AND manifest_json=? AND EXISTS(SELECT 1 FROM execution_bindings WHERE `+bindingCAS+` AND state='preparing' AND `+projectCurrent+`)`, manifest, time.Now().UnixMilli(), op.ID, b.ID, b.Generation, op.ManifestJSON, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner)
	return executionOne(res, err, ErrExecutionChanged)
}

// No managed lease may outlive a crash before its request ID becomes visible.
func (s *Store) StartWorkspaceOperation(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, owner, request, digest string, selection int64) (core.ExecutionBinding, ExecutionOperation, error) {
	if owner == "" || request == "" || digest == "" || op.ID == "" || b.ConversationID == "" {
		return b, op, ErrExecutionChanged
	}
	switch op.Action {
	case "setup":
		if !json.Valid([]byte(op.ManifestJSON)) {
			return b, op, ErrExecutionChanged
		}
	case "branch", "merge", "discard":
	default:
		return b, op, ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return b, op, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `UPDATE execution_bindings SET state='leased',lease_owner=?,lease_purpose=?,lease_epoch=lease_epoch+1,revision=revision+1,lease_expires_at=?,updated_at=? WHERE `+bindingCAS+` AND state IN ('ready','retained') AND lease_owner='' AND `+projectCurrent+` AND `+noActiveRuns+` AND `+noActiveOperations+` AND NOT EXISTS(SELECT 1 FROM tasks WHERE conversation_id=execution_bindings.conversation_id AND status IN ('pending','running')) AND EXISTS(SELECT 1 FROM conversation_execution c WHERE c.conversation_id=execution_bindings.conversation_id AND c.revision=? AND c.binding_id=execution_bindings.id AND c.generation=execution_bindings.generation)`, owner, op.Action, now.Add(3*time.Minute).UnixMilli(), now.UnixMilli(), b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, selection)
	if err = executionOne(res, err, ErrExecutionLease); err != nil {
		return b, op, err
	}
	lease, err := scanExecution(tx.QueryRowContext(ctx, `SELECT `+bindingColumns+` FROM execution_bindings WHERE id=?`, b.ID))
	if err != nil {
		return b, op, err
	}
	if op.Action == "setup" {
		res, err = tx.ExecContext(ctx, `INSERT INTO execution_operations(id,request_id,project_id,conversation_id,binding_id,generation,action,state,expected_revision,lease_epoch,request_digest,manifest_json,created_at,updated_at,expires_at) VALUES(?,?,?,?,?,?,'setup','preparing',?,?,?,?,?,?,0)`, op.ID, request, lease.ProjectID, lease.ConversationID, b.ID, b.Generation, lease.Revision, lease.LeaseEpoch, digest, op.ManifestJSON, now.UnixMilli(), now.UnixMilli())
		if err = executionOne(res, err, ErrExecutionRequest); err != nil {
			return b, op, err
		}
	} else {
		if err = claimWorkspaceFinish(ctx, tx, lease, op, selection, request, digest); err != nil {
			return b, op, err
		}
		if _, err = acquireRepositoryLease(ctx, tx, op.ID, 3*time.Minute); err != nil {
			return b, op, err
		}
	}
	op, err = scanOperation(tx.QueryRowContext(ctx, `SELECT `+operationCols+` FROM execution_operations WHERE id=?`, op.ID))
	if err != nil {
		return b, op, err
	}
	return lease, op, tx.Commit()
}

func (s *Store) RejectPreparedWorkspace(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, head, reason string) error {
	if !validExecutionOID(head) || op.State != "preparing" || op.LeaseEpoch != b.LeaseEpoch || op.BindingID != b.ID {
		return ErrExecutionLease
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, `UPDATE execution_operations SET state='rejected',error_code=?,updated_at=? WHERE id=? AND binding_id=? AND generation=? AND lease_epoch=? AND state='preparing'`, reason, now, op.ID, b.ID, b.Generation, b.LeaseEpoch)
	if err = executionOne(res, err, ErrExecutionLease); err != nil {
		return err
	}
	res, err = tx.ExecContext(ctx, `UPDATE execution_bindings SET state='retained',revision=revision+1,observed_head=?,updated_at=?,lease_owner='',lease_purpose='',lease_expires_at=NULL WHERE `+leaseCurrent+` AND `+noActiveRuns+` AND `+noActiveOperations, head, now, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.LeasePurpose)
	if err = executionOne(res, err, ErrExecutionLease); err != nil {
		return err
	}
	if err = releaseOwnedRepository(ctx, tx, b.RepositoryIdentity, op.ID); err != nil {
		return err
	}
	return tx.Commit()
}
