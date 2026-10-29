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

func TestServiceTierEmployeeMigrationAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tiers.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil || emp.ServiceTier != "auto" {
		t.Fatalf("legacy tier: %+v %v", emp, err)
	}
	for _, tier := range []string{"fast", "default", "auto"} {
		emp.ServiceTier = tier
		if err = s.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
		s.Close()
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		emp, err = s.GetEmployee(ctx, emp.ID)
		if err != nil || emp.ServiceTier != tier {
			t.Fatalf("tier lost: %+v %v", emp, err)
		}
		all, err := s.ListEmployees(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, other := range all {
			if other.ID != emp.ID && other.ServiceTier != "auto" {
				t.Fatal("tier leaked to teammate")
			}
		}
	}
	s.Close()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`ALTER TABLE employees DROP COLUMN service_tier`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	emp, err = s.GetEmployee(ctx, emp.ID)
	if err != nil || emp.ServiceTier != "auto" {
		t.Fatalf("migration: %+v %v", emp, err)
	}
}
