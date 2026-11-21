package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestTaskNotificationsDurableGlobalJournal(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "notifications.db")
	s, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"project_front", "project_background"} {
		must(s.UpsertProject(ctx, &core.Project{ID: id, Name: "PRIVATE PROJECT", RootPath: t.TempDir(), Mode: core.ModeDirect}))
	}
	must(s.UpsertEmployee(ctx, &core.Employee{ID: "bot_note", Name: "Note", Role: "backend"}))
	create := func(id, project, parent string) {
		t.Helper()
		must(s.CreateTask(ctx, &core.Task{ID: id, ProjectID: project, ParentID: parent, Title: "PRIVATE TITLE /secret/path", Description: "PRIVATE BODY", AssignedEmployeeID: "bot_note", Mode: core.ModeDirect, Status: core.TaskPending}))
	}
	create("task_history", "project_front", "")
	must(s.UpdateTaskStatus(ctx, "task_history", core.TaskCompleted))
	must(s.InitTaskNotifications(ctx))
	must(s.InitTaskNotifications(ctx)) // idempotent installation
	get := func(cursor string) *TaskNotificationPage {
		t.Helper()
		page, err := s.TaskNotifications(ctx, cursor)
		must(err)
		return page
	}
	baseline := get("")
	if !baseline.Reset || len(baseline.Items) != 0 {
		t.Fatalf("historical flood: %+v", baseline)
	}
	create("task_root", "project_front", "")
	create("task_child", "project_front", "task_root")
	create("task_cancelled", "project_background", "")
	create("task_failed", "project_background", "")
	create("task_restart", "project_background", "")
	must(s.UpdateTaskStatus(ctx, "task_child", core.TaskCompleted))
	must(s.UpdateTaskStatus(ctx, "task_cancelled", core.TaskCancelled))
	must(s.FinalizeTask(ctx, "task_root", "", core.TaskCompleted, core.RunSettled, "PRIVATE RESULT", "", nil))
	must(s.UpdateTaskStatus(ctx, "task_failed", core.TaskFailed))
	must(s.UpdateTaskStatus(ctx, "task_root", core.TaskCompleted))
	page := get(baseline.Cursor)
	if len(page.Items) != 2 || page.Items[1].ProjectID != "project_background" || page.Items[0].ConversationID == "" {
		t.Fatalf("bad global page: %+v", page)
	}
	raw, _ := json.Marshal(page)
	if strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "/secret") {
		t.Fatal("private text leaked", string(raw))
	}
	if len(get(page.Cursor).Items) != 0 {
		t.Fatal("repeated notifications")
	}
	if len(get("").Items) != 0 {
		t.Fatal("first visit imported existing journal")
	}
	must(s.Close())
	s, err = Open(dsn)
	must(err)
	// The trigger persists without reinstall, including restart status-only writes.
	must(s.UpdateTaskStatus(ctx, "task_restart", core.TaskInterrupted))
	reconnected := get(page.Cursor)
	if len(reconnected.Items) != 1 || reconnected.Items[0].Status != "interrupted" || reconnected.Reset {
		t.Fatalf("lost reconnect: %+v", reconnected)
	}
	// Journal and terminal status share the same transaction, including rollback.
	create("task_rollback", "project_front", "")
	tx, err := s.db.Begin()
	must(err)
	_, err = tx.Exec(`UPDATE tasks SET status='completed' WHERE id='task_rollback'`)
	must(err)
	must(tx.Rollback())
	if len(get(reconnected.Cursor).Items) != 0 {
		t.Fatal("rolled-back notification escaped")
	}
	for _, bad := range []string{"1", "x:1", strings.Repeat("a", 32) + ":-1", strings.Repeat("a", 32) + ":01", strings.Repeat("a", 32) + ":9223372036854775808"} {
		if _, err := s.TaskNotifications(ctx, bad); !errors.Is(err, ErrTaskNotificationCursor) {
			t.Fatalf("bad cursor accepted %q: %v", bad, err)
		}
	}
	if foreign := get(strings.Repeat("0", 32) + ":0"); !foreign.Reset || len(foreign.Items) != 0 {
		t.Fatal("foreign database replay")
	}
	// Bulk terminal writes exercise pruning and fixed-size pages without runtime/model calls.
	_, err = s.db.Exec(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<1055)
		INSERT INTO tasks(id,project_id,parent_id,title,assigned_employee_id,mode,status,created_at,updated_at)
		SELECT 'task_bulk_'||x,'project_background','','PRIVATE BULK','bot_note','direct','pending',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM n;
		UPDATE tasks SET status='completed' WHERE id LIKE 'task_bulk_%';`)
	must(err)
	var count int
	must(s.db.QueryRow(`SELECT count(*) FROM task_notifications`).Scan(&count))
	if count != TaskNotificationRetention {
		t.Fatalf("unbounded journal: %d", count)
	}
	cursor, seen := baseline.Cursor, map[string]bool{}
	for i := 0; i < 25; i++ {
		batch := get(cursor)
		if i == 0 && !batch.Gap {
			t.Fatal("retention gap hidden")
		}
		if len(batch.Items) > 50 || batch.Reset {
			t.Fatalf("bad bound/reset %+v", batch)
		}
		for _, item := range batch.Items {
			if seen[item.ID] {
				t.Fatal("duplicate ID", item.ID)
			}
			seen[item.ID] = true
		}
		cursor = batch.Cursor
		if !batch.More {
			break
		}
	}
	if len(seen) != 1000 || len(get(cursor).Items) != 0 {
		t.Fatalf("paging lost entries: %d", len(seen))
	}
}
