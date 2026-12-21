package store

import (
	"errors"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
)

// Legacy "fallback Bot" rows convert once into this Bot's own fallback model.
func TestEmployeeFallbackModelMigrationRunsOnce(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "fallback.db")
	open := func() *Store {
		t.Helper()
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	// Rebuild the pre-migration shape: legacy column populated, new columns absent.
	if _, err := s.db.Exec(`
		UPDATE employees SET provider_id='cpa', model_id='gpt-5', service_tier='fast' WHERE id='bot_backend_senior';
		UPDATE employees SET provider_id='claude', model_id='opus' WHERE id='bot_architect';
		UPDATE employees SET provider_id='antigravity-acp', model_id='gemini', instructions='keep me', fallback_employee_id='bot_backend_senior' WHERE id='bot_reviewer';
		UPDATE employees SET provider_id='antigravity-acp', model_id='gemini', fallback_employee_id='bot_architect' WHERE id='bot_researcher';
		UPDATE employees SET provider_id='cpa', model_id='gpt-5', fallback_employee_id='bot_backend_senior' WHERE id='bot_frontend';
		UPDATE employees SET provider_id='cpa', model_id='x', fallback_employee_id='bot_designer' WHERE id='bot_tester';
		ALTER TABLE employees DROP COLUMN fallback_provider_id;
		ALTER TABLE employees DROP COLUMN fallback_model_id;
		ALTER TABLE employees DROP COLUMN fallback_fast_mode;
 ALTER TABLE employees DROP COLUMN fallback_thinking_level;
		DROP TABLE data_migrations;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	get := func(id string) *core.Employee {
		t.Helper()
		e, err := s.GetEmployee(ctx, id)
		if err != nil || e == nil {
			t.Fatalf("get %s: %v", id, err)
		}
		return e
	}
	for id, want := range map[string][3]any{
		"bot_reviewer":   {"cpa", "gpt-5", true},
		"bot_researcher": {"claude", "opus", false},
		"bot_frontend":   {"", "", false}, // target equals own primary
		"bot_tester":     {"", "", false}, // target has no configured model
	} {
		got := get(id)
		if got.FallbackThinkingLevel != "" || got.FallbackProviderID != want[0] || got.FallbackModelID != want[1] || got.FallbackFastMode != want[2] {
			t.Fatalf("%s migrated to %q/%q fast=%t, want %v", id, got.FallbackProviderID, got.FallbackModelID, got.FallbackFastMode, want)
		}
	}
	if get("bot_reviewer").Instructions != "keep me" {
		t.Fatal("migration changed unrelated profile data")
	}
	var legacy int
	if err := s.db.QueryRow(`SELECT count(*) FROM employees WHERE fallback_employee_id IS NOT NULL`).Scan(&legacy); err != nil || legacy != 0 {
		t.Fatalf("legacy column not cleared: %d %v", legacy, err)
	}
	// Recorded: a later legacy value (e.g. written by a downgraded build) is never reconverted.
	if _, err := s.db.Exec(`UPDATE employees SET fallback_employee_id='bot_architect', fallback_provider_id='', fallback_model_id='' WHERE id='bot_reviewer';
 UPDATE employees SET thinking_level='high' WHERE id='bot_researcher';
 ALTER TABLE employees DROP COLUMN fallback_thinking_level;`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	if got := get("bot_researcher"); got.ThinkingLevel != "high" || got.FallbackThinkingLevel != "" || got.FallbackModelID != "opus" {
		t.Fatalf("upgrading an existing fallback copied primary preferences: %+v", got)
	}
	if got := get("bot_reviewer"); got.FallbackProviderID != "" {
		t.Fatalf("migration ran twice: %+v", got)
	}
}

func TestEmployeeFallbackModelValidation(t *testing.T) {
	ctx := t.Context()
	s, err := Open(filepath.Join(t.TempDir(), "fallback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	emp, _ := s.GetEmployee(ctx, "bot_leader")
	emp.ProviderID, emp.ModelID = "cpa", "gpt-5"
	for _, bad := range [][2]string{{"cpa", ""}, {"", "gpt-5"}, {"cpa", "gpt-5"}, {" cpa ", "gpt-5"}} {
		next := *emp
		next.FallbackProviderID, next.FallbackModelID = bad[0], bad[1]
		if err := s.UpsertEmployee(ctx, &next); !errors.Is(err, ErrInvalidFallbackModel) {
			t.Fatalf("%v accepted: %v", bad, err)
		}
	}
	emp.FallbackThinkingLevel = "low"
	emp.FallbackProviderID, emp.FallbackModelID, emp.FallbackFastMode = "claude", "opus", true
	if err := s.UpsertEmployee(ctx, emp); err != nil { // the Coordinator may have one too
		t.Fatal(err)
	}
	got, _ := s.GetEmployee(ctx, "bot_leader")
	if got.FallbackThinkingLevel != "low" || got.FallbackProviderID != "claude" || got.FallbackModelID != "opus" || !got.FallbackFastMode || !got.HasFallbackModel() {
		t.Fatalf("round trip: %+v", got)
	}
	got.FallbackProviderID, got.FallbackModelID = "", ""
	if err := s.UpsertEmployee(ctx, got); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetEmployee(ctx, "bot_leader"); got.HasFallbackModel() || got.FallbackFastMode || got.FallbackThinkingLevel != "" {
		t.Fatalf("off kept state: %+v", got)
	}
}
