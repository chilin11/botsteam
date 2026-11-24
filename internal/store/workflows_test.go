package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestWorkflowValidationRevisionsAndLoopSnapshot(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, id := range []string{"bot_frontend", "bot_backend_senior", "bot_reviewer"} {
		emp, err := db.GetEmployee(ctx, id)
		if err != nil || emp == nil {
			t.Fatalf("fixture Bot %s: %v", id, err)
		}
		emp.ProviderID, emp.ModelID = "offline", "fixture"
		if err := db.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
	}
	step := func(key, bot string, deps ...string) core.WorkflowStep {
		return core.WorkflowStep{Key: key, EmployeeID: bot, Title: "Step " + key, DependsOn: deps}
	}
	invalid := map[string][]core.WorkflowStep{
		"cycle":        {step("a", "bot_frontend", "b"), step("b", "bot_reviewer", "a")},
		"leader":       {step("a", "bot_leader")},
		"missing bot":  {step("a", "bot_nobody")},
		"unknown dep":  {step("a", "bot_frontend", "zz")},
		"bad key":      {step("A B", "bot_frontend")},
		"empty":        {},
		"self":         {step("a", "bot_frontend", "a")},
		"duplicate":    {step("a", "bot_frontend"), step("a", "bot_reviewer")},
		"long step":    {{Key: "a", EmployeeID: "bot_frontend", Title: strings.Repeat("r", 301)}},
		"no step text": {{Key: "a", EmployeeID: "bot_frontend"}},
		"over 8 steps": {step("a", "bot_frontend"), step("b", "bot_frontend"), step("c", "bot_frontend"), step("d", "bot_frontend"), step("e", "bot_frontend"), step("f", "bot_frontend"), step("g", "bot_frontend"), step("h", "bot_frontend"), step("i", "bot_frontend")},
	}
	for name, steps := range invalid {
		if err := db.SaveWorkflow(ctx, &core.Workflow{Name: "Bad " + name, Steps: steps}, 0); err == nil {
			t.Errorf("%s: accepted invalid workflow", name)
		}
	}
	flow := &core.Workflow{Name: "APK release", Steps: []core.WorkflowStep{{Key: "build", EmployeeID: "bot_frontend", Title: "Build"}, step("check", "bot_reviewer", "build"), step("lint", "bot_frontend"), step("publish", "bot_backend_senior", "check", "lint")}}
	if err := db.SaveWorkflow(ctx, flow, 0); err != nil || flow.Revision != 1 || !strings.HasPrefix(flow.ID, "wf_") {
		t.Fatalf("create: %v %+v", err, flow)
	}
	if err := db.SaveWorkflow(ctx, &core.Workflow{Name: "apk RELEASE", Steps: []core.WorkflowStep{step("a", "bot_frontend")}}, 0); err == nil {
		t.Fatal("duplicate name (case-insensitive) accepted")
	}
	found, err := db.FindWorkflow(ctx, "apk release")
	if err != nil || found == nil || found.ID != flow.ID || len(found.Steps) != 4 || found.Steps[3].DependsOn[1] != "lint" {
		t.Fatalf("find by name: %v %+v", err, found)
	}
	stale := *found
	found.Description = "v2"
	if err := db.SaveWorkflow(ctx, found, 1); err != nil || found.Revision != 2 {
		t.Fatalf("update: %v rev=%d", err, found.Revision)
	}
	if err := db.SaveWorkflow(ctx, &stale, 1); !errors.Is(err, store.ErrWorkflowConflict) {
		t.Fatalf("stale update not rejected: %v", err)
	}
	if err := db.DeleteWorkflow(ctx, flow.ID, 1); !errors.Is(err, store.ErrWorkflowConflict) {
		t.Fatalf("stale delete not rejected: %v", err)
	}
	// A workflow Loop stores its own snapshot: deleting the template keeps it.
	task := &core.Task{ID: core.NewID("task"), ProjectID: "proj_botsteam", Title: "loop", Description: "ship", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Channel: core.ChannelProject, Status: core.TaskPending, Loop: &core.LoopConfig{Criteria: "ok", MaxRounds: 2, Workflow: found}}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteWorkflow(ctx, flow.ID, 2); err != nil {
		t.Fatal(err)
	}
	if rows, _ := db.ListWorkflows(ctx); len(rows) != 0 {
		t.Fatalf("delete left %d rows", len(rows))
	}
	loaded, err := db.GetTask(ctx, task.ID)
	if err != nil || loaded.Loop == nil || loaded.Loop.Workflow == nil || loaded.Loop.WorkflowID != flow.ID || loaded.Loop.Workflow.Description != "v2" || len(loaded.Loop.Workflow.Steps) != 4 {
		t.Fatalf("loop snapshot: %v %+v", err, loaded.Loop)
	}
	// Direct-mode single-Bot Loops cannot carry a workflow, and vice versa.
	bad := &core.Task{ID: core.NewID("task"), ProjectID: "proj_botsteam", Title: "x", Description: "x", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelProject, Status: core.TaskPending, Loop: &core.LoopConfig{Criteria: "ok", MaxRounds: 1, Workflow: found}}
	if err := db.CreateTask(ctx, bad); err == nil {
		t.Fatal("direct task accepted a workflow loop")
	}
}
