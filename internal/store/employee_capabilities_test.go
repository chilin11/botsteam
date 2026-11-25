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

// FastMode persists in the existing employees.service_tier column ("fast" = on,
// "auto" / "default" = off) so existing databases need no schema bump.
func TestEmployeeFastModePersistsInServiceTierColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tiers.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err = s.db.Exec(`UPDATE employees SET service_tier = 'default' WHERE id = 'bot_leader'`); err != nil {
		t.Fatalf("column missing: %v", err)
	}
	leader, err := s.GetEmployee(ctx, "bot_leader")
	if err != nil || leader == nil || leader.FastMode {
		t.Fatalf("legacy default must read as off: %+v %v", leader, err)
	}
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil || emp == nil || emp.FastMode {
		t.Fatalf("initial fast_mode should be false: %+v %v", emp, err)
	}
	emp.FastMode = true
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	if err = s.UpsertEmployee(ctx, &core.Employee{ID: "bot_new", Name: "New", Role: "backend"}); err != nil {
		t.Fatalf("insert default fast_mode: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	reloaded, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil || reloaded == nil || !reloaded.FastMode {
		t.Fatalf("fast_mode did not survive restart: %+v %v", reloaded, err)
	}
	var onVal, offVal string
	if err = s.db.QueryRow(`SELECT service_tier FROM employees WHERE id = 'bot_frontend'`).Scan(&onVal); err != nil || onVal != "fast" {
		t.Fatalf("expected 'fast' stored, got %q %v", onVal, err)
	}
	if err = s.db.QueryRow(`SELECT service_tier FROM employees WHERE id = 'bot_new'`).Scan(&offVal); err != nil || offVal != "auto" {
		t.Fatalf("expected 'auto' stored for off, got %q %v", offVal, err)
	}
	reloaded.FastMode = false
	if err = s.UpsertEmployee(ctx, reloaded); err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow(`SELECT service_tier FROM employees WHERE id = 'bot_frontend'`).Scan(&offVal); err != nil || offVal != "auto" {
		t.Fatalf("expected 'auto' after turning off, got %q %v", offVal, err)
	}
}
