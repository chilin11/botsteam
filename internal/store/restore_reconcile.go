package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

func (s *Store) PendingRestore(ctx context.Context, project string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM restore_operations WHERE project_id=? AND state IN ('preparing','prepared','applying','needs_reconciliation') LIMIT 1`, project).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// Called only while holding the exclusive publication gate, after its writer
// has stopped. A lost commit response must never demote a committed operation.
func (s *Store) InterruptRestore(ctx context.Context, id string) (RestoreOperation, error) {
	_, err := s.db.ExecContext(ctx, `UPDATE restore_operations SET state=CASE WHEN state='applying' THEN 'needs_reconciliation' ELSE 'rejected' END,reason='operation_status_unknown' WHERE id=? AND state IN ('preparing','prepared','applying')`, id)
	if err != nil {
		return RestoreOperation{}, err
	}
	return s.RestoreOperation(ctx, id, false)
}

type RestoreComparison struct {
	Path            string `json:"path"`
	Status          string `json:"status"`
	OriginalHash    string `json:"original_sha256"`
	TargetHash      string `json:"target_sha256"`
	CurrentHash     string `json:"current_sha256"`
	OriginalExists  bool   `json:"original_exists"`
	TargetExists    bool   `json:"target_exists"`
	CurrentExists   bool   `json:"current_exists"`
	CurrentMode     uint32 `json:"current_mode"`
	Preservation    string `json:"preservation,omitempty"`
	UnconfirmedHash string `json:"unconfirmed_sha256,omitempty"`
	PreservedObject string `json:"preserved_object,omitempty"`
	PreservedHash   string `json:"preserved_sha256,omitempty"`
}

var ErrReconciliationChanged = errors.New("reconciliation changed or expired")

func (s *Store) ReconcileRestore(ctx context.Context, o RestoreOperation, id string, files []RestoreComparison, confirm bool) error {
	return s.ReconcileBoundRestore(ctx, o, id, files, confirm, nil, "")
}
func (s *Store) ReconcileBoundRestore(ctx context.Context, o RestoreOperation, id string, files []RestoreComparison, confirm bool, b *core.ExecutionBinding, head string) error {
	if id == "" || len(files) == 0 {
		return ErrReconciliationChanged
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var result sql.Result
	if !confirm {
		result, err = tx.ExecContext(ctx, `INSERT INTO restore_reconciliations(id,operation_id,report,created_at) SELECT ?,id,?,? FROM restore_operations WHERE id=? AND state='needs_reconciliation' AND manifest=? AND identity=?`, id, string(raw), now.Unix(), o.ID, o.Manifest, o.Identity)
	} else {
		result, err = tx.ExecContext(ctx, `UPDATE restore_reconciliations SET confirmed=1 WHERE id=? AND operation_id=? AND confirmed=0 AND report=? AND created_at>? AND rowid=(SELECT max(rowid) FROM restore_reconciliations WHERE operation_id=?)`, id, o.ID, string(raw), now.Unix()-300, o.ID)
	}
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrReconciliationChanged
	}
	if confirm {
		appliedPaths, notApplied, external := []string{}, []string{}, []string{}
		for _, f := range files {
			switch f.Status {
			case "applied":
				appliedPaths = append(appliedPaths, f.Path)
			case "not_applied":
				notApplied = append(notApplied, f.Path)
			case "externally_modified":
				external = append(external, f.Path)
			default:
				return ErrReconciliationChanged
			}
		}
		applied := len(appliedPaths)
		result, err = tx.ExecContext(ctx, `UPDATE restore_operations SET state='reconciled',applied=?,reason='user_confirmed_current_files' WHERE id=? AND state='needs_reconciliation' AND identity=? AND manifest=? AND project_id=? AND task_id=?`, applied, o.ID, o.Identity, o.Manifest, o.ProjectID, o.TaskID)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return ErrReconciliationChanged
		}
		payload, _ := json.Marshal(map[string]any{"operation_id": o.ID, "reconciliation_id": id,
			"paths": appliedPaths, "applied": applied, "evidence_invalidated": true,
			"applied_paths": appliedPaths, "not_applied_paths": notApplied, "externally_modified_paths": external,
		})
		if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,'','restore_reconciled',?,?)`, o.TaskID, string(payload), now); err != nil {
			return err
		}
		if b != nil {
			if !validExecutionOID(head) || b.WorktreeIdentity != o.Identity || b.ProjectID != o.ProjectID || b.LeasePurpose != "restore" {
				return ErrExecutionChanged
			}
			res, err := tx.ExecContext(ctx, `UPDATE execution_bindings SET state='retained',lease_owner='',lease_purpose='',lease_expires_at=NULL,observed_head=?,workspace_rev=workspace_rev+1,last_error_code='',revision=revision+1,updated_at=? WHERE `+bindingCAS+` AND (state='quarantined' OR (state='leased' AND lease_expires_at>unixepoch('subsec')*1000)) AND lease_purpose='restore' AND worktree_identity=? AND `+projectCurrent+` AND `+noActiveRuns+` AND `+noActiveOperations+` AND EXISTS(SELECT 1 FROM task_execution t JOIN conversation_execution c ON c.binding_id=t.binding_id AND c.generation=t.generation AND c.revision=t.selection_revision WHERE t.task_id=? AND t.binding_id=execution_bindings.id AND t.generation=execution_bindings.generation)`, head, now.UnixMilli(), b.ID, b.Generation, b.Revision, b.LeaseEpoch, b.LeaseOwner, o.Identity, o.TaskID)
			if err = executionOne(res, err, ErrExecutionChanged); err != nil {
				return err
			}
		}
		return s.commitEvents(ctx, tx, o.TaskID)
	}
	return tx.Commit()
}
