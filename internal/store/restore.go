package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

func (s *Store) migrateRestore(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS turn_boundaries(task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,stage TEXT NOT NULL,tree_oid TEXT NOT NULL,binding INTEGER NOT NULL,identity TEXT NOT NULL,head TEXT NOT NULL,idx TEXT NOT NULL,PRIMARY KEY(task_id,stage));
 CREATE TABLE IF NOT EXISTS native_publications(seq INTEGER PRIMARY KEY,root_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,run_id TEXT NOT NULL,path TEXT NOT NULL,before_hash TEXT NOT NULL,after_hash TEXT NOT NULL,before_exists INTEGER NOT NULL,after_exists INTEGER NOT NULL,mode INTEGER NOT NULL,published INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX IF NOT EXISTS ix_native_root ON native_publications(root_id,path,seq);
 CREATE TABLE IF NOT EXISTS retained_files(object_id TEXT PRIMARY KEY,operation_id TEXT NOT NULL,native_seq INTEGER NOT NULL,path TEXT NOT NULL,created_at DATETIME NOT NULL);
 CREATE INDEX IF NOT EXISTS ix_retained_operation ON retained_files(operation_id);
 CREATE TABLE IF NOT EXISTS managed_restore_roots(identity TEXT PRIMARY KEY,owner TEXT NOT NULL,scope TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS restore_operations(id TEXT PRIMARY KEY,request_id TEXT UNIQUE,project_id TEXT NOT NULL,task_id TEXT NOT NULL,identity TEXT NOT NULL,manifest TEXT NOT NULL,state TEXT NOT NULL,applied INTEGER NOT NULL DEFAULT 0,reason TEXT NOT NULL DEFAULT '',expires INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS restore_reconciliations(id TEXT PRIMARY KEY,operation_id TEXT NOT NULL REFERENCES restore_operations(id),report TEXT NOT NULL,created_at INTEGER NOT NULL,confirmed INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX IF NOT EXISTS ix_restore_reconcile_op ON restore_reconciliations(operation_id);
 CREATE INDEX IF NOT EXISTS ix_restore_project ON restore_operations(project_id,state);
 CREATE UNIQUE INDEX IF NOT EXISTS ix_restore_busy ON restore_operations(identity) WHERE state IN ('preparing','prepared','applying','needs_reconciliation');`)
	return err
}

type TurnBoundary struct {
	Tree, Identity, Head, Index string
	Binding                     int64
}

func (s *Store) SaveTurnBoundary(ctx context.Context, id, stage string, b TurnBoundary) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO turn_boundaries(task_id,stage,tree_oid,binding,identity,head,idx) VALUES(?,?,?,?,?,?,?)`, id, stage, b.Tree, b.Binding, b.Identity, b.Head, b.Index)
	return err
}
func (s *Store) TurnBoundaries(ctx context.Context, id string) (TurnBoundary, TurnBoundary, error) {
	var a, b TurnBoundary
	err := s.db.QueryRowContext(ctx, `SELECT a.tree_oid,a.binding,a.identity,a.head,a.idx,b.tree_oid,b.binding,b.identity,b.head,b.idx FROM turn_boundaries a JOIN turn_boundaries b ON b.task_id=a.task_id WHERE a.task_id=? AND a.stage='before' AND b.stage='after'`, id).Scan(&a.Tree, &a.Binding, &a.Identity, &a.Head, &a.Index, &b.Tree, &b.Binding, &b.Identity, &b.Head, &b.Index)
	return a, b, err
}

type NativePublication struct {
	TaskID, RunID, Path                  string
	BeforeRawSHA256, AfterRawSHA256      string
	BeforeExists, AfterExists, Published bool
	Mode                                 uint32
}

// An unconfirmed intent breaks the chain even if a later edit happened to
// produce the same bytes. Never retry a workspace write on receipt failure.
func (s *Store) BeginNativePublication(ctx context.Context, project, employee string, n NativePublication) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO native_publications(root_id,task_id,run_id,path,before_hash,after_hash,before_exists,after_exists,mode)
 SELECT p.id,t.id,r.id,?,?,?,?,?,? FROM tasks t JOIN tasks p ON p.id=CASE WHEN t.parent_id='' THEN t.id ELSE t.parent_id END AND p.project_id=t.project_id AND p.parent_id='' AND p.conversation_id=t.conversation_id JOIN runs r ON r.task_id=t.id AND r.employee_id=t.assigned_employee_id
 WHERE t.id=? AND t.project_id=? AND t.assigned_employee_id=? AND t.status='running' AND r.id=? AND r.finished_at IS NULL AND r.status IN ('starting','running')`, n.Path, n.BeforeRawSHA256, n.AfterRawSHA256, n.BeforeExists, n.AfterExists, n.Mode, n.TaskID, project, employee, n.RunID)
	if err != nil {
		return 0, err
	}
	if count, err := res.RowsAffected(); err != nil || count != 1 {
		return 0, sql.ErrNoRows
	}
	return res.LastInsertId()
}
func (s *Store) ConfirmNativePublication(ctx context.Context, seq int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE native_publications SET published=1 WHERE seq=?`, seq)
	return err
}
func (s *Store) NativePublications(ctx context.Context, id string) (map[string][]NativePublication, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id,run_id,path,before_hash,after_hash,before_exists,after_exists,mode,published FROM native_publications WHERE root_id=? ORDER BY seq LIMIT 4097`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]NativePublication{}
	for i := 0; rows.Next(); i++ {
		if i >= 4096 {
			return nil, errors.New("publication limit")
		}
		var n NativePublication
		if err := rows.Scan(&n.TaskID, &n.RunID, &n.Path, &n.BeforeRawSHA256, &n.AfterRawSHA256, &n.BeforeExists, &n.AfterExists, &n.Mode, &n.Published); err != nil {
			return nil, err
		}
		out[n.Path] = append(out[n.Path], n)
	}
	return out, rows.Err()
}
func (s *Store) RegisterManagedRoot(ctx context.Context, identity, owner, scope string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO managed_restore_roots VALUES(?,?,?)`, identity, owner, scope)
	return err
}
func (s *Store) ManagedRoot(ctx context.Context, identity string) (owner, scope string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT owner,scope FROM managed_restore_roots WHERE identity=?`, identity).Scan(&owner, &scope)
	return
}

type RestoreOperation struct {
	Report    []RestoreComparison `json:"-"`
	ID        string              `json:"operation_id"`
	RequestID string              `json:"request_id,omitempty"`
	ProjectID string              `json:"project_id"`
	TaskID    string              `json:"task_id"`
	Identity  string              `json:"-"`
	Manifest  string              `json:"-"`
	State     string              `json:"state"`
	Applied   int                 `json:"applied"`
	Reason    string              `json:"reason,omitempty"`
}

func (s *Store) SaveRestorePreview(ctx context.Context, o RestoreOperation) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM restore_operations WHERE state='preview' AND expires<=?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO restore_operations(id,project_id,task_id,identity,manifest,state,expires) VALUES(?,?,?,?,?,'preview',?)`, o.ID, o.ProjectID, o.TaskID, o.Identity, o.Manifest, time.Now().Add(5*time.Minute).Unix())
	return err
}
func (s *Store) RestoreOperation(ctx context.Context, id string, byRequest bool) (RestoreOperation, error) {
	var o RestoreOperation
	column := "id"
	if byRequest {
		column = "request_id"
	}
	err := s.db.QueryRowContext(ctx, `SELECT id,coalesce(request_id,''),project_id,task_id,identity,manifest,state,applied,reason FROM restore_operations WHERE `+column+`=?`, id).Scan(&o.ID, &o.RequestID, &o.ProjectID, &o.TaskID, &o.Identity, &o.Manifest, &o.State, &o.Applied, &o.Reason)
	if err == nil && o.State == "reconciled" {
		var raw []byte
		err = s.db.QueryRowContext(ctx, `SELECT report FROM restore_reconciliations WHERE operation_id=? AND confirmed=1`, o.ID).Scan(&raw)
		if err == nil {
			err = json.Unmarshal(raw, &o.Report)
		}
	}
	return o, err
}
func (s *Store) ClaimRestore(ctx context.Context, o RestoreOperation) error {
	res, err := s.db.ExecContext(ctx, `UPDATE restore_operations SET request_id=?,state='preparing' WHERE id=? AND state='preview' AND expires>?
 AND NOT EXISTS(SELECT 1 FROM tasks WHERE project_id=restore_operations.project_id AND status IN ('pending','running'))
 AND NOT EXISTS(SELECT 1 FROM command_jobs j WHERE j.project_id=restore_operations.project_id AND (j.state IN ('foreground','background') OR (`+commandJobNeedsCleanupAck+`)))`, o.RequestID, o.ID, time.Now().Unix())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("stale restore preview")
	}
	return nil
}
func (s *Store) AdvanceRestore(ctx context.Context, o RestoreOperation, from string, event any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE restore_operations SET state=?,applied=?,reason=? WHERE id=? AND state=? AND request_id=?`, o.State, o.Applied, o.Reason, o.ID, from, o.RequestID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("restore operation changed")
	}
	if event != nil {
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,'','turn_restored',?,?)`, o.TaskID, string(raw), time.Now().UTC()); err != nil {
			return err
		}
		return s.commitEvents(ctx, tx, o.TaskID)
	}
	return tx.Commit()
}
func (s *Store) RestoreBusy(ctx context.Context, identity string) (bool, error) {
	var busy bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM restore_operations WHERE identity=? AND state IN ('preparing','prepared','applying','needs_reconciliation'))`, identity).Scan(&busy)
	return busy, err
}

func (s *Store) RestoreActive(ctx context.Context, project string) (bool, error) {
	var active bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t WHERE t.project_id=? AND (t.status IN ('pending','running') OR EXISTS(SELECT 1 FROM runs r WHERE r.task_id=t.id AND r.status IN ('starting','running') AND r.finished_at IS NULL)))`, project).Scan(&active)
	return active, err
}

// UntrackedToolEffect is shared by the live observer and historical checks.
// Legacy GenerateImages receipts omitted output_path, so absence of an
// explicit no-output observation cannot certify that they were chat-only.
func UntrackedToolEffect(tool, action string, fileOutput *bool) bool {
	switch tool {
	case "", "bash", "powershell", "computer_action", "computer_use", "ComputerUse", "plugin_call":
		return true
	case "preview_service":
		return action != "status" && action != "stop"
	case "GenerateImages":
		return fileOutput == nil || *fileOutput
	}
	return strings.HasPrefix(strings.ToLower(tool), "mcp")
}

func (s *Store) HasUnsafeEffects(ctx context.Context, root string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var unsafe bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t WHERE (t.id=? OR t.parent_id=?) AND (
 EXISTS(SELECT 1 FROM command_jobs j WHERE j.task_id=t.id) OR
 (t.status NOT IN ('pending','running') AND t.read_only=0 AND t.kind<>'review' AND NOT EXISTS(
 SELECT 1 FROM events e JOIN handoffs h ON h.task_id=e.task_id WHERE e.task_id=t.id AND e.type='delivery_version' AND CASE WHEN json_valid(e.payload) THEN json_extract(e.payload,'$.handoff_revision')=h.revision AND json_extract(e.payload,'$.source')='post_tool_observation' END))))`, root, root).Scan(&unsafe)
	if err != nil || unsafe {
		return unsafe, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.type,e.payload FROM tasks t JOIN events e ON e.task_id=t.id WHERE (t.id=? OR t.parent_id=?) AND e.type IN ('delivery_version','tool_execution_start','tool_execution_end')`, root, root)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var raw []byte
		if err := rows.Scan(&kind, &raw); err != nil {
			return false, err
		}
		if kind == "delivery_version" {
			var v DeliveryVersion
			if json.Unmarshal(raw, &v) != nil || v.EffectScope != "native_files" || !v.PathsComplete {
				return true, nil
			}
			continue
		}
		var ev struct {
			ToolName        string
			PathsIncomplete bool
			FileOutput      *bool
			Args            struct{ Action string }
		}
		if json.Unmarshal(raw, &ev) != nil || ev.PathsIncomplete || UntrackedToolEffect(ev.ToolName, ev.Args.Action, ev.FileOutput) {
			return true, nil
		}
	}
	return false, rows.Err()
}
func (s *Store) ManagedRootProtected(ctx context.Context, owner, scope string) (bool, error) {
	var busy bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_restore_roots m JOIN restore_operations r ON r.identity=m.identity WHERE m.owner=? AND m.scope=? AND r.state NOT IN ('preview','rejected'))`, owner, scope).Scan(&busy)
	return busy, err
}

func (s *Store) RestoreRevision(ctx context.Context, identity string) (int64, error) {
	var revision int64
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM restore_operations WHERE identity=? AND state IN ('committed','reconciled')`, identity).Scan(&revision)
	return revision, err
}
func (s *Store) RecoveryConsumed(ctx context.Context, id string) (bool, error) {
	var used bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM restore_operations WHERE state='committed' AND json_extract(manifest,'$.recovery_id')=?)`, id).Scan(&used)
	return used, err
}
