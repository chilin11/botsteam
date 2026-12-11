package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestNotificationJournalUpgradeAndPruning(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "workbench.db")
	s, err := Open(path)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	defer func() { _ = s.Close() }()
	epoch := strings.Repeat("a", 32)
	_, err = s.db.Exec(`CREATE TABLE task_notification_meta(id INTEGER PRIMARY KEY, epoch TEXT NOT NULL);
		INSERT INTO task_notification_meta VALUES(1,?);
		CREATE TABLE task_notifications(id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL,
		project_id TEXT NOT NULL, conversation_id TEXT NOT NULL, status TEXT NOT NULL, created_at TEXT NOT NULL);
		INSERT INTO task_notifications VALUES(1,'legacy','proj_botsteam','','failed','2026-01-01T00:00:00Z');
		CREATE TRIGGER task_notification_terminal AFTER UPDATE OF status ON tasks BEGIN SELECT 1; END;`, epoch)
	must(err)
	// Old journal rows survive, but old terminal tasks that never reached it do not backfill.
	must(s.CreateTask(ctx, &core.Task{ID: "not-journaled", Title: "Legacy history", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}))
	must(s.UpdateTaskStatus(ctx, "not-journaled", core.TaskFailed))
	must(s.InitTaskNotifications(ctx))
	must(s.InitTaskNotifications(ctx))
	inbox := func(cursor string) *NotificationResults {
		t.Helper()
		page, _, err := s.NotificationInbox(ctx, cursor, map[string]bool{})
		must(err)
		return page
	}
	first := inbox("")
	if !first.Reset || first.Cursor != epoch+":1" || first.RetainedFrom != first.Cursor || len(first.Items) != 0 || first.More || first.Gap || len(first.ServerID) != 32 {
		t.Fatalf("upgrade baseline = %+v", first)
	}
	if p := inbox(epoch + ":0"); len(p.Items) != 1 || p.Items[0].TaskID != "legacy" || p.Items[0].EmployeeID != "" {
		t.Fatalf("legacy page = %+v", p)
	}
	for _, cursor := range []string{strings.Repeat("b", 32) + ":0", epoch + ":2"} {
		p := inbox(cursor)
		if !p.Reset || p.Cursor != first.Cursor || len(p.Items) != 0 || p.More || p.Gap {
			t.Fatalf("%s: %+v", cursor, p)
		}
	}
	must(s.ApplyNotificationReceipt(ctx, NotificationReceipt{ServerID: first.ServerID, ResultID: first.Cursor, State: "ignored"}))
	must(s.Close())
	s, err = Open(path)
	must(err)
	must(s.InitTaskNotifications(ctx))
	if p := inbox(""); p.ServerID != first.ServerID || !slices.Equal(p.IgnoredIDs, []string{first.Cursor}) {
		t.Fatalf("identity or receipts changed across restart: %+v", p)
	}
	_, err = s.db.Exec(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<1005)
		INSERT INTO tasks(id,project_id,parent_id,title,assigned_employee_id,mode,status,created_at,updated_at)
		SELECT 'notification-bulk-'||x,'proj_botsteam','','private','bot_frontend','direct','pending',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM n;
		UPDATE tasks SET status='completed' WHERE id LIKE 'notification-bulk-%'`)
	must(err)
	p := inbox(first.Cursor)
	if !p.Gap || p.Reset || !p.More || len(p.Items) != 50 || p.Cursor != epoch+":56" || p.RetainedFrom != epoch+":7" || p.Items[0].EmployeeID != "bot_frontend" || len(p.IgnoredIDs) != 0 {
		t.Fatalf("pruned inbox = %+v", p)
	}
	if err := s.ApplyNotificationReceipt(ctx, NotificationReceipt{ServerID: first.ServerID, ResultID: first.Cursor, State: "read"}); !errors.Is(err, ErrNotificationGone) {
		t.Fatalf("pruned receipt: %v", err)
	}
	must(s.ApplyNotificationReceipt(ctx, NotificationReceipt{ServerID: p.ServerID, ThroughCursor: p.Cursor, State: "read"}))
	p = inbox(p.Cursor)
	if p.Gap || len(p.ReadIDs) != 50 || p.Items[0].ID != epoch+":57" || p.Cursor != epoch+":106" {
		t.Fatalf("after fixed page read = %+v", p)
	}
	// IDs beyond JS Number's exact range still round-trip as int64-based strings.
	_, err = s.db.Exec(`UPDATE sqlite_sequence SET seq=? WHERE name='task_notifications';
		UPDATE tasks SET status='running' WHERE id='notification-bulk-1';
		UPDATE tasks SET status='interrupted' WHERE id='notification-bulk-1'`, int64(9007199254740992))
	must(err)
	if p := inbox(""); p.Cursor != epoch+":9007199254740993" {
		t.Fatalf("large sequence lost precision: %s", p.Cursor)
	}
}

func TestNotificationReceiptAtomicAndActionCleanup(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "workbench.db"))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	defer s.Close()
	must(s.InitTaskNotifications(ctx))
	start, _, err := s.NotificationInbox(ctx, "", nil)
	must(err)
	createResult := func(id string) error {
		if err := s.CreateTask(ctx, &core.Task{ID: id, Title: "private result", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}); err != nil {
			return err
		}
		return s.UpdateTaskStatus(ctx, id, core.TaskFailed)
	}
	must(createResult("seen-result"))
	seen, _, err := s.NotificationInbox(ctx, start.Cursor, nil)
	must(err)
	// A write failure for a valid L1 rolls back the L2 update in the same batch.
	_, err = s.db.Exec(`CREATE TRIGGER reject_action BEFORE INSERT ON notification_action_reads BEGIN SELECT RAISE(ABORT,'test rollback'); END`)
	must(err)
	r := NotificationReceipt{ServerID: seen.ServerID, ThroughCursor: seen.Cursor, State: "read", ActionIDs: []string{"q:observed"}}
	if err := s.ApplyNotificationReceipt(ctx, r); err == nil {
		t.Fatal("receipt should have rolled back")
	}
	p, read, err := s.NotificationInbox(ctx, seen.Cursor, map[string]bool{"q:observed": true})
	must(err)
	if len(p.ReadIDs) != 0 || read["q:observed"] {
		t.Fatal("partial update after failure", p.ReadIDs, read)
	}
	_, err = s.db.Exec(`DROP TRIGGER reject_action`)
	must(err)
	batch := make(chan error, 2)
	go func() { batch <- createResult("concurrent-result") }()
	go func() { batch <- s.ApplyNotificationReceipt(ctx, r) }()
	must(<-batch)
	must(<-batch)
	must(s.ApplyNotificationReceipt(ctx, r))
	p, read, err = s.NotificationInbox(ctx, seen.Cursor, map[string]bool{"q:observed": true, "q:concurrent": true})
	must(err)
	if len(p.Items) != 1 || p.Items[0].TaskID != "concurrent-result" || !slices.Equal(p.ReadIDs, []string{seen.Cursor}) || !read["q:observed"] || read["q:concurrent"] {
		t.Fatalf("batch crossed snapshot cutoff: %+v, %v", p, read)
	}
	_, _, err = s.NotificationInbox(ctx, p.Cursor, map[string]bool{"q:concurrent": true})
	must(err)
	var count int
	must(s.db.QueryRow(`SELECT count(*) FROM notification_action_reads`).Scan(&count))
	if count != 0 {
		t.Fatalf("stale action receipts remain: %d", count)
	}
}
