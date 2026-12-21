package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var ErrExecutionRequest = errors.New("request_id_reused")

type ExecutionOperation struct {
	ID, RequestID, ProjectID, ConversationID, BindingID string
	Generation                                          int64
	Action, State                                       string
	ExpectedRevision, LeaseEpoch                        int64
	RequestDigest, ManifestJSON, ResultJSON, ErrorCode  string
	CreatedAt, UpdatedAt, ExpiresAt                     int64
}

const operationCols = `id,coalesce(request_id,''),project_id,coalesce(conversation_id,''),binding_id,generation,action,state,expected_revision,lease_epoch,request_digest,manifest_json,result_json,error_code,created_at,updated_at,expires_at`

func scanOperation(row scanner) (ExecutionOperation, error) {
	var op ExecutionOperation
	err := row.Scan(&op.ID, &op.RequestID, &op.ProjectID, &op.ConversationID, &op.BindingID, &op.Generation, &op.Action, &op.State, &op.ExpectedRevision, &op.LeaseEpoch, &op.RequestDigest, &op.ManifestJSON, &op.ResultJSON, &op.ErrorCode, &op.CreatedAt, &op.UpdatedAt, &op.ExpiresAt)
	return op, err
}
func (s *Store) ExecutionOperation(ctx context.Context, id string, byRequest bool) (ExecutionOperation, error) {
	column := "id"
	if byRequest {
		column = "request_id"
	}
	return scanOperation(s.db.QueryRowContext(ctx, `SELECT `+operationCols+` FROM execution_operations WHERE `+column+`=?`, id))
}
func (s *Store) PendingExecutionOperations(ctx context.Context) ([]ExecutionOperation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+operationCols+` FROM execution_operations WHERE state IN ('preparing','applying','needs_reconciliation') ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ops []ExecutionOperation
	for rows.Next() {
		op, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		ops = append(ops, op)
	}
	return ops, rows.Err()
}

// The boolean is true only for a new intent. Replays never authorize Git I/O.
func (s *Store) BeginExecutionOperation(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation) (ExecutionOperation, bool, error) {
	now := time.Now().UnixMilli()
	if op.ID == "" || op.RequestDigest == "" || !json.Valid([]byte(op.ManifestJSON)) || !(op.State == "preview" && op.ExpiresAt > now || op.State == "preparing" && op.RequestID != "") {
		return ExecutionOperation{}, false, ErrExecutionChanged
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO execution_operations(id,request_id,project_id,conversation_id,binding_id,generation,action,state,expected_revision,lease_epoch,request_digest,manifest_json,created_at,updated_at,expires_at)
 SELECT ?,nullif(?,''),project_id,conversation_id,id,generation,?,?,revision,lease_epoch,?,?,?,?,? FROM execution_bindings WHERE `+bindingCAS+` AND `+projectCurrent+` AND ((state='leased' AND lease_expires_at>unixepoch('subsec')*1000 AND lease_purpose=?)
 OR (state='preparing' AND ?='create') OR (state='quarantined' AND ?='reconcile')
 OR (state IN ('ready','retained') AND (?='preview' OR ?='switch')))
 ON CONFLICT DO NOTHING`, op.ID, op.RequestID, op.Action, op.State, op.RequestDigest, op.ManifestJSON, now, now, op.ExpiresAt, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, op.Action, op.Action, op.Action, op.State, op.Action)
	if err != nil {
		return ExecutionOperation{}, false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return ExecutionOperation{}, false, err
	}
	if n == 1 {
		created, err := s.ExecutionOperation(ctx, op.ID, false)
		return created, true, err
	}
	if op.RequestID != "" {
		old, err := s.ExecutionOperation(ctx, op.RequestID, true)
		if err == nil {
			if old.BindingID != b.ID || old.Generation != b.Generation || old.RequestDigest != op.RequestDigest || old.Action != op.Action {
				return ExecutionOperation{}, false, ErrExecutionRequest
			}
			return old, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return ExecutionOperation{}, false, err
		}
	}
	return ExecutionOperation{}, false, ErrExecutionChanged
}

func (s *Store) AdvanceExecutionOperation(ctx context.Context, b core.ExecutionBinding, op ExecutionOperation, next, result, code string) error {
	if result != "" && !json.Valid([]byte(result)) {
		return ErrExecutionChanged
	}
	switch op.State + ":" + next {
	case "preview:preparing", "preview:rejected", "preparing:applying", "preparing:rejected", "preparing:needs_reconciliation", "applying:committed", "applying:needs_reconciliation", "needs_reconciliation:committed", "needs_reconciliation:rejected":
	default:
		return ErrExecutionChanged
	}
	now := time.Now().UnixMilli()
	extra := ""
	if op.State == "preview" && next == "preparing" {
		if op.RequestID == "" {
			return ErrExecutionRequest
		}
		if op.LeaseEpoch != b.LeaseEpoch && (op.LeaseEpoch+1 != b.LeaseEpoch || op.ExpectedRevision+1 != b.Revision) {
			return ErrExecutionLease
		}
		extra = ` AND expires_at>unixepoch('subsec')*1000 AND expected_revision IN (?,?-1) AND EXISTS(SELECT 1 FROM execution_bindings b WHERE b.id=execution_operations.binding_id AND b.state='leased' AND b.lease_purpose=execution_operations.action AND b.lease_expires_at>unixepoch('subsec')*1000)`
	}
	args := []any{next, op.RequestID, result, code, b.Revision, b.LeaseEpoch, now, op.ID, b.ID, b.Generation, op.State, op.RequestDigest, op.ExpectedRevision, op.LeaseEpoch, op.RequestID, b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner}
	if extra != "" {
		args = append(args, b.Revision, b.Revision)
	}
	if op.State != "preview" && op.LeaseEpoch != b.LeaseEpoch {
		return ErrExecutionLease
	}
	if next == "applying" || next == "committed" && op.State != "needs_reconciliation" {
		extra += ` AND EXISTS(SELECT 1 FROM execution_bindings b WHERE b.id=execution_operations.binding_id AND (b.state='leased' AND b.lease_purpose=execution_operations.action AND b.lease_expires_at>unixepoch('subsec')*1000 OR execution_operations.action IN ('create','switch','reconcile') AND b.state IN ('preparing','ready','retained','quarantined')) AND b.project_binding_revision=coalesce((SELECT binding_revision FROM project_permissions WHERE project_id=b.project_id),0))
        AND NOT EXISTS(SELECT 1 FROM execution_repository_leases l WHERE l.operation_id=execution_operations.id AND l.expires_at<=unixepoch('subsec')*1000)`
	}
	res, err := s.db.ExecContext(ctx, `UPDATE execution_operations SET state=?,request_id=nullif(?,''),result_json=?,error_code=?,expected_revision=?,lease_epoch=?,updated_at=? WHERE id=? AND binding_id=? AND generation=? AND state=? AND request_digest=? AND expected_revision=? AND lease_epoch=? AND (request_id IS NULL OR request_id=?) AND EXISTS(SELECT 1 FROM execution_bindings WHERE `+bindingCAS+`)`+extra, args...)
	return executionOne(res, err, ErrExecutionLease)
}

type RepositoryLease struct {
	RepositoryIdentity, OperationID string
	Epoch, Revision, ExpiresAt      int64
}

func (s *Store) AcquireRepositoryLease(ctx context.Context, operation string, ttl time.Duration) (RepositoryLease, error) {
	return acquireRepositoryLease(ctx, s.db, operation, ttl)
}
func acquireRepositoryLease(ctx context.Context, db rowQuerier, operation string, ttl time.Duration) (RepositoryLease, error) {
	var l RepositoryLease
	if ttl < time.Millisecond {
		return l, ErrExecutionLease
	}
	err := db.QueryRowContext(ctx, `INSERT INTO execution_repository_leases(repository_identity,operation_id,lease_epoch,revision,expires_at)
 SELECT b.repository_identity,o.id,1,1,? FROM execution_bindings b JOIN execution_operations o ON b.id=o.binding_id WHERE o.id=? AND o.state IN ('preparing','applying','needs_reconciliation')
 ON CONFLICT(repository_identity) DO UPDATE SET operation_id=excluded.operation_id,lease_epoch=lease_epoch+1,revision=revision+1,expires_at=excluded.expires_at WHERE operation_id IS NULL RETURNING repository_identity,operation_id,lease_epoch,revision,expires_at`, time.Now().Add(ttl).UnixMilli(), operation).Scan(&l.RepositoryIdentity, &l.OperationID, &l.Epoch, &l.Revision, &l.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrExecutionBusy
	}
	return l, err
}
func (s *Store) RepositoryLease(ctx context.Context, identity string) (RepositoryLease, error) {
	var l RepositoryLease
	err := s.db.QueryRowContext(ctx, `SELECT repository_identity,operation_id,lease_epoch,revision,expires_at FROM execution_repository_leases WHERE repository_identity=? AND operation_id IS NOT NULL`, identity).Scan(&l.RepositoryIdentity, &l.OperationID, &l.Epoch, &l.Revision, &l.ExpiresAt)
	return l, err
}
func (s *Store) RenewRepositoryLease(ctx context.Context, l RepositoryLease, ttl time.Duration) error {
	if ttl < time.Millisecond {
		return ErrExecutionLease
	}
	res, err := s.db.ExecContext(ctx, `UPDATE execution_repository_leases SET revision=revision+1,expires_at=? WHERE repository_identity=? AND operation_id=? AND lease_epoch=? AND revision=? AND expires_at>unixepoch('subsec')*1000`, time.Now().Add(ttl).UnixMilli(), l.RepositoryIdentity, l.OperationID, l.Epoch, l.Revision)
	return executionOne(res, err, ErrExecutionLease)
}
func (s *Store) ReleaseRepositoryLease(ctx context.Context, l RepositoryLease) error {
	res, err := s.db.ExecContext(ctx, `UPDATE execution_repository_leases SET operation_id=NULL,revision=revision+1,expires_at=0 WHERE repository_identity=? AND operation_id=? AND lease_epoch=? AND revision=? AND EXISTS(SELECT 1 FROM execution_operations o WHERE o.id=operation_id AND o.state IN ('committed','rejected'))`, l.RepositoryIdentity, l.OperationID, l.Epoch, l.Revision)
	return executionOne(res, err, ErrExecutionLease)
}
