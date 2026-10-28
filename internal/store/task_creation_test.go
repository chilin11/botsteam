package store_test

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func TestTaskPlanAtomicChildrenAndEvents(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	parent := &core.Task{ID: "parent", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Title: "Plan", Mode: core.ModeLeader}
	if err = s.CreateTask(ctx, parent); err != nil {
		t.Fatal(err)
	}
	child := func(id, member string) *core.Task {
		return &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: member, Title: id, Mode: core.ModeDirect}
	}
	first, second := child("first", "bot_frontend"), child("second", "missing")
	payload := `{"plan_id":"atomic","tasks":[]}`
	for _, tasks := range [][]*core.Task{nil, {nil}, {first, nil}, {first, second}} {
		if err = s.CreateTaskPlan(ctx, tasks, payload); err == nil {
			t.Fatal("invalid batch accepted")
		}
		children, _ := s.ListSubtasks(ctx, parent.ID)
		events, _ := s.ListEventsForProject(ctx, parent.ProjectID, 0, 100)
		if len(children) != 0 || len(events) != 0 {
			t.Fatal("partial plan persisted", len(children), len(events))
		}
	}
	tooMany := make([]*core.Task, 9)
	for i := range tooMany {
		tooMany[i] = child(fmt.Sprintf("child-%d", i), "bot_frontend")
	}
	if err = s.CreateTaskPlan(ctx, tooMany, payload); err == nil {
		t.Fatal("ordinary ninth implementation task accepted")
	}
	if children, _ := s.ListSubtasks(ctx, parent.ID); len(children) != 0 {
		t.Fatal("oversized plan partially persisted")
	}
	second.AssignedEmployeeID = "bot_reviewer"
	second.DependencyTaskIDs = []string{first.ID}
	if err = s.CreateTaskPlan(ctx, []*core.Task{first, second}, payload); err != nil {
		t.Fatal(err)
	}
	children, _ := s.ListSubtasks(ctx, parent.ID)
	events, _ := s.ListEventsForProject(ctx, parent.ProjectID, 0, 100)
	if len(children) != 2 || len(events) != 3 || events[2].Type != "team_plan" {
		t.Fatal("plan/event transaction incomplete", children, events)
	}
	stored, err := s.TaskPlan(ctx, parent.ID, "atomic")
	if err != nil || stored != payload {
		t.Fatal(stored, err)
	}
	other, _ := s.TaskPlan(ctx, "other", "atomic")
	if other != "" {
		t.Fatal("plan crossed parent")
	}
}
