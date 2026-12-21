package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
)

func TestTeamTurnSnapshotAcrossYield(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	path := filepath.Join(dir, "member.txt")
	if err := os.WriteFile(path, []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	attempts := make(chan string, 2)
	delegate, edit := make(chan struct{}), make(chan struct{})
	e, db := offlineEngine(t, func(runCtx context.Context, task *core.Task, _ *core.Project, _ *core.Employee, runID string) (RunSetup, error) {
		ready := edit
		if task.ParentID == "" {
			attempts <- runID
			ready = delegate
		}
		select {
		case <-runCtx.Done():
			return RunSetup{}, runCtx.Err()
		case <-ctx.Done():
			return RunSetup{}, ctx.Err()
		case <-ready:
		}
		if task.ParentID != "" {
			return RunSetup{}, os.WriteFile(path, []byte("member change\n"), 0600)
		}
		return RunSetup{}, nil
	})
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = dir
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	parent, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "team snapshot"})
	if err != nil {
		t.Fatal(err)
	}
	var first string
	select {
	case first = <-attempts:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	child, err := e.DelegateSubtask(ctx, parent.ID, "bot_frontend", "edit member.txt", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	close(delegate)
	for {
		current, err := db.GetTask(ctx, parent.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Status == core.TaskPending {
			break
		}
		if current.Status != core.TaskRunning {
			t.Fatalf("expected yield, got %s", current.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
	before, after, label, err := gitref.ResolveSourceRefs(ctx, dir, "turn", parent.ID, "")
	if err != nil || before == "" || after != "" || label != "turn_snapshot_live" {
		t.Fatalf("yield snapshot: %q %q %s %v", before, after, label, err)
	}
	close(edit)
	if got := awaitTask(t, db, parent.ID); got.Status != core.TaskCompleted {
		t.Fatalf("leader failed: %+v", got)
	}
	// No waiting for engine shutdown or polling for refs after terminal publication.
	base, target, label, err := gitref.ResolveSourceRefs(ctx, dir, "turn", parent.ID, "")
	if err != nil || label != "turn_snapshot" || base != before || target == before {
		t.Fatalf("terminal snapshot: %q %q %s %v (original %s)", base, target, label, err, before)
	}
	select {
	case second := <-attempts:
		if second == first {
			t.Fatal("leader did not resume in a new run")
		}
	default:
		t.Fatal("missing resumed leader attempt")
	}
	if got := awaitTask(t, db, child.ID); got.Status != core.TaskCompleted {
		t.Fatalf("child failed: %+v", got)
	}
	changes, err := gitref.ReviewChanges(ctx, dir, base, target)
	if err != nil || len(changes) != 1 || changes[0].Path != "member.txt" || changes[0].Additions != 1 || changes[0].Deletions != 1 {
		t.Fatalf("lost member edit: %+v %v", changes, err)
	}
}
