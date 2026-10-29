package api

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestBrowserLegacyLeaderUsesRealRootAndRejectsBadAncestry(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate durable, pre-conversation leader tasks. New tasks normally acquire
	// a conversation automatically; this explicitly exercises the legacy path.
	for _, task := range []core.Task{
		{ID: "root-a", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader},
		{ID: "root-b", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader},
		{ID: "child-a", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, ParentID: "root-a"},
		{ID: "child-b", AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, ParentID: "root-a"},
	} {
		task.ProjectID = p.ID
		task.Channel = core.ChannelProject
		task.Title = task.ID
		if err := db.CreateTask(ctx, &task); err != nil {
			t.Fatal(err)
		}
	}
	sqlDB, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if _, err = sqlDB.Exec(`UPDATE tasks SET channel='project',conversation_id='' WHERE id IN ('root-a','root-b','child-a','child-b')`); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db, nil, nil)
	scopes := map[string]string{}
	for _, id := range []string{"root-a", "root-b", "child-a", "child-b"} {
		task, err := db.GetTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		scope, err := srv.browserScope(ctx, p, task, "", task.AssignedEmployeeID)
		if err != nil {
			t.Fatal(id, err)
		}
		scopes[id] = scope
	}
	if scopes["root-a"] != scopes["child-a"] || scopes["root-a"] != scopes["child-b"] || scopes["root-a"] == scopes["root-b"] {
		t.Fatal("legacy team Browser scope is not rooted in the durable task", scopes)
	}
	if _, err = srv.browserScope(ctx, p, nil, "", ""); err == nil {
		t.Fatal("legacy context accepted without task_id")
	}
	if _, err = sqlDB.Exec(`UPDATE tasks SET parent_id='child-a' WHERE id='root-a'`); err != nil {
		t.Fatal(err)
	}
	child, _ := db.GetTask(ctx, "child-a")
	if _, err = srv.browserScope(ctx, p, child, "", child.AssignedEmployeeID); err == nil {
		t.Fatal("cyclic ancestry accepted")
	}
	if _, err = sqlDB.Exec(`UPDATE tasks SET parent_id='' WHERE id='root-a'; UPDATE tasks SET project_id='missing-project' WHERE id='root-a'`); err != nil {
		t.Fatal(err)
	}
	if _, err = srv.browserScope(ctx, p, child, "", child.AssignedEmployeeID); err == nil {
		t.Fatal("cross-project parent accepted")
	}
}
