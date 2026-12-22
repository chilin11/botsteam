package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"botsteam/internal/core"
	_ "github.com/mattn/go-sqlite3"
)

func (s *Store) GetProject(ctx context.Context, id string) (*core.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var p core.Project
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, root_path, mode, default_employee_id, leader_employee_id, settings_json, created_at, updated_at, workspace_json
		FROM projects WHERE id = ?
	`, id)
	var workspace string
	err := row.Scan(&p.ID, &p.Name, &p.RootPath, &p.Mode, &p.DefaultEmployeeID, &p.LeaderEmployeeID, &p.SettingsJSON, &p.CreatedAt, &p.UpdatedAt, &workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p.Workspace, err = decodeWorkspace(workspace); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) ListProjects(ctx context.Context) ([]core.Project, error) {
	return s.listProjects(ctx, nil)
}

func (s *Store) ListProjectsWithBindings(ctx context.Context) ([]core.Project, map[string]int64, error) {
	revisions := map[string]int64{}
	projects, err := s.listProjects(ctx, revisions)
	return projects, revisions, err
}

func (s *Store) listProjects(ctx context.Context, revisions map[string]int64) ([]core.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	projection, join := "0", ""
	if revisions != nil {
		projection = "COALESCE(pp.binding_revision,0)"
		join = " LEFT JOIN project_permissions pp ON pp.project_id=p.id"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.name, p.root_path, p.mode, p.default_employee_id, p.leader_employee_id, p.settings_json, p.created_at, p.updated_at, p.workspace_json, `+projection+`
		FROM projects p`+join+`
		ORDER BY max(p.created_at,
			coalesce((SELECT max(c.created_at) FROM conversations c WHERE c.project_id=p.id), ''),
			coalesce((SELECT max(`+taskActivity+`) FROM tasks t WHERE t.project_id=p.id), '')) DESC, p.created_at DESC, p.id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []core.Project
	for rows.Next() {
		var p core.Project
		var workspace string
		var rev int64
		if err := rows.Scan(&p.ID, &p.Name, &p.RootPath, &p.Mode, &p.DefaultEmployeeID, &p.LeaderEmployeeID, &p.SettingsJSON, &p.CreatedAt, &p.UpdatedAt, &workspace, &rev); err != nil {
			return nil, err
		}
		if revisions != nil {
			revisions[p.ID] = rev
		}
		var err error
		if p.Workspace, err = decodeWorkspace(workspace); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) UpsertProject(ctx context.Context, p *core.Project) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var deleted int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM deleted_projects WHERE id=?`, p.ID).Scan(&deleted); err != nil {
		return err
	}
	if deleted != 0 {
		return ErrHistoryNotFound
	}

	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	// A remote target never has a local root fallback, and an existing target is immutable.
	workspace, err := encodeWorkspace(p.Workspace)
	if err != nil {
		return err
	}
	if p.Workspace.IsRemote() && p.RootPath != "" {
		return errors.New("remote project cannot also have a local root")
	}
	var stored string
	switch err = s.db.QueryRowContext(ctx, `SELECT workspace_json FROM projects WHERE id=?`, p.ID).Scan(&stored); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case stored != workspace:
		return errors.New("project execution target is immutable; open the target as a new project")
	}

	if p.Workspace.IsRemote() {
		// Older builds would treat a remote project as a local empty root.
		if _, err = s.db.ExecContext(ctx, `PRAGMA user_version=3`); err != nil {
			return err
		}
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO projects (id, name, root_path, mode, default_employee_id, leader_employee_id, settings_json, created_at, updated_at, workspace_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			root_path = excluded.root_path,
			mode = excluded.mode,
			default_employee_id = excluded.default_employee_id,
			leader_employee_id = excluded.leader_employee_id,
			settings_json = excluded.settings_json,
			updated_at = excluded.updated_at
	`, p.ID, p.Name, p.RootPath, p.Mode, p.DefaultEmployeeID, p.LeaderEmployeeID, p.SettingsJSON, p.CreatedAt, p.UpdatedAt, workspace)
	return err
}
