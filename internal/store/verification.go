package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"botsteam/internal/verification"
)

const verificationSchema = `
 CREATE TABLE IF NOT EXISTS verification_evidence (
 id TEXT PRIMARY KEY NOT NULL,
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
 run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
 command_job_id TEXT NOT NULL, call_id TEXT NOT NULL,
 handoff_revision INTEGER NOT NULL CHECK(handoff_revision>=0),
 workspace_identity TEXT NOT NULL,scope_digest TEXT NOT NULL,dependency_digest TEXT NOT NULL,
 environment_digest TEXT NOT NULL,command_digest TEXT NOT NULL,input_digest TEXT NOT NULL,post_input_digest TEXT NOT NULL,
 started_at INTEGER NOT NULL,finished_at INTEGER NOT NULL,exit_code INTEGER,cleanup_confirmed INTEGER NOT NULL,
 outcome TEXT NOT NULL,verdict_source TEXT NOT NULL,reusable INTEGER NOT NULL,invalidation_reason TEXT NOT NULL,
 CHECK(reusable=0 OR (cleanup_confirmed=1 AND exit_code IS 0 AND input_digest=post_input_digest AND invalidation_reason=''))
 );
 CREATE INDEX IF NOT EXISTS ix_verification_delivery ON verification_evidence(project_id,task_id,run_id,handoff_revision,workspace_identity,command_digest,finished_at DESC);
 CREATE INDEX IF NOT EXISTS ix_verification_run ON verification_evidence(run_id,task_id,handoff_revision);
`

const verificationColumns = `id,project_id,task_id,run_id,command_job_id,call_id,handoff_revision,workspace_identity,scope_digest,dependency_digest,environment_digest,command_digest,input_digest,post_input_digest,started_at,finished_at,exit_code,cleanup_confirmed,outcome,verdict_source,reusable,invalidation_reason`

var errVerification = errors.New("invalid verification evidence or delivery binding")

// SaveVerificationEvidence is append-only. Until the handoff exists, stage
// receipts with revision zero and bind them in the delivery transaction.
func (s *Store) SaveVerificationEvidence(ctx context.Context, e verification.Evidence) error {
	if !e.Valid() {
		return errVerification
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `INSERT INTO verification_evidence (`+verificationColumns+`)
 SELECT ?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,? WHERE EXISTS (
 SELECT 1 FROM tasks t JOIN runs r ON r.task_id=t.id WHERE t.project_id=? AND t.id=? AND r.id=?
 AND (?=0 OR EXISTS(SELECT 1 FROM handoffs h WHERE h.task_id=t.id AND h.revision=?)))`,
		e.ID, e.ProjectID, e.TaskID, e.RunID, e.CommandJobID, e.CallID, e.HandoffRevision, e.WorkspaceIdentity, e.ScopeDigest, e.DependencyDigest, e.EnvironmentDigest, e.CommandDigest, e.InputDigest, e.PostInputDigest, e.StartedAt.UnixNano(), e.FinishedAt.UnixNano(), e.ExitCode, e.CleanupConfirmed, e.Outcome, e.VerdictSource, e.Reusable, e.InvalidationReason,
		e.ProjectID, e.TaskID, e.RunID, e.HandoffRevision, e.HandoffRevision)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errVerification
	}
	return nil
}

// BindVerificationRevision runs inside saveDeliveryVersion's transaction after
// saving the handoff. Evidence already bound to a revision is never promoted.
func BindVerificationRevision(ctx context.Context, tx *sql.Tx, taskID, runID string, revision int) error {
	if revision <= 0 || taskID == "" || runID == "" {
		return errVerification
	}
	_, err := tx.ExecContext(ctx, `UPDATE verification_evidence SET handoff_revision=? WHERE task_id=? AND run_id=? AND handoff_revision=0 AND EXISTS(
 SELECT 1 FROM handoffs h JOIN tasks t ON t.id=h.task_id JOIN runs r ON r.task_id=t.id WHERE t.id=? AND t.project_id=verification_evidence.project_id AND r.id=? AND h.revision=?)`, revision, taskID, runID, taskID, runID, revision)
	return err
}

// VerificationEvidence returns at most 32 private receipts for explicitly
// authorized completed tasks. Callers must still Match against fresh snapshots.
func (s *Store) VerificationEvidence(ctx context.Context, projectID string, authorizedTaskIDs []string, reusableOnly bool) ([]verification.Evidence, error) {
	if projectID == "" || len(authorizedTaskIDs) == 0 {
		return nil, nil
	}
	if len(authorizedTaskIDs) > 512 {
		return nil, errVerification
	}
	args := []any{projectID}
	for _, id := range authorizedTaskIDs {
		if id == "" {
			return nil, errVerification
		}
		args = append(args, id)
	}
	filter := ""
	if reusableOnly {
		filter = " AND reusable=1 AND rn=1"
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT `+verificationColumns+` FROM (
 SELECT v.*,row_number() OVER(PARTITION BY v.task_id,v.run_id,v.handoff_revision,v.workspace_identity,v.command_digest ORDER BY v.finished_at DESC,v.rowid DESC) rn
 FROM verification_evidence v JOIN tasks t ON t.id=v.task_id AND t.project_id=v.project_id
 JOIN runs r ON r.id=v.run_id AND r.task_id=t.id
 JOIN handoffs h ON h.task_id=t.id AND h.revision=v.handoff_revision
 WHERE v.project_id=? AND v.task_id IN (?`+strings.Repeat(",?", len(authorizedTaskIDs)-1)+`) AND t.status='completed' AND v.handoff_revision>0
 ) WHERE 1=1`+filter+` ORDER BY finished_at DESC,id LIMIT 32`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []verification.Evidence
	for rows.Next() {
		var e verification.Evidence
		var start, end int64
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.TaskID, &e.RunID, &e.CommandJobID, &e.CallID, &e.HandoffRevision, &e.WorkspaceIdentity, &e.ScopeDigest, &e.DependencyDigest, &e.EnvironmentDigest, &e.CommandDigest, &e.InputDigest, &e.PostInputDigest, &start, &end, &e.ExitCode, &e.CleanupConfirmed, &e.Outcome, &e.VerdictSource, &e.Reusable, &e.InvalidationReason); err != nil {
			return nil, err
		}
		e.StartedAt = time.Unix(0, start).UTC()
		e.FinishedAt = time.Unix(0, end).UTC()
		if !e.Valid() {
			return nil, errVerification
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) InvalidateVerificationEvidence(ctx context.Context, projectID, taskID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE verification_evidence SET reusable=0,outcome='recheck_required',invalidation_reason='invalidated' WHERE project_id=? AND task_id=? AND id=? AND reusable=1`, projectID, taskID, id)
	return err
}

func (s *Store) DeleteVerificationEvidence(ctx context.Context, projectID, taskID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM verification_evidence WHERE project_id=? AND task_id=? AND id=?`, projectID, taskID, id)
	return err
}
