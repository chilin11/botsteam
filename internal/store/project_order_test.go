package store_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Projects are listed by latest work: a new task moves its project to the top.
func TestListProjectsOrdersByLatestWork(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "order.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	base := time.Now().UTC().Add(time.Hour)
	for i, id := range []string{"proj_old", "proj_new"} {
		p := &core.Project{ID: id, Name: id, RootPath: t.TempDir(), Mode: core.ModeDirect, DefaultEmployeeID: "bot_leader", LeaderEmployeeID: "bot_leader", CreatedAt: base.Add(time.Duration(i) * time.Minute)}
		if err := s.UpsertProject(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	first := func() string {
		t.Helper()
		list, err := s.ListProjects(ctx)
		if err != nil || len(list) == 0 {
			t.Fatalf("ListProjects: %v (%d)", err, len(list))
		}
		return list[0].ID
	}
	if got := first(); got != "proj_new" {
		t.Fatalf("without work the newest project should lead, got %s", got)
	}
	work := func(projectID string, at time.Time) {
		t.Helper()
		task := &core.Task{ID: core.NewID("task"), ProjectID: projectID, Title: "work", AssignedEmployeeID: "bot_leader", Mode: core.ModeDirect, Status: core.TaskPending, CreatedAt: at}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	work("proj_old", base.Add(time.Hour))
	if got := first(); got != "proj_old" {
		t.Fatalf("project with latest work should lead, got %s", got)
	}
	work("proj_new", base.Add(2*time.Hour))
	if got := first(); got != "proj_new" {
		t.Fatalf("working again should move the project back up, got %s", got)
	}
}
