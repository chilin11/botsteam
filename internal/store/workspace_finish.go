package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

func (s *Store) LatestExecution(ctx context.Context, project, conversation string) (core.ExecutionBinding, error) {
	b, err := scanExecution(s.db.QueryRowContext(ctx, `SELECT `+bindingColumns+` FROM execution_bindings WHERE project_id=? AND conversation_id=? ORDER BY generation DESC LIMIT 1`, project, conversation))
	if errors.Is(err, sql.ErrNoRows) {
		return core.ExecutionBinding{}, nil
	}
	return b, err
}
func (s *Store) WorkspaceBusy(ctx context.Context, project, conversation string) error {
	var busy, commands, restore bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t WHERE t.project_id=? AND t.conversation_id=? AND (t.status IN ('pending','running') OR EXISTS(SELECT 1 FROM runs r WHERE r.task_id=t.id AND r.status IN ('starting','running') AND r.finished_at IS NULL))),
 EXISTS(SELECT 1 FROM command_jobs j JOIN tasks t ON t.id=j.task_id WHERE t.conversation_id=? AND (j.state IN ('foreground','background') OR (`+commandJobNeedsCleanupAck+`))),
 EXISTS(SELECT 1 FROM restore_operations WHERE project_id=? AND state IN ('preparing','prepared','applying','needs_reconciliation'))`, project, conversation, conversation, project).Scan(&busy, &commands, &restore)
	if err != nil {
		return err
	}
	switch {
	case busy:
		return errors.New("conversation_busy")
	case commands:
		return errors.New("active_command_jobs")
	case restore:
		return errors.New("restore_in_progress")
	}
	return nil
}
func (s *Store) CommitWorkspaceSelection(ctx context.Context, b core.ExecutionBinding, ref core.ExecutionRef, op ExecutionOperation, receipt string) error {
	if b.ConversationID == "" || op.RequestID == "" || !json.Valid([]byte(receipt)) || ref.BindingID != "" && ref.BindingID != b.ID {
		return ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	var res sql.Result
	if op.Action == "create" {
		res, err = tx.ExecContext(ctx, `UPDATE execution_operations SET state='committed',updated_at=?,result_json=? WHERE id=? AND request_id=? AND binding_id=? AND generation=? AND action='create' AND state='applying' AND EXISTS(SELECT 1 FROM execution_repository_leases WHERE operation_id=? AND expires_at>?)`, now, receipt, op.ID, op.RequestID, b.ID, b.Generation, op.ID, now)
	} else if op.Action == "switch" {
		res, err = tx.ExecContext(ctx, `INSERT INTO execution_operations(id,request_id,project_id,conversation_id,binding_id,generation,action,state,expected_revision,lease_epoch,request_digest,manifest_json,result_json,created_at,updated_at,expires_at) SELECT ?,?,project_id,conversation_id,id,generation,'switch','committed',revision,lease_epoch,?,'{}',?,?,?,0 FROM execution_bindings WHERE `+bindingCAS+` AND conversation_id=? AND project_id=?`, op.ID, op.RequestID, op.RequestDigest, receipt, now, now, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.ConversationID, b.ProjectID)
	} else {
		return ErrExecutionChanged
	}
	if err = executionOne(res, err, ErrExecutionChanged); err != nil {
		return err
	}
	if err = selectExecutionTx(ctx, tx, b.ProjectID, b.ConversationID, ref); err != nil {
		return err
	}
	if op.Action == "create" {
		if err = releaseWorkspaceRepo(ctx, tx, op.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func releaseWorkspaceRepo(ctx context.Context, tx *sql.Tx, op string) error {
	res, err := tx.ExecContext(ctx, `UPDATE execution_repository_leases SET operation_id=NULL,revision=revision+1,expires_at=0 WHERE operation_id=?`, op)
	return executionOne(res, err, ErrExecutionLease)
}

// Freeze the exact preview, selection and lease in the same write that
// consumes request_id. A response lost after this point is lookup-only.
func (s *Store) ClaimWorkspaceFinish(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, selection int64, request, digest string) error {
	return claimWorkspaceFinish(ctx, s.db, b, op, selection, request, digest)
}
func claimWorkspaceFinish(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, b core.ExecutionBinding, op ExecutionOperation, selection int64, request, digest string) error {
	if request == "" || digest == "" || op.ExpectedRevision+1 != b.Revision || op.LeaseEpoch+1 != b.LeaseEpoch {
		return ErrExecutionLease
	}
	now := time.Now().UnixMilli()
	res, err := q.ExecContext(ctx, `UPDATE execution_operations SET state='preparing',request_id=?,request_digest=?,lease_epoch=?,expected_revision=?,updated_at=? WHERE id=? AND state='preview' AND expires_at>? AND manifest_json=? AND binding_id=? AND generation=? AND action=? AND expected_revision=? AND lease_epoch=? AND EXISTS(SELECT 1 FROM execution_bindings WHERE `+leaseCurrent+`) AND EXISTS(SELECT 1 FROM conversation_execution WHERE conversation_id=? AND revision=? AND binding_id=? AND generation=?)`, request, digest, b.LeaseEpoch, b.Revision, now, op.ID, now, op.ManifestJSON, b.ID, b.Generation, b.LeasePurpose, op.ExpectedRevision, op.LeaseEpoch, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.LeasePurpose, b.ConversationID, selection, b.ID, b.Generation)
	return executionOne(res, err, ErrExecutionLease)
}
func (s *Store) BeginWorkspaceRemoval(ctx context.Context, b core.ExecutionBinding, op string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE execution_bindings SET state='removing',revision=revision+1,updated_at=? WHERE `+leaseCurrent+` AND `+noActiveRuns+` AND NOT EXISTS(SELECT 1 FROM restore_operations r WHERE r.identity=execution_bindings.worktree_identity AND r.state NOT IN ('preview','rejected')) AND EXISTS(SELECT 1 FROM execution_operations o JOIN execution_repository_leases l ON o.id=l.operation_id WHERE o.id=? AND o.state='applying' AND o.binding_id=execution_bindings.id AND o.action=execution_bindings.lease_purpose AND l.expires_at>unixepoch('subsec')*1000)`, time.Now().UnixMilli(), b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.LeasePurpose, op)
	return executionOne(res, err, ErrExecutionLease)
}

// The receipt, final selection and both fences commit together. Uncertain
// outcomes retain the repository lease and cannot be retried as fresh writes.
func (s *Store) SettleWorkspaceFinish(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, head, state, receipt, reason string, removed bool) error {
	if !validExecutionOID(head) || !json.Valid([]byte(receipt)) || op.BindingID != b.ID || op.Generation != b.Generation || op.LeaseEpoch != b.LeaseEpoch || op.Action != b.LeasePurpose {
		return ErrExecutionChanged
	}
	if state != "committed" && state != "needs_reconciliation" && state != "rejected" || removed && state != "committed" {
		return ErrExecutionChanged
	}
	if removed && b.State != core.BindingRemoving && b.State != core.BindingQuarantined {
		return ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	next := core.BindingRetained
	if removed {
		next = core.BindingRemoved
	} else if state == "needs_reconciliation" {
		next = core.BindingQuarantined
	}
	extra := ""
	if op.State == "needs_reconciliation" {
		if b.State != core.BindingQuarantined {
			return ErrExecutionChanged
		}
	} else if state != "needs_reconciliation" {
		extra = ` AND lease_expires_at>unixepoch('subsec')*1000 AND ` + projectCurrent
	}
	res, err := tx.ExecContext(ctx, `UPDATE execution_bindings SET state=?,revision=revision+1,workspace_rev=workspace_rev+1,observed_head=?,updated_at=?,last_error_code=?,removed_at=CASE WHEN ?='removed' THEN ? END,lease_owner=CASE WHEN ?='quarantined' THEN lease_owner ELSE '' END,lease_purpose=CASE WHEN ?='quarantined' THEN lease_purpose ELSE '' END,lease_expires_at=NULL WHERE `+bindingCAS+` AND state=? AND `+noActiveRuns+extra, next, head, now, reason, next, now, next, next, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.State)
	if err = executionOne(res, err, ErrExecutionLease); err != nil {
		return err
	}
	res, err = tx.ExecContext(ctx, `UPDATE execution_operations SET state=?,result_json=?,error_code=?,updated_at=? WHERE id=? AND binding_id=? AND generation=? AND request_id=? AND lease_epoch=? AND state=? AND state IN ('applying','needs_reconciliation') AND action=? AND EXISTS(SELECT 1 FROM execution_repository_leases WHERE operation_id=? AND (expires_at>? OR ?='needs_reconciliation' OR ?='needs_reconciliation'))`, state, receipt, reason, now, op.ID, b.ID, b.Generation, op.RequestID, b.LeaseEpoch, op.State, b.LeasePurpose, op.ID, now, state, op.State)
	if err = executionOne(res, err, ErrExecutionLease); err != nil {
		return err
	}
	if removed {
		res, err = tx.ExecContext(ctx, `UPDATE conversation_execution SET mode='closed',binding_id=NULL,generation=0,revision=revision+1,updated_at=? WHERE binding_id=? AND generation=?`, now, b.ID, b.Generation)
		if err = executionOne(res, err, ErrExecutionSelection); err != nil {
			return err
		}
	}
	if state != "needs_reconciliation" {
		if err = releaseWorkspaceRepo(ctx, tx, op.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Historical shared Runs never acquire an execution row. For managed restore
// every contributing native receipt must come from this exact generation.
func (s *Store) VerifyRestoreRuns(ctx context.Context, task string, b core.ExecutionBinding) error {
	var invalid bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM native_publications n LEFT JOIN run_execution r ON r.run_id=n.run_id AND r.task_id=n.task_id LEFT JOIN task_execution t ON t.task_id=r.task_id WHERE n.root_id=? AND (r.run_id IS NULL OR r.binding_id<>? OR r.generation<>? OR r.released_at IS NULL OR t.root_task_id<>? OR t.binding_id<>r.binding_id OR t.generation<>r.generation))`, task, b.ID, b.Generation, task).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid {
		return ErrExecutionChanged
	}
	return nil
}

func (s *Store) WorkspaceEmployee(ctx context.Context, project, conversation, defaultID string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT coalesce((SELECT assigned_employee_id FROM tasks WHERE project_id=? AND conversation_id=? AND parent_id='' ORDER BY created_at DESC,id DESC LIMIT 1),?)`, project, conversation, defaultID).Scan(&id)
	return id, err
}

// No checkout can start without both a request receipt and the repository
// fence. A competing creator losing either CAS must leave no orphan binding.
func (s *Store) ReserveWorkspaceCreation(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, selection int64) (core.ExecutionBinding, ExecutionOperation, error) {
	if b.ConversationID == "" || op.ID == "" || op.RequestID == "" || op.Action != "create" || op.RequestDigest == "" || !json.Valid([]byte(op.ManifestJSON)) {
		return b, op, ErrExecutionChanged
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return b, op, err
	}
	defer tx.Rollback()
	// Take the writer slot before reading the project. A deferred read
	// transaction cannot upgrade an obsolete WAL snapshot after a rival wins.
	if _, err = tx.ExecContext(ctx, `INSERT INTO execution_repository_leases(repository_identity,operation_id,lease_epoch,revision,expires_at) VALUES(?,NULL,0,0,0) ON CONFLICT(repository_identity) DO NOTHING`, b.RepositoryIdentity); err != nil {
		return b, op, err
	}
	b, err = createExecutionBinding(ctx, tx, b)
	if err != nil {
		return b, op, err
	}
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, `INSERT INTO execution_operations(id,request_id,project_id,conversation_id,binding_id,generation,action,state,expected_revision,lease_epoch,request_digest,manifest_json,created_at,updated_at,expires_at)
 SELECT ?,?,project_id,id,?,?,'create','applying',?,0,?,?,?,?,0 FROM conversations WHERE id=? AND project_id=? AND archived=0 AND NOT EXISTS(SELECT 1 FROM loop_jobs WHERE conversation_id=conversations.id)
 AND coalesce((SELECT revision FROM conversation_execution WHERE conversation_id=conversations.id),0)=?`, op.ID, op.RequestID, b.ID, b.Generation, b.Revision, op.RequestDigest, op.ManifestJSON, now, now, b.ConversationID, b.ProjectID, selection)
	if err = executionOne(res, err, ErrExecutionSelection); err != nil {
		return b, op, err
	}
	if _, err = acquireRepositoryLease(ctx, tx, op.ID, 3*time.Minute); err != nil {
		return b, op, err
	}
	op, err = scanOperation(tx.QueryRowContext(ctx, `SELECT `+operationCols+` FROM execution_operations WHERE id=?`, op.ID))
	if err != nil {
		return b, op, err
	}
	return b, op, tx.Commit()
}

func (s *Store) WorkspacePending(ctx context.Context, id string) (string, error) {
	var op string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM execution_operations WHERE binding_id=? AND state IN ('preparing','applying','needs_reconciliation')`, id).Scan(&op)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return op, err
}
