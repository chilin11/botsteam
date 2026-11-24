package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestEmployeeEnabledMigrationAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roles.db")
	open := func() *Store {
		t.Helper()
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	// Simulate a database predating the opt-out flag with both kinds of legacy profiles.
	if _, err := s.db.Exec(`ALTER TABLE employees DROP COLUMN disabled;
		UPDATE employees SET provider_id='p', model_id='m' WHERE id='bot_leader';
		UPDATE employees SET provider_id='default', model_id='claude-sonnet-4' WHERE id='bot_frontend'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open()
	ctx := context.Background()
	list, err := s.ListEmployees(ctx)
	if err != nil || len(list) == 0 {
		t.Fatalf("migrated roster: %+v, %v", list, err)
	}
	for _, emp := range list {
		want := emp.ID == "bot_leader"
		if emp.Disabled || emp.HasConfiguredModel() != want || emp.IsEnabled() != want {
			t.Fatalf("wrong migrated availability: %+v", emp)
		}
	}
	leader, err := s.GetEmployee(ctx, "bot_leader")
	if err != nil || !leader.IsEnabled() {
		t.Fatalf("migrated leader: %+v %v", leader, err)
	}
	leader.Disabled = true
	if err := s.UpsertEmployee(ctx, leader); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open()
	defer s.Close()
	leader, err = s.GetEmployee(ctx, "bot_leader")
	if err != nil || !leader.HasConfiguredModel() || !leader.Disabled || leader.IsEnabled() || leader.ProviderID != "p" || leader.ModelID != "m" {
		t.Fatalf("manual disable not preserved: %+v %v", leader, err)
	}
}
