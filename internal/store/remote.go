package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrRemoteQuarantined = errors.New("remote execution cleanup is unconfirmed; the authority remains quarantined")
var ErrRemoteRevision = errors.New("SSH profile changed; reload before saving")

// SSHProfileRecord contains connection configuration only. Credentials are never stored.
type SSHProfileRecord struct {
	ID       string          `json:"id"`
	Revision int             `json:"revision"`
	Config   json.RawMessage `json:"config"`
}

type RemoteExecution struct {
	RunID       string            `json:"run_id"`
	TaskID      string            `json:"task_id"`
	ProjectID   string            `json:"project_id"`
	AuthorityID string            `json:"authority_id"`
	Epoch       string            `json:"epoch"`
	State       string            `json:"state"`
	Workspace   core.WorkspaceRef `json:"workspace"`
	Receipt     json.RawMessage   `json:"receipt,omitempty"`
	UpdatedAt   time.Time         `json:"updated_at"`
	// A legacy cleaned execution may still own an unfinished local Run. It is
	// exposed for receipt-based reconciliation, never treated as fresh work.
	LocalUnsettled bool `json:"local_unsettled,omitempty"`
}

// Additive only: the schema version is raised to 3 when the first remote project
// is saved, so builds that cannot fence remote targets then refuse the database.
func (s *Store) migrateRemote() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`PRAGMA table_info(projects)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var n, notnull, pk int
		var name, typ string
		var value sql.NullString
		if err = rows.Scan(&n, &name, &typ, &notnull, &value, &pk); err != nil {
			rows.Close()
			return err
		}
		found = found || name == "workspace_json"
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !found {
		if _, err = tx.Exec(`ALTER TABLE projects ADD COLUMN workspace_json TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`
CREATE TABLE IF NOT EXISTS ssh_profiles(id TEXT PRIMARY KEY, revision INTEGER NOT NULL, config_json TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS task_workspaces(task_id TEXT PRIMARY KEY REFERENCES tasks(id), workspace_json TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS remote_executions(run_id TEXT PRIMARY KEY REFERENCES runs(id), task_id TEXT NOT NULL REFERENCES tasks(id), project_id TEXT NOT NULL REFERENCES projects(id), authority_id TEXT NOT NULL, epoch TEXT NOT NULL, state TEXT NOT NULL, workspace_json TEXT NOT NULL, receipt_json TEXT NOT NULL DEFAULT '', updated_at DATETIME NOT NULL);
CREATE INDEX IF NOT EXISTS ix_remote_unknown_task ON remote_executions(task_id) WHERE state='unknown';
CREATE INDEX IF NOT EXISTS ix_remote_execution_authority ON remote_executions(authority_id,state);`)
	if err != nil {
		return err
	}
	if err = addRemoteSettledColumn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func encodeWorkspace(w *core.WorkspaceRef) (string, error) {
	if w == nil {
		return "", nil
	}
	if err := w.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(w)
	return string(raw), err
}
func decodeWorkspace(raw string) (*core.WorkspaceRef, error) {
	if raw == "" {
		return nil, nil
	}
	var w core.WorkspaceRef
	if err := json.Unmarshal([]byte(raw), &w); err != nil {
		return nil, errors.New("invalid stored workspace target")
	}
	return &w, w.Validate()
}

// Called inside the task-creation transaction, including all children in one plan.
func freezeTaskWorkspaceTx(ctx context.Context, tx *sql.Tx, t *core.Task) error {
	var raw string
	if t.ParentID != "" {
		err := tx.QueryRowContext(ctx, `SELECT workspace_json FROM task_workspaces WHERE task_id=?`, t.ParentID).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if raw == "" {
		if err := tx.QueryRowContext(ctx, `SELECT workspace_json FROM projects WHERE id=?`, t.ProjectID).Scan(&raw); err != nil {
			return err
		}
	}
	if raw == "" {
		return nil
	}
	w, err := decodeWorkspace(raw)
	if err != nil {
		return err
	}
	if w.IsRemote() {
		if len(t.Attachments) != 0 {
			// Use the model frozen in this transaction. Rejection rolls back
			// the task, new conversation and attachment bindings together.
			var provider string
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(m.selection_json,'$.provider_id'),e.provider_id) FROM employees e LEFT JOIN task_model_snapshots m ON m.task_id=? WHERE e.id=?`, t.ID, t.AssignedEmployeeID).Scan(&provider); err != nil {
				return err
			}
			if core.IsACPProvider(provider) {
				return core.ErrSSHACPAttachments
			}
		}
		var n int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM remote_executions WHERE authority_id=? AND state='unknown'`, w.AuthorityID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrRemoteQuarantined
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO task_workspaces(task_id,workspace_json) VALUES(?,?)`, t.ID, raw)
	return err
}

func (s *Store) TaskWorkspace(ctx context.Context, taskID string) (*core.WorkspaceRef, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT workspace_json FROM task_workspaces WHERE task_id=?`, taskID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeWorkspace(raw)
}

func (s *Store) ListSSHProfiles(ctx context.Context) ([]SSHProfileRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id,revision,config_json FROM ssh_profiles ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []SSHProfileRecord{}
	for rows.Next() {
		var p SSHProfileRecord
		var raw string
		if err = rows.Scan(&p.ID, &p.Revision, &raw); err != nil {
			return nil, err
		}
		p.Config = json.RawMessage(raw)
		list = append(list, p)
	}
	return list, rows.Err()
}
func (s *Store) GetSSHProfile(ctx context.Context, id string) (*SSHProfileRecord, error) {
	profiles, err := s.ListSSHProfiles(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range profiles {
		if p.ID == id {
			return &p, nil
		}
	}
	return nil, nil
}

func (s *Store) SaveSSHProfile(ctx context.Context, p *SSHProfileRecord) error {
	if p == nil || len(p.Config) > 16*1024 {
		return errors.New("bounded SSH profile required")
	}
	// Reject credential fields even if an API caller accidentally passes its form state.
	allowed := map[string]bool{"id": true, "label": true, "hostname": true, "port": true, "user": true, "auth_method": true, "identity_file": true, "os": true, "arch": true, "shell": true, "install_path": true, "sftp_path": true}
	var values map[string]json.RawMessage
	if json.Unmarshal(p.Config, &values) != nil || values == nil {
		return errors.New("invalid SSH profile")
	}
	for key := range values {
		if !allowed[key] {
			return fmt.Errorf("SSH profile field %q is not persistable", key)
		}
	}
	if p.ID == "" {
		p.ID = core.NewID("ssh")
	}
	if len(p.ID) > 128 || strings.ContainsAny(p.ID, "\x00\r\n/\\") {
		return errors.New("invalid SSH profile id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Revision == 0 {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO ssh_profiles(id,revision,config_json) VALUES(?,1,?)`, p.ID, string(p.Config)); err != nil {
			return err
		}
		p.Revision = 1
		return nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE ssh_profiles SET revision=revision+1,config_json=? WHERE id=? AND revision=?`, string(p.Config), p.ID, p.Revision)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrRemoteRevision
	}
	p.Revision++
	return nil
}

func (s *Store) CheckRemoteAvailable(ctx context.Context, authority string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM remote_executions WHERE authority_id=? AND state='unknown'`, authority).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return ErrRemoteQuarantined
	}
	return nil
}
func (s *Store) ReserveRemoteExecution(ctx context.Context, x RemoteExecution) error {
	if x.RunID == "" || x.TaskID == "" || x.ProjectID == "" || x.Epoch == "" || !x.Workspace.IsRemote() || x.AuthorityID != x.Workspace.AuthorityID {
		return errors.New("fenced remote execution target required")
	}
	raw, err := encodeWorkspace(&x.Workspace)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM remote_executions WHERE authority_id=? AND state='unknown'`, x.AuthorityID).Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return ErrRemoteQuarantined
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO remote_executions(run_id,task_id,project_id,authority_id,epoch,state,workspace_json,updated_at) VALUES(?,?,?,?,?,'starting',?,?)`, x.RunID, x.TaskID, x.ProjectID, x.AuthorityID, x.Epoch, raw, time.Now().UTC())
	if err != nil {
		return err
	}
	return tx.Commit()
}

// A lost connection is not a cleanup receipt. Only the supervisor's fenced proof
// (or an audited explicit external-clearance operation) can mark an execution clean.
func (s *Store) SetRemoteExecutionState(ctx context.Context, runID, epoch, state string, receipt json.RawMessage) error {
	if state != "running" && state != "unknown" && state != "cleaned" {
		return errors.New("invalid remote observation state")
	}
	if len(receipt) > 8192 || (len(receipt) > 0 && !json.Valid(receipt)) || (state == "cleaned" && len(receipt) == 0) {
		return errors.New("bounded cleanup proof required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE remote_executions SET state=?,receipt_json=?,updated_at=? WHERE run_id=? AND epoch=? AND state!='cleaned'`, state, string(receipt), time.Now().UTC(), runID, epoch)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("remote execution fence no longer matches")
	}
	return nil
}

// RebindRemoteExecution moves a RUNNING Run's fence to a replacement tool
// session after the previous session's cleanup was confirmed by its helper
// receipt. It must commit before the new session can start any process.
func (s *Store) RebindRemoteExecution(ctx context.Context, runID, oldEpoch, newEpoch string) error {
	if runID == "" || oldEpoch == "" || newEpoch == "" || oldEpoch == newEpoch || len(newEpoch) > 256 {
		return errors.New("distinct remote execution fences required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE remote_executions SET epoch=?,updated_at=? WHERE run_id=? AND epoch=? AND state='running'`, newEpoch, time.Now().UTC(), runID, oldEpoch)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("remote execution fence no longer matches")
	}
	return nil
}

func (s *Store) ListRemoteExecutions(ctx context.Context, authority string) ([]RemoteExecution, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT x.run_id,x.task_id,x.project_id,x.authority_id,x.epoch,x.state,x.workspace_json,x.receipt_json,x.updated_at,r.finished_at IS NULL FROM remote_executions x JOIN runs r ON r.id=x.run_id AND r.task_id=x.task_id WHERE (x.state!='cleaned' OR r.finished_at IS NULL) AND (?='' OR x.authority_id=?) ORDER BY x.updated_at`, authority, authority)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemoteExecution{}
	for rows.Next() {
		var x RemoteExecution
		var raw, receipt string
		if err = rows.Scan(&x.RunID, &x.TaskID, &x.ProjectID, &x.AuthorityID, &x.Epoch, &x.State, &raw, &receipt, &x.UpdatedAt, &x.LocalUnsettled); err != nil {
			return nil, err
		}
		w, e := decodeWorkspace(raw)
		if e != nil || w == nil {
			return nil, errors.New("invalid remote execution target")
		}
		x.Workspace = *w
		if receipt != "" {
			x.Receipt = json.RawMessage(receipt)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) recoverRemoteExecutions(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE remote_executions SET state='unknown',updated_at=? WHERE state IN ('starting','running')`, time.Now().UTC())
	return err
}

// TaskCleanupPhase is a read-only projection. An unresolved remote fence must
// not be presented as a running model, nor converted into a terminal task.
func (s *Store) TaskCleanupPhase(ctx context.Context, taskID string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var phase string
	err := s.db.QueryRowContext(ctx, `WITH RECURSIVE scope(id) AS (
 SELECT id FROM tasks WHERE id=?
 UNION SELECT t.id FROM tasks t JOIN scope p ON t.parent_id=p.id
 WHERE t.project_id=(SELECT project_id FROM tasks WHERE id=?)
) SELECT CASE
 WHEN EXISTS(SELECT 1 FROM remote_executions WHERE task_id=? AND state='unknown') THEN 'cleanup_unknown'
 WHEN EXISTS(SELECT 1 FROM remote_executions x JOIN scope p ON p.id=x.task_id WHERE x.state='unknown') THEN 'waiting_cleanup'
 ELSE '' END`, taskID, taskID, taskID).Scan(&phase)
	return phase, err
}
