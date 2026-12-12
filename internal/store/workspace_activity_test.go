package store

import (
	"testing"

	"botsteam/internal/core"
)

func TestWorkspaceActivityCurrentOutputFailsClosed(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := t.Context()
	task := memoryTask(t, s, "writer", "proj_botsteam", "bot_frontend")
	check := func(changed bool) {
		t.Helper()
		rows, err := s.WorkspaceActivity(ctx, task.ProjectID)
		if err != nil || len(rows) != 1 || rows[0].HasChangedFiles != changed || rows[0].TaskID != task.ID {
			t.Fatal(rows, err)
		}
	}
	check(false)
	for _, files := range [][]string{{"a.go"}, nil, {}, {"b.go"}} {
		if err := s.SaveHandoff(ctx, &core.HandoffContract{SourceTaskID: task.ID, SourceEmployeeID: task.AssignedEmployeeID, ChangedFiles: files}); err != nil {
			t.Fatal(err)
		}
		check(len(files) > 0)
	}
	if _, err := s.db.Exec(`UPDATE tasks SET input_handoff_json='unrelated corrupt input' WHERE id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	check(true)
	for _, raw := range []string{`[`, `{"path":"file"}`, `[123]`, `[null]`, `[""]`} {
		if _, err := s.db.Exec(`UPDATE handoffs SET changed_files_json=? WHERE task_id=?`, raw, task.ID); err != nil {
			t.Fatal(err)
		}
		if rows, err := s.WorkspaceActivity(ctx, task.ProjectID); err == nil || rows != nil {
			t.Fatal("corrupt metadata accepted", raw)
		}
	}
}
