package store

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestHistorySearchSourcesScopeAndPaging(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, id := range []string{"project_a", "project_b"} {
		if err := s.UpsertProject(ctx, &core.Project{ID: id, Name: id, RootPath: t.TempDir(), Mode: core.ModeDirect}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertEmployee(ctx, &core.Employee{ID: "bot_test", Name: "Tester", Role: "backend"}); err != nil {
		t.Fatal(err)
	}
	create := func(id, project, description string) *core.Task {
		t.Helper()
		task := &core.Task{ID: id, ProjectID: project, AssignedEmployeeID: "bot_test", Title: "Task", Description: description, Mode: core.ModeDirect, Status: core.TaskPending}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	addEvent := func(task, kind string, payload any) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		if _, err := s.db.Exec(`INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,'',?,?,CURRENT_TIMESTAMP)`, task, kind, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	first := create("task_first", "project_a", "用户中文 🐈 ABC %_ literal")
	addEvent(first.ID, "task_completed", map[string]string{"reply": strings.Repeat("很长", 6000) + "最后的完整回复Needle"})
	addEvent(first.ID, "tool_execution_end", map[string]string{"output": "TOOL_SECRET_ONLY"})
	addEvent(first.ID, "thinking_delta", map[string]string{"delta": "THINKING_SECRET_ONLY"})
	if _, err := s.db.Exec(`INSERT INTO steer_messages(id,task_id,run_id,message,status,created_at,updated_at) VALUES('steer_one',?,'','补充独特指令','queued',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, first.ID); err != nil {
		t.Fatal(err)
	}
	second := create("task_second", "project_b", "other")
	if _, err := s.db.Exec(`UPDATE tasks SET result_summary='旧摘要 only-summary' WHERE id=?`, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE conversations SET archived=1 WHERE id=?`, second.ConversationID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query, project, source string
		count                  int
	}{
		{"中文", "", "user", 1}, {"abc", "", "user", 1}, {"%_", "", "user", 1},
		{"NEEDLE", "project_a", "reply", 1}, {"补充独特", "", "steer", 1},
		{"only-summary", "", "summary", 1}, {"only-summary", "project_a", "", 0},
		{"TOOL_SECRET_ONLY", "", "", 0}, {"THINKING_SECRET_ONLY", "", "", 0},
	} {
		page, err := s.SearchHistory(ctx, tc.query, tc.project, 0)
		if err != nil || len(page.Hits) != tc.count {
			t.Fatalf("%s: %+v %v", tc.query, page, err)
		}
		if tc.count > 0 && (page.Hits[0].Source != tc.source || len([]rune(page.Hits[0].Snippet)) > 302) {
			t.Fatalf("bad hit %+v", page.Hits[0])
		}
		if tc.source == "summary" && !page.Hits[0].Archived {
			t.Fatal("archive lost")
		}
	}
	// Latest explicit reply supersedes the old reply and legacy summary.
	addEvent(first.ID, "task_completed", map[string]string{"reply": "new final"})
	page, err := s.SearchHistory(ctx, "Needle", "", 0)
	if err != nil || len(page.Hits) != 0 {
		t.Fatalf("stale reply %+v %v", page, err)
	}
	for i := 0; i < 255; i++ {
		create(fmt.Sprintf("task_page_%03d", i), "project_a", "paging-token")
	}
	seen := map[string]bool{}
	before := int64(0)
	for {
		page, err := s.SearchHistory(ctx, "paging-token", "project_a", before)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range page.Hits {
			if seen[hit.TaskID] {
				t.Fatal("duplicate", hit.TaskID)
			}
			seen[hit.TaskID] = true
		}
		if page.NextBefore == 0 {
			break
		}
		if before != 0 && page.NextBefore >= before {
			t.Fatal("cursor did not advance")
		}
		before = page.NextBefore
	}
	if len(seen) != 255 {
		t.Fatalf("paging lost hits: %d", len(seen))
	}
	page, err = s.SearchHistory(ctx, "old-unmatched", "project_a", 0)
	if err != nil || page.Scanned != historyScanLimit || page.NextBefore == 0 {
		t.Fatalf("sparse work unbounded: %+v %v", page, err)
	}
	for _, query := range []string{"", "  ", strings.Repeat("中", 201)} {
		if _, err := s.SearchHistory(ctx, query, "", 0); err != ErrHistoryQuery {
			t.Fatalf("invalid query accepted: %v", err)
		}
	}
}

func TestHistorySearchUnicodeSnippet(t *testing.T) {
	for _, text := range []string{"İ ABC 🐈中文", strings.Repeat("前", 100) + "🐈中文" + strings.Repeat("后", 300)} {
		snippet := historySnippet(text, strings.ToLower("🐈中文"))
		if !strings.Contains(snippet, "🐈中文") {
			t.Fatal(snippet)
		}
	}
}
