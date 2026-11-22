package engine

import (
	"context"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestLoopStatusRequiresExactFinalLine(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"proof\nLOOP_STATUS: COMPLETE", "COMPLETE"}, {"LOOP_STATUS: COMPLETE\nnot done", ""}, {"prefix LOOP_STATUS: COMPLETE", ""}, {"LOOP_STATUS: BLOCKED", "BLOCKED"}, {"LOOP_STATUS: CONTINUE", "CONTINUE"},
		// Markdown wrapping and punctuation on the final line are tolerated; prose is not.
		{"done\n\n**LOOP_STATUS: COMPLETE**", "COMPLETE"}, {"`LOOP_STATUS: CONTINUE`", "CONTINUE"}, {"LOOP_STATUS:BLOCKED.", "BLOCKED"}, {"Loop_Status: complete", "COMPLETE"}, {"**Status:** LOOP_STATUS: COMPLETE", ""}, {"LOOP_STATUS: DONE", ""},
	} {
		if got := loopStatus(tc.input); got != tc.want {
			t.Errorf("%q: %q != %q", tc.input, got, tc.want)
		}
	}
}

func TestLoopRestartKeepsCriteriaWithoutReplaying(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "loop-restart", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "goal", Description: "goal", Mode: core.ModeDirect, Loop: &core.LoopConfig{Criteria: "tests pass", MaxRounds: 3}}
	if err = db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err = db.UpdateTaskStatus(ctx, task.ID, core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := NewEngine(db, Options{PiPath: "/no-pi-should-run"})
	defer e.Close(ctx)
	got, err := db.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != core.TaskInterrupted || got.Loop == nil || got.Loop.Criteria != "tests pass" {
		t.Fatalf("recovered task: %+v", got)
	}
	events, err := db.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Type == "loop_round" {
			t.Fatal("loop automatically replayed")
		}
	}
}
