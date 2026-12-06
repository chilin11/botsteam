package api

import (
	"context"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func TestTaskViewShowsUnknownCleanupWithoutChangingTaskStatus(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := engine.NewEngine(db, engine.Options{PiPath: "/nonexistent/offline-pi"})
	defer e.Close(ctx)
	parent := &core.Task{ID: "parent", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Title: "Parent", Mode: core.ModeLeader}
	if err = db.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	child := &core.Task{ID: "child", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Title: "Child", Mode: core.ModeDirect}
	if err = db.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateRun(ctx, &core.Run{ID: "run", TaskID: child.ID, EmployeeID: "bot_frontend", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	w := core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/srv/app", RootIdentity: "inode", OS: "linux", Arch: "amd64"}
	if err = db.ReserveRemoteExecution(ctx, store.RemoteExecution{RunID: "run", TaskID: child.ID, ProjectID: child.ProjectID, AuthorityID: w.AuthorityID, Epoch: "1:fixture", Workspace: w}); err != nil {
		t.Fatal(err)
	}
	if err = db.SetRemoteExecutionState(ctx, "run", "1:fixture", "unknown", nil); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: db, engine: e}
	for _, entry := range []struct{ id, phase string }{{child.ID, "cleanup_unknown"}, {parent.ID, "waiting_cleanup"}} {
		task, err := db.GetTask(ctx, entry.id)
		if err != nil {
			t.Fatal(err)
		}
		old := task.Status
		if err = s.taskView(ctx, task); err != nil {
			t.Fatal(err)
		}
		if task.Phase != entry.phase || task.Status != old {
			t.Fatalf("task view: %+v", task)
		}
		batch := []core.Task{{ID: entry.id, ProjectID: parent.ProjectID, Status: old}}
		if err := s.listTaskViews(ctx, parent.ProjectID, batch); err != nil || batch[0].Phase != task.Phase || batch[0].Status != old {
			t.Fatalf("bulk view differs from individual view: %+v %v", batch, err)
		}
	}
}
