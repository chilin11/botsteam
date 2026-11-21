package store

import (
	"context"
	"fmt"
)

// migrateSkillScopes lets a skill apply to every project (project_id NULL)
// and/or every Bot (employee_id NULL). SQLite cannot drop NOT NULL in place, so
// the table is rebuilt once, preserving ids, revisions and history.
func (s *Store) migrateSkillScopes() error {
	ctx := context.Background()
	var notNull int
	if err := s.db.QueryRowContext(ctx, `SELECT "notnull" FROM pragma_table_info('skills') WHERE name='project_id'`).Scan(&notNull); err != nil {
		return err
	}
	if notNull == 0 {
		_, err := s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS ux_skills_scope ON skills(ifnull(project_id,''), ifnull(employee_id,''), name)`)
		return err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// The rebuild drops the parent table that skill_revisions references.
	if _, err = conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `PRAGMA foreign_keys=ON`)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before, after int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM skills`).Scan(&before); err != nil {
		return err
	}
	for _, stmt := range []string{
		`CREATE TABLE skills_scoped (id TEXT PRIMARY KEY, project_id TEXT REFERENCES projects(id), employee_id TEXT REFERENCES employees(id), name TEXT NOT NULL, description TEXT NOT NULL, body TEXT NOT NULL, revision INTEGER NOT NULL, active INTEGER NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL)`,
		`INSERT INTO skills_scoped SELECT id,project_id,employee_id,name,description,body,revision,active,created_at,updated_at FROM skills`,
		`DROP TABLE skills`,
		`ALTER TABLE skills_scoped RENAME TO skills`,
		`CREATE UNIQUE INDEX ux_skills_scope ON skills(ifnull(project_id,''), ifnull(employee_id,''), name)`,
	} {
		if _, err = tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("migrate skill scopes: %w", err)
		}
	}
	// Rows are copied verbatim; any pre-existing reference problem elsewhere in
	// the database must not block startup, so verify the copy itself.
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM skills`).Scan(&after); err != nil || after != before {
		return fmt.Errorf("migrate skill scopes: copied %d of %d rows: %v", after, before, err)
	}
	return tx.Commit()
}
