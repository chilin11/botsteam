package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func queryPlan(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	rows, err := s.db.Query(`EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}

func TestEventTaskTypeQueriesUseIndex(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Representative of task_result.go, loop_jobs.go, run_started.go and usage.go lookups.
	for _, query := range []string{
		`SELECT id,run_id,payload FROM events WHERE task_id=? AND type IN ('task_completed','task_failed','task_cancelled','task_interrupted') ORDER BY +id DESC LIMIT 1`,
		`SELECT payload FROM events WHERE task_id=? AND type='loop_outcome' ORDER BY id DESC LIMIT 1`,
		`SELECT EXISTS(SELECT 1 FROM events WHERE task_id=? AND type='run_prompt_input')`,
		`SELECT run_id,type,payload FROM events WHERE task_id=? AND type IN ('session_context','model_observation') ORDER BY +id`,
	} {
		plan := queryPlan(t, s, query, "task")
		if !strings.Contains(plan, "ix_events_task_type") {
			t.Fatalf("query does not use ix_events_task_type:\n%s\nplan:\n%s", query, plan)
		}
	}
}

func TestHistoryEventDeleteAvoidsFullScan(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	plan := queryPlan(t, s, historySelection+historyEventsDelete, historyArgs("proj", "")...)
	for _, line := range strings.Split(plan, "\n") {
		if strings.HasPrefix(line, "SCAN events") {
			t.Fatalf("history event delete scans events:\n%s", plan)
		}
	}
}
