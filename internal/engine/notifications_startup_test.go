package engine

import (
	"context"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestNotificationJournalInstalledBeforeEngineRecovery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := store.Open(path)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	defer func() { _ = db.Close() }()
	create := func(id, parent string, status core.TaskStatus) {
		t.Helper()
		must(db.CreateTask(ctx, &core.Task{ID: id, ParentID: parent, Title: "private startup body", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}))
		must(db.UpdateTaskStatus(ctx, id, status))
	}
	create("recovery-root", "", core.TaskRunning)
	create("recovery-child", "recovery-root", core.TaskRunning)
	create("already-terminal", "", core.TaskCompleted)
	create("already-cancelled", "", core.TaskCancelled)
	must(db.Close())

	db, err = store.Open(path)
	must(err)
	must(db.InitTaskNotifications(ctx)) // same ordering as the composition root
	before, _, err := db.NotificationInbox(ctx, "", nil)
	must(err)
	if len(before.Items) != 0 || before.Cursor != before.RetainedFrom {
		t.Fatalf("migration fabricated history: %+v", before)
	}
	eng := NewEngine(db, Options{PiPath: "/nonexistent/recovery-fixture"})
	defer eng.Close(ctx)
	must(eng.initErr)
	after, _, err := db.NotificationInbox(ctx, before.Cursor, nil)
	must(err)
	if len(after.Items) != 1 || after.Items[0].TaskID != "recovery-root" || after.Items[0].Status != "interrupted" || after.Reset {
		t.Fatalf("startup journal lost/duplicated the root interruption: %+v", after)
	}
	child, err := db.GetTask(ctx, "recovery-child")
	must(err)
	if child == nil || child.Status != core.TaskInterrupted {
		t.Fatalf("child recovery did not settle: %+v", child)
	}
	must(db.RecoverInterruptedRuns(ctx))
	end, _, err := db.NotificationInbox(ctx, after.Cursor, nil)
	must(err)
	if len(end.Items) != 0 || end.Cursor != after.Cursor {
		t.Fatalf("repeat recovery produced another entry: %+v", end)
	}
}
