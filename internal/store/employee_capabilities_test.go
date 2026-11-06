package store

import (
	"botsteam/internal/core"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestRoleCapabilitiesMigrationAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil || emp == nil || emp.ToolCapabilities != nil {
		t.Fatalf("legacy: %+v %v", emp, err)
	}
	emp.ToolCapabilities = []string{}
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	emp, err = s.GetEmployee(ctx, "bot_frontend")
	if err != nil || emp.ToolCapabilities == nil || len(emp.ToolCapabilities) != 0 {
		t.Fatalf("empty not persisted: %+v %v", emp, err)
	}
	emp.ToolCapabilities = []string{"browser", "shell"}
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	emp, err = s.GetEmployee(ctx, "bot_frontend")
	if err != nil || len(emp.ToolCapabilities) != 2 || emp.ToolCapabilities[0] != "browser" {
		t.Fatalf("selection lost: %+v %v", emp, err)
	}
	s.Close()
	// Simulate an existing installation whose employees table predates this column.
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`ALTER TABLE employees DROP COLUMN tool_capabilities`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	emp, err = s.GetEmployee(ctx, "bot_frontend")
	if err != nil || emp.ToolCapabilities != nil || !core.AllowsToolCapability(emp.ToolCapabilities, "files") {
		t.Fatalf("migration changed legacy behavior: %+v %v", emp, err)
	}
}

// GPT Fast was removed. The legacy employees.service_tier column stays for old
// databases (no destructive migration) but the store neither reads nor writes it.
func TestLegacyServiceTierColumnIsKeptButIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tiers.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err = s.db.Exec(`UPDATE employees SET service_tier = 'fast' WHERE id = 'bot_frontend'`); err != nil {
		t.Fatalf("legacy column missing: %v", err)
	}
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil || emp == nil {
		t.Fatalf("load: %+v %v", emp, err)
	}
	emp.Name = "Renamed"
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	if err = s.UpsertEmployee(ctx, &core.Employee{ID: "bot_new", Name: "New", Role: "backend"}); err != nil {
		t.Fatalf("insert without service_tier: %v", err)
	}
	var old, fresh string
	if err = s.db.QueryRow(`SELECT service_tier FROM employees WHERE id = 'bot_frontend'`).Scan(&old); err != nil || old != "fast" {
		t.Fatalf("historical value must be left untouched: %q %v", old, err)
	}
	if err = s.db.QueryRow(`SELECT service_tier FROM employees WHERE id = 'bot_new'`).Scan(&fresh); err != nil || fresh != "auto" {
		t.Fatalf("new row should take the column default: %q %v", fresh, err)
	}
}
