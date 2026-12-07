package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"

	"botsteam/internal/permissions"
)

const legacyProjectPermissionsVersion = 1

func (s *Store) migrateProjectPermissions() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS project_permissions (
  project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
  root TEXT NOT NULL,
  capabilities TEXT NOT NULL,
  explicit INTEGER NOT NULL CHECK (explicit IN (0,1)),
  binding_revision INTEGER NOT NULL DEFAULT 0 CHECK (binding_revision >= 0)
);
CREATE TABLE IF NOT EXISTS project_permission_migration (
  version INTEGER PRIMARY KEY
);`)
	return err
}

// ImportProjectPolicies records the initial legacy-file import in the same
// transaction as its rows. Once marked, even an unreadable or edited JSON file
// is no longer consulted. Existing SQLite rows and removed projects win.
func (s *Store) ImportProjectPolicies(ctx context.Context, load func() ([]permissions.Policy, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var present bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM project_permission_migration WHERE version=?)`, legacyProjectPermissionsVersion).Scan(&present); err != nil {
		return err
	}
	if present {
		return tx.Commit()
	}
	rows, err := load()
	if err != nil {
		return err
	}
	for _, row := range rows {
		if !validPermissionRoot(row.Root) || row.ProjectID == "" {
			return errors.New("invalid legacy project permission")
		}
		caps, err := json.Marshal(append([]string{}, row.Capabilities...))
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO project_permissions(project_id,root,capabilities,explicit)
SELECT id,?,?,1 FROM projects WHERE id=? ON CONFLICT(project_id) DO NOTHING`, row.Root, string(caps), row.ProjectID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO project_permission_migration(version) VALUES(?)`, legacyProjectPermissionsVersion); err != nil {
		return err
	}
	return tx.Commit()
}

func validPermissionRoot(root string) bool {
	return filepath.IsAbs(root) || permissions.IsRemoteRootKey(root)
}

func (s *Store) ProjectPolicy(ctx context.Context, projectID string) (permissions.ProjectPolicyRecord, error) {
	row := permissions.ProjectPolicyRecord{Policy: permissions.Policy{ProjectID: projectID, Capabilities: []string{}}}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT root,capabilities,explicit,binding_revision FROM project_permissions WHERE project_id=?`, projectID).Scan(&row.Root, &raw, &row.Explicit, &row.BindingRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return row, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &row.Capabilities)
	}
	return row, err
}

// PutProjectPolicy never changes the binding revision. The write is fenced by
// the epoch even if an old root is later selected again.
func (s *Store) PutProjectPolicy(ctx context.Context, row permissions.ProjectPolicyRecord) error {
	if !validPermissionRoot(row.Root) || row.ProjectID == "" || row.BindingRevision < 0 {
		return errors.New("invalid project permission")
	}
	caps, err := json.Marshal(append([]string{}, row.Capabilities...))
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var root string
	var rev int64
	err = tx.QueryRowContext(ctx, `SELECT root,binding_revision FROM project_permissions WHERE project_id=?`, row.ProjectID).Scan(&root, &rev)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if row.BindingRevision != 0 {
			return permissions.ErrPolicyBindingChanged
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO project_permissions(project_id,root,capabilities,explicit) VALUES(?,?,?,?)`, row.ProjectID, row.Root, string(caps), row.Explicit)
	case err == nil:
		if rev != row.BindingRevision || (rev > 0 && root != row.Root) {
			return permissions.ErrPolicyBindingChanged
		}
		_, err = tx.ExecContext(ctx, `UPDATE project_permissions SET root=?,capabilities=?,explicit=? WHERE project_id=?`, row.Root, string(caps), row.Explicit, row.ProjectID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// RevokeProjectPermissionsTx is the Relink-side operation. Call only inside the
// project-binding write transaction, under the project admission fence. The new
// root gets explicit [] (not inherited defaults) and the returned epoch is the
// binding revision. An optional absorbed project's authorization is removed in
// that same transaction. The broker reads the latest row, so no cached grant can
// survive the commit; do not call the broker while holding this transaction.
func RevokeProjectPermissionsTx(ctx context.Context, tx *sql.Tx, projectID, newRoot, absorbedID string) (int64, error) {
	if projectID == "" || absorbedID == projectID || !validPermissionRoot(newRoot) {
		return 0, errors.New("invalid project permission rebind")
	}
	var rev int64
	err := tx.QueryRowContext(ctx, `INSERT INTO project_permissions(project_id,root,capabilities,explicit,binding_revision) VALUES(?,?,'[]',1,1)
ON CONFLICT(project_id) DO UPDATE SET root=excluded.root,capabilities='[]',explicit=1,binding_revision=project_permissions.binding_revision+1
RETURNING binding_revision`, projectID, newRoot).Scan(&rev)
	if err != nil {
		return 0, err
	}
	if absorbedID != "" {
		if _, err = tx.ExecContext(ctx, `DELETE FROM project_permissions WHERE project_id=?`, absorbedID); err != nil {
			return 0, err
		}
	}
	return rev, nil
}
