package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

// An existing database with the old NOT NULL skills table keeps every row,
// revision and id after the scope migration, and its active state.
func TestSkillScopeMigrationPreservesExistingSkills(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	k := &core.Skill{ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", Name: "legacy-flow", Description: "Legacy", Body: "v1", Active: true}
	if err = s.SaveSkill(ctx, k); err != nil {
		t.Fatal(err)
	}
	k.Body, k.Active = "v2", false
	if err = s.SaveSkill(ctx, k); err != nil {
		t.Fatal(err)
	}
	// Downgrade the table to the pre-scope schema, as an older app wrote it.
	for _, stmt := range []string{
		`PRAGMA foreign_keys=OFF`,
		`CREATE TABLE skills_old (id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id), employee_id TEXT NOT NULL REFERENCES employees(id), name TEXT NOT NULL, description TEXT NOT NULL, body TEXT NOT NULL, revision INTEGER NOT NULL, active INTEGER NOT NULL, created_at DATETIME NOT NULL, updated_at DATETIME NOT NULL, UNIQUE(project_id,employee_id,name))`,
		`INSERT INTO skills_old SELECT * FROM skills`,
		`DROP TABLE skills`,
		`ALTER TABLE skills_old RENAME TO skills`,
	} {
		if _, err = s.db.Exec(stmt); err != nil {
			t.Fatal(stmt, err)
		}
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var notNull int
	if err = s.db.QueryRow(`SELECT "notnull" FROM pragma_table_info('skills') WHERE name='project_id'`).Scan(&notNull); err != nil || notNull != 0 {
		t.Fatalf("migration did not relax project scope: %d %v", notNull, err)
	}
	got, err := s.GetSkillByID(ctx, k.ID)
	if err != nil || got == nil || got.Body != "v2" || got.Revision != 2 || got.Active {
		t.Fatalf("migrated skill changed: %+v %v", got, err)
	}
	if first, err := s.GetSkillRevision(ctx, k.ID, 1); err != nil || first.Body != "v1" {
		t.Fatalf("revision history lost: %+v %v", first, err)
	}
	var fk int
	if err = s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign keys must be enforced again after migration: %d %v", fk, err)
	}
}

func TestSkillScopePrecedenceVisibilityAndCatalog(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	save := func(project, bot, name, body string) {
		t.Helper()
		if err := s.SaveSkill(ctx, &core.Skill{ProjectID: project, EmployeeID: bot, Name: name, Description: "Use for " + name, Body: body, Active: true}); err != nil {
			t.Fatal(err)
		}
	}
	other := "proj_other"
	if _, err := s.db.Exec(`INSERT INTO projects SELECT ?,name,root_path,mode,default_employee_id,leader_employee_id,settings_json,created_at,updated_at,workspace_json FROM projects WHERE id='proj_botsteam'`, other); err != nil {
		t.Fatal(err)
	}
	save("", "", "deploy", "global")
	save("", "bot_frontend", "deploy", "bot-everywhere")
	save("proj_botsteam", "", "deploy", "project-team")
	save("proj_botsteam", "bot_frontend", "deploy", "own")
	for _, c := range []struct{ project, bot, want string }{
		{"proj_botsteam", "bot_frontend", "own"},
		{"proj_botsteam", "bot_backend_senior", "project-team"},
		{other, "bot_frontend", "bot-everywhere"},
		{other, "bot_backend_senior", "global"},
	} {
		got, err := s.GetSkill(ctx, c.project, c.bot, "deploy")
		if err != nil || got == nil || got.Body != c.want {
			t.Fatalf("%s/%s resolved %+v %v, want %s", c.project, c.bot, got, err, c.want)
		}
		found, err := s.SearchSkills(ctx, c.project, c.bot, "deploy")
		if err != nil || len(found) != 1 {
			t.Fatalf("search must return one resolved skill per name: %+v %v", found, err)
		}
	}
	// Another project's skills never leak; disabling hides from runtime only.
	save(other, "", "private-runbook", "other project")
	if got, _ := s.GetSkill(ctx, "proj_botsteam", "bot_frontend", "private-runbook"); got != nil {
		t.Fatal("another project's skill is visible")
	}
	own, _ := s.GetSkill(ctx, "proj_botsteam", "bot_frontend", "deploy")
	own.Active = false
	if err := s.UpdateSkill(ctx, own); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSkill(ctx, "proj_botsteam", "bot_frontend", "deploy"); got == nil || got.Body != "project-team" {
		t.Fatalf("disabled own skill must fall back to the next scope: %+v", got)
	}
	// Moving a skill into an occupied scope/name conflicts instead of overwriting.
	own.ProjectID, own.EmployeeID, own.Active = "", "", true
	if err := s.UpdateSkill(ctx, own); err != ErrSkillConflict {
		t.Fatalf("scope collision must conflict: %v", err)
	}
	// The startup catalog is bounded by count and bytes and flags truncation.
	for i := 0; i < 30; i++ {
		save("proj_botsteam", "", fmt.Sprintf("bulk-%02d", i), strings.Repeat("x", 10))
	}
	catalog, truncated, err := s.SkillCatalog(ctx, "proj_botsteam", "bot_frontend", 20, 4096)
	if err != nil || len(catalog) != 20 || !truncated {
		t.Fatalf("catalog bounds: %d %t %v", len(catalog), truncated, err)
	}
	for _, item := range catalog {
		if item.Scope == "" || item.Name == "" {
			t.Fatalf("catalog entry lacks scope/name: %+v", item)
		}
	}
	small, truncated, _ := s.SkillCatalog(ctx, "proj_botsteam", "bot_frontend", 50, 300)
	if !truncated || len(small) == 0 || len(small) > 3 {
		t.Fatalf("byte bound not applied: %d %t", len(small), truncated)
	}
	// Runtime saves always stay private to the calling project and Bot.
	if err := s.SaveRuntimeSkill(ctx, &core.Skill{Name: "x-flow", Description: "d", Body: "b"}); err == nil {
		t.Fatal("runtime save without owners must fail")
	}
	// Spec-compliant names only.
	for _, bad := range []string{"-lead", "trail-", "two--dash", "Upper"} {
		if err := ValidateSkill(&core.Skill{Name: bad, Description: "d", Body: "b"}); err == nil {
			t.Fatalf("invalid name %q accepted", bad)
		}
	}
	if err := ValidateSkill(&core.Skill{Name: "ok-name", Description: strings.Repeat("长", 1024), Body: "b"}); err != nil {
		t.Fatalf("1024-character description rejected: %v", err)
	}
	var count int
	_ = s.db.QueryRow(`SELECT count(*) FROM skills WHERE project_id IS NULL`).Scan(&count)
	if count != 2 {
		t.Fatalf("global skills stored as NULL project: %d", count)
	}
	_ = sql.ErrNoRows
}
