package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
)

// A parent-root inspection and a child project are separate execution workspaces.
// Scheduling is not permission to write, delete, or bypass per-file ownership.
func TestNestedWorkspaceLanesCanRunConcurrently(t *testing.T) {
	e := &Engine{sem: make(chan struct{}, 3), roots: map[string]*rootLease{}, changed: make(chan struct{})}
	parent := t.TempDir()
	child := filepath.Join(parent, "project")
	working, err := e.acquire(context.Background(), child)
	if err != nil {
		t.Fatal(err)
	}
	defer working()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	scan, err := e.acquire(ctx, parent)
	if err != nil {
		t.Fatalf("parent inspection blocked by a child workspace: %v", err)
	}
	defer scan()
	nested, err := e.acquire(ctx, filepath.Join(child, "another-project"))
	if err != nil {
		t.Fatalf("separate nested project blocked: %v", err)
	}
	defer nested()
	if len(e.sem) != 3 || len(e.roots) != 3 {
		t.Fatalf("independent lanes were merged: slots=%d roots=%d", len(e.sem), len(e.roots))
	}
}

func TestNestedProjectsBothReachExecutionWhileChildIsActive(t *testing.T) {
	entered := make(chan string, 2)
	e, s := offlineEngine(t, func(ctx context.Context, task *core.Task, project *core.Project, employee *core.Employee, token string) (RunSetup, error) {
		entered <- project.ID
		<-ctx.Done()
		return RunSetup{}, ctx.Err()
	})
	ctx := context.Background()
	parent, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	child := *parent
	child.ID, child.Name = "nested-project", "Nested project"
	child.RootPath = filepath.Join(parent.RootPath, "child-project")
	if err = os.Mkdir(child.RootPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err = s.UpsertProject(ctx, &child); err != nil {
		t.Fatal(err)
	}
	start := func(projectID string) {
		t.Helper()
		_, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: projectID, Title: "Offline inspection fixture", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-entered:
			if got != projectID {
				t.Fatalf("wrong execution entered: %s", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("project %s did not reach execution while its child remained active", projectID)
		}
	}
	start(child.ID)
	start(parent.ID)
}
