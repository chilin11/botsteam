package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"time"
)

const leaseCurrent = bindingCAS + ` AND state='leased' AND lease_purpose=? AND lease_expires_at>CAST(unixepoch('subsec')*1000 AS INTEGER) AND ` + projectCurrent

func (s *Store) updateExecutionLease(ctx context.Context, id, query string, args ...any) (core.ExecutionBinding, error) {
	var b core.ExecutionBinding
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return b, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, query, args...)
	if err = executionOne(result, err, ErrExecutionLease); err != nil {
		return b, err
	}
	b, err = scanExecution(tx.QueryRowContext(ctx, `SELECT `+bindingColumns+` FROM execution_bindings WHERE id=?`, id))
	if err != nil {
		return b, err
	}
	return b, tx.Commit()
}
func (s *Store) AcquireExecutionLease(ctx context.Context, b core.ExecutionBinding, owner, purpose string, ttl time.Duration) (core.ExecutionBinding, error) {
	if owner == "" || ttl < time.Millisecond {
		return core.ExecutionBinding{}, ErrExecutionLease
	}
	switch purpose {
	case "execute", "setup", "merge", "branch", "discard", "restore":
	default:
		return core.ExecutionBinding{}, ErrExecutionLease
	}
	now := time.Now()
	return s.updateExecutionLease(ctx, b.ID, `UPDATE execution_bindings SET state='leased',lease_owner=?,lease_purpose=?,lease_epoch=lease_epoch+1,lease_expires_at=?,revision=revision+1,updated_at=? WHERE `+bindingCAS+` AND state IN ('ready','retained') AND lease_owner='' AND `+projectCurrent+` AND `+noActiveRuns+` AND `+noActiveOperations+` AND (?='execute' OR NOT EXISTS(SELECT 1 FROM tasks WHERE conversation_id=execution_bindings.conversation_id AND status IN ('running','pending')))`, owner, purpose, now.Add(ttl).UnixMilli(), now.UnixMilli(), b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, purpose)
}
func (s *Store) RenewExecutionLease(ctx context.Context, b core.ExecutionBinding, ttl time.Duration) (core.ExecutionBinding, error) {
	if ttl < time.Millisecond {
		return core.ExecutionBinding{}, ErrExecutionLease
	}
	now := time.Now()
	return s.updateExecutionLease(ctx, b.ID, `UPDATE execution_bindings SET lease_expires_at=?,revision=revision+1,updated_at=? WHERE `+leaseCurrent, now.Add(ttl).UnixMilli(), now.UnixMilli(), b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.LeasePurpose)
}
func (s *Store) ReleaseExecutionLease(ctx context.Context, b core.ExecutionBinding, head string) error {
	if !validExecutionOID(head) {
		return ErrExecutionChanged
	}
	res, err := s.db.ExecContext(ctx, `UPDATE execution_bindings SET state='retained',lease_owner='',lease_purpose='',lease_expires_at=NULL,observed_head=?,workspace_rev=workspace_rev+1,revision=revision+1,updated_at=? WHERE `+leaseCurrent+` AND `+noActiveRuns+` AND `+noActiveOperations+` AND NOT EXISTS(SELECT 1 FROM command_jobs j JOIN task_execution x ON x.task_id=j.task_id WHERE x.binding_id=execution_bindings.id AND (j.state IN ('foreground','background') OR (`+commandJobNeedsCleanupAck+`))) AND NOT EXISTS(SELECT 1 FROM tasks t JOIN task_execution x ON x.task_id=t.id WHERE x.binding_id=execution_bindings.id AND t.status IN ('pending','running'))`, head, time.Now().UnixMilli(), b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.LeasePurpose)
	return executionOne(res, err, ErrExecutionLease)
}
func (s *Store) ValidateExecutionLease(ctx context.Context, b core.ExecutionBinding) error {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM execution_bindings WHERE `+leaseCurrent+`)`, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, b.LeasePurpose).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrExecutionLease
	}
	return nil
}

type ExecutionSelection struct {
	Mode string
	Ref  core.ExecutionRef
}

func (s *Store) ConversationExecution(ctx context.Context, project, conversation string) (ExecutionSelection, error) {
	var x ExecutionSelection
	err := s.db.QueryRowContext(ctx, `SELECT coalesce(x.mode,'shared'),coalesce(x.binding_id,''),coalesce(x.generation,0),coalesce(x.revision,0),coalesce(b.project_binding_revision,0) FROM conversations c LEFT JOIN conversation_execution x ON x.conversation_id=c.id LEFT JOIN execution_bindings b ON x.binding_id=b.id WHERE c.project_id=? AND c.id=?`, project, conversation).Scan(&x.Mode, &x.Ref.BindingID, &x.Ref.Generation, &x.Ref.SelectionRevision, &x.Ref.ProjectBindingRevision)
	return x, err
}

// A zero binding here is an explicit user switch to shared, never an error fallback.
func (s *Store) SelectExecution(ctx context.Context, project, conversation string, ref core.ExecutionRef) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = selectExecutionTx(ctx, tx, project, conversation, ref); err != nil {
		return err
	}
	return tx.Commit()
}
func selectExecutionTx(ctx context.Context, tx *sql.Tx, project, conversation string, ref core.ExecutionRef) error {
	var err error
	mode := "shared"
	if ref.BindingID != "" {
		mode = "managed_worktree"
	} else if ref.Generation != 0 {
		return ErrExecutionChanged
	}
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE conversation_id=? AND status IN ('pending','running')) OR EXISTS(SELECT 1 FROM execution_bindings WHERE conversation_id=? AND (state NOT IN ('ready','retained','removed') OR NOT (`+noActiveOperations+`)))`, conversation, conversation).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrExecutionBusy
	}
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, `INSERT INTO conversation_execution(conversation_id,project_id,mode,binding_id,generation,revision,updated_at)
 SELECT c.id,c.project_id,?,nullif(?,''),?,?,? FROM conversations c WHERE c.project_id=? AND c.id=? AND ?=coalesce((SELECT revision FROM conversation_execution WHERE conversation_id=c.id),0)
 AND (?='' OR EXISTS(SELECT 1 FROM execution_bindings WHERE project_id=c.project_id AND conversation_id=c.id AND id=? AND generation=? AND project_binding_revision=? AND state IN ('ready','retained') AND `+projectCurrent+`))
 ON CONFLICT(conversation_id) DO UPDATE SET mode=excluded.mode,binding_id=excluded.binding_id,generation=excluded.generation,revision=excluded.revision,updated_at=excluded.updated_at`, mode, ref.BindingID, ref.Generation, ref.SelectionRevision+1, now, project, conversation, ref.SelectionRevision, ref.BindingID, ref.BindingID, ref.Generation, ref.ProjectBindingRevision)
	if err = executionOne(res, err, ErrExecutionSelection); err != nil {
		return err
	}
	if mode == "shared" {
		if _, err = tx.ExecContext(ctx, `UPDATE execution_bindings SET state='retained',revision=revision+1,updated_at=? WHERE conversation_id=? AND project_id=? AND state='ready'`, now, conversation, project); err != nil {
			return err
		}
	}
	return nil
}
