package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

var (
	ErrRelinkInvalidPath  = errors.New("choose a valid absolute project directory")
	ErrRelinkInaccessible = errors.New("project directory is inaccessible or its identity changed")
	ErrRelinkStale        = errors.New("project binding changed; reload before relinking")
	ErrRelinkBusy         = errors.New("project has admitted work, a publication, or unfinished cleanup")
)

type RelinkConflict struct{ ProjectID, Name string }

func (*RelinkConflict) Error() string { return "directory is already bound to another project" }

type RelinkBusyProject struct{ ProjectID string }

func (*RelinkBusyProject) Error() string { return ErrRelinkBusy.Error() }
func (*RelinkBusyProject) Unwrap() error { return ErrRelinkBusy }

// ProjectRelinkTarget is populated only from an OS/helper observation, not JSON.
// LegacyLocalRoot is the server's existing fallback for old empty/dot roots.
type ProjectRelinkTarget struct {
	RootPath        string
	LocalIdentity   os.FileInfo
	Workspace       *core.WorkspaceRef
	LegacyLocalRoot string
}

type ProjectRelinkRequest struct {
	Source                  core.Project
	Target                  ProjectRelinkTarget
	ExpectedBindingRevision int64
	// Only this specific, fenced target may be absorbed. An empty value
	// means a collision always fails; callers must prove external state empty.
	AbsorbableProjectID string
	// Recheck the target's canonical directory and identity. This callback must
	// not call Store or Broker (the single SQLite connection is held here).
	VerifyTarget func() error
}

type ProjectPathChange struct {
	ProjectID         string `json:"project_id"`
	BindingRevision   int64  `json:"binding_revision"`
	AbsorbedProjectID string `json:"absorbed_project_id,omitempty"`
}

type ProjectRelinkResult struct {
	Project           core.Project `json:"project"`
	BindingRevision   int64        `json:"binding_revision"`
	AbsorbedProjectID string       `json:"absorbed_project_id,omitempty"`
}

// MigrateProjectRelink is additive. Call at startup, before accepting project
// opens or relinks. Existing projects are never inferred to be placeholders.
func (s *Store) MigrateProjectRelink(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS project_relink_placeholders (
 project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 initial_update DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS project_path_changes (
 project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
 binding_revision INTEGER NOT NULL,
 absorbed_project_id TEXT NOT NULL DEFAULT ''
);`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// CreateProjectRelinkPlaceholder is insert-only. Use only for a server-generated
// open-directory record with no user-supplied name, ID, mode or Bot/settings.
// The caller holds the same open/relink mutex across duplicate lookup + insert.
func (s *Store) CreateProjectRelinkPlaceholder(ctx context.Context, p *core.Project) error {
	if p == nil || !strings.HasPrefix(p.ID, "proj_") || p.Name == "" || p.Mode != core.ModeLeader ||
		p.DefaultEmployeeID != "bot_backend_senior" || p.LeaderEmployeeID != "bot_leader" ||
		(p.SettingsJSON != "" && p.SettingsJSON != "{}") ||
		(p.Workspace.IsRemote() && p.RootPath != "") || (p.Workspace == nil && !filepath.IsAbs(p.RootPath)) ||
		(p.Workspace != nil && !p.Workspace.IsRemote()) {
		return ErrRelinkInvalidPath
	}
	workspace, err := encodeWorkspace(p.Workspace)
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
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx, `INSERT INTO projects
(id,name,root_path,mode,default_employee_id,leader_employee_id,settings_json,created_at,updated_at,workspace_json)
SELECT ?,?,?,?,?,?,'{}',?,?,? WHERE NOT EXISTS(SELECT 1 FROM deleted_projects WHERE id=?)`,
		p.ID, p.Name, p.RootPath, p.Mode, p.DefaultEmployeeID, p.LeaderEmployeeID, now, now, workspace, p.ID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, ErrHistoryNotFound)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO project_relink_placeholders(project_id,initial_update) VALUES(?,?)`, p.ID, now); err != nil {
		return err
	}
	if p.Workspace.IsRemote() {
		if _, err = tx.ExecContext(ctx, `PRAGMA user_version=3`); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	p.SettingsJSON, p.CreatedAt, p.UpdatedAt = "{}", now, now
	return nil
}

const relinkProjectColumns = `id,name,root_path,mode,default_employee_id,leader_employee_id,settings_json,created_at,updated_at,workspace_json`

func scanRelinkProject(row scanner) (core.Project, error) {
	var p core.Project
	var workspace string
	err := row.Scan(&p.ID, &p.Name, &p.RootPath, &p.Mode, &p.DefaultEmployeeID, &p.LeaderEmployeeID, &p.SettingsJSON, &p.CreatedAt, &p.UpdatedAt, &workspace)
	if err == nil {
		p.Workspace, err = decodeWorkspace(workspace)
	}
	return p, err
}

type relinkQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func relinkCollisions(ctx context.Context, db relinkQueryer, sourceID string, target ProjectRelinkTarget) ([]core.Project, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+relinkProjectColumns+` FROM projects WHERE id<>? ORDER BY id`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var collision []core.Project
	for rows.Next() {
		p, err := scanRelinkProject(rows)
		if err != nil {
			return nil, err
		}
		if core.IsDirectorylessProject(&p) || p.Workspace.IsRemote() != target.Workspace.IsRemote() {
			continue
		}
		if w := target.Workspace; w != nil {
			if p.Workspace.AuthorityID == w.AuthorityID && (p.Workspace.CanonicalRoot == w.CanonicalRoot || p.Workspace.RootIdentity == w.RootIdentity) {
				collision = append(collision, p)
			}
			continue
		}
		root := p.RootPath
		if root == "" || root == "." {
			root = target.LegacyLocalRoot
		}
		info, statErr := os.Stat(root)
		if filepath.Clean(root) == target.RootPath || statErr == nil && target.LocalIdentity != nil && os.SameFile(info, target.LocalIdentity) {
			collision = append(collision, p)
		}
	}
	return collision, rows.Err()
}

// ProjectRelinkCollisions identifies the projects to fence, not permission to
// absorb them. RelinkProject repeats this lookup inside the write transaction.
func (s *Store) ProjectRelinkCollisions(ctx context.Context, sourceID string, target ProjectRelinkTarget) ([]core.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return relinkCollisions(ctx, s.db, sourceID, target)
}

func projectBindingRevision(ctx context.Context, db relinkQueryer, id string) (int64, error) {
	var rev int64
	err := db.QueryRowContext(ctx, `SELECT COALESCE(p.binding_revision,0) FROM projects x LEFT JOIN project_permissions p ON x.id=p.project_id WHERE x.id=?`, id).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrHistoryNotFound
	}
	return rev, err
}

func (s *Store) ProjectBindingRevision(ctx context.Context, id string) (int64, error) {
	return projectBindingRevision(ctx, s.db, id)
}

// LatestProjectPathChange is a committed, project-level invalidation, not a
// task transcript event. Reloading from it works after an app/SSE restart.
func (s *Store) LatestProjectPathChange(ctx context.Context, id string, after int64) (*ProjectPathChange, error) {
	e := ProjectPathChange{ProjectID: id}
	err := s.db.QueryRowContext(ctx, `SELECT binding_revision,absorbed_project_id FROM project_path_changes WHERE project_id=? AND binding_revision>?`, id, after).Scan(&e.BindingRevision, &e.AbsorbedProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &e, err
}

func relinkPermissionRoot(p core.Project, t ProjectRelinkTarget) (string, error) {
	if core.IsDirectorylessProject(&p) || strings.HasPrefix(p.ID, "direct_") {
		return "", ErrRelinkInvalidPath
	}
	if w := t.Workspace; w != nil {
		if !w.IsRemote() || !p.Workspace.IsRemote() || w.AuthorityID != p.Workspace.AuthorityID ||
			w.OS != p.Workspace.OS || w.Arch != p.Workspace.Arch || w.PathFlavor != p.Workspace.PathFlavor ||
			w.Validate() != nil || t.RootPath != "" || t.LocalIdentity != nil {
			return "", ErrRelinkInaccessible
		}
		return permissions.RemoteRootKey(w.AuthorityID, w.RootIdentity), nil
	}
	if p.Workspace.IsRemote() {
		return "", ErrRelinkInaccessible
	}
	if !filepath.IsAbs(t.RootPath) || filepath.Clean(t.RootPath) != t.RootPath || t.LocalIdentity == nil || !t.LocalIdentity.IsDir() {
		return "", ErrRelinkInvalidPath
	}
	return t.RootPath, nil
}

func relinkSourceBusy(ctx context.Context, tx *sql.Tx, id, authority string) (bool, error) {
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM restore_operations WHERE project_id=? AND state IN ('preparing','prepared','applying','needs_reconciliation')) OR
 EXISTS(SELECT 1 FROM tasks WHERE project_id=? AND status IN ('pending','running')) OR
 EXISTS(SELECT 1 FROM runs r JOIN tasks t ON t.id=r.task_id WHERE t.project_id=? AND (r.finished_at IS NULL OR r.status IN ('starting','running'))) OR
 EXISTS(SELECT 1 FROM remote_executions WHERE (project_id=? AND state<>'cleaned') OR (?<>'' AND authority_id=? AND state='unknown'))`, id, id, id, id, authority, authority).Scan(&busy)
	return busy, err
}

func relinkShellEmpty(ctx context.Context, tx *sql.Tx, id string) (bool, error) {
	var empty bool
	err := tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM projects p JOIN project_relink_placeholders h ON h.project_id=p.id
        WHERE p.id=? AND p.updated_at=h.initial_update AND p.settings_json='{}')
 AND NOT EXISTS(SELECT 1 FROM tasks WHERE project_id=?)
 AND NOT EXISTS(SELECT 1 FROM conversations WHERE project_id=?)
 AND NOT EXISTS(SELECT 1 FROM attachments WHERE project_id=?)
 AND NOT EXISTS(SELECT 1 FROM memories WHERE project_id=?)
 AND NOT EXISTS(SELECT 1 FROM project_memory_policy WHERE project_id=?)
 AND NOT EXISTS(SELECT 1 FROM skills WHERE project_id=?)
 AND NOT EXISTS(SELECT 1 FROM loop_jobs WHERE project_id=?)
 AND NOT EXISTS(SELECT 1 FROM project_permissions WHERE project_id=?)
 AND NOT EXISTS(SELECT 1 FROM remote_executions WHERE project_id=?)`, id, id, id, id, id, id, id, id, id, id).Scan(&empty)
	if err != nil || !empty {
		return false, err
	}
	// The notification journal is initialized separately from Store.Open.
	var journal bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='task_notifications')`).Scan(&journal); err != nil || !journal {
		return !journal && err == nil, err
	}
	err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM task_notifications WHERE project_id=?)`, id).Scan(&empty)
	return empty, err
}

// RelinkProject requires the open-directory mutex and an admission fence for
// source/target runtime, publications and extant external project settings.
// Invalidate Broker state only after this method returns a committed result.
func (s *Store) RelinkProject(ctx context.Context, req ProjectRelinkRequest) (*ProjectRelinkResult, error) {
	if req.ExpectedBindingRevision < 0 || req.VerifyTarget == nil {
		return nil, ErrRelinkInvalidPath
	}
	rootKey, err := relinkPermissionRoot(req.Source, req.Target)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p, err := scanRelinkProject(tx.QueryRowContext(ctx, `SELECT `+relinkProjectColumns+` FROM projects WHERE id=?`, req.Source.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrHistoryNotFound
	}
	if err != nil {
		return nil, err
	}
	rev, err := projectBindingRevision(ctx, tx, p.ID)
	if err != nil {
		return nil, err
	}
	if rev != req.ExpectedBindingRevision || p.RootPath != req.Source.RootPath || !p.Workspace.SameTarget(req.Source.Workspace) {
		return nil, ErrRelinkStale
	}
	var authority string
	if p.Workspace.IsRemote() {
		authority = p.Workspace.AuthorityID
	}
	if !p.Workspace.IsRemote() {
		var active bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM execution_bindings WHERE project_id=? AND state<>'removed')`, p.ID).Scan(&active); err != nil {
			return nil, err
		}
		if active {
			return nil, ErrRelinkBusy
		}
	}
	if busy, err := relinkSourceBusy(ctx, tx, p.ID, authority); err != nil {
		return nil, err
	} else if busy {
		return nil, &RelinkBusyProject{ProjectID: p.ID}
	}
	collisions, err := relinkCollisions(ctx, tx, p.ID, req.Target)
	if err != nil {
		return nil, err
	}
	var absorbed string
	if len(collisions) > 0 {
		other := collisions[0]
		conflict := &RelinkConflict{ProjectID: other.ID, Name: other.Name}
		if len(collisions) != 1 || other.ID != req.AbsorbableProjectID {
			return nil, conflict
		}
		if empty, err := relinkShellEmpty(ctx, tx, other.ID); err != nil {
			return nil, err
		} else if !empty {
			return nil, conflict
		}
		absorbed = other.ID
	}
	if err = req.VerifyTarget(); err != nil {
		return nil, err
	}
	// Permissions, the binding and its UI invalidation are one commit. No disk
	// history/file is touched, including when the original path later returns.
	rev, err = RevokeProjectPermissionsTx(ctx, tx, p.ID, rootKey, absorbed)
	if err != nil {
		return nil, err
	}
	if absorbed != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO deleted_projects(id) VALUES(?)`, absorbed); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM projects WHERE id=?`, absorbed); err != nil {
			return nil, err
		}
	}
	workspace, err := encodeWorkspace(req.Target.Workspace)
	if err != nil {
		return nil, err
	}
	p.RootPath, p.Workspace, p.UpdatedAt = req.Target.RootPath, req.Target.Workspace, time.Now().UTC()
	if _, err = tx.ExecContext(ctx, `UPDATE projects SET root_path=?,workspace_json=?,updated_at=? WHERE id=?`, p.RootPath, workspace, p.UpdatedAt, p.ID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM project_relink_placeholders WHERE project_id=?`, p.ID); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO project_path_changes(project_id,binding_revision,absorbed_project_id) VALUES(?,?,?)
 ON CONFLICT(project_id) DO UPDATE SET binding_revision=excluded.binding_revision,absorbed_project_id=excluded.absorbed_project_id`, p.ID, rev, absorbed); err != nil {
		return nil, err
	}
	if err = s.commitMobileHistory(ctx, tx); err != nil {
		return nil, err
	}
	return &ProjectRelinkResult{Project: p, BindingRevision: rev, AbsorbedProjectID: absorbed}, nil
}
