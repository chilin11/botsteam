package store

import (
	"context"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
)

func TestSteerQueueConfirmationYieldAndRestart(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "steer.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task := &core.Task{ID: "task_steer", ProjectID: "proj_botsteam", Title: "steer", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueSteer(ctx, "steer_one", task.ID, "run_1", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueSteer(ctx, "steer_two", task.ID, "run_1", "second"); err != nil {
		t.Fatal(err)
	}
	m, err := s.ClaimSteer(ctx, task.ID, "run_1")
	if err != nil || m == nil || m.ID != "steer_one" {
		t.Fatalf("claim %+v %v", m, err)
	}
	if ev, err := s.DeliverSteer(ctx, task.ID, "run_wrong", m.ID, m.Message); err != nil || ev != nil {
		t.Fatalf("wrong run accepted %v %v", ev, err)
	}
	if ev, err := s.DeliverSteer(ctx, task.ID, "run_1", m.ID, "wrong"); err != nil || ev != nil {
		t.Fatalf("wrong text accepted %v %v", ev, err)
	}
	if events, err := s.FinishSteers(ctx, task.ID, "run_1", true, false); err != nil || len(events) != 0 {
		t.Fatalf("yield %v %v", events, err)
	}
	m, err = s.ClaimSteer(ctx, task.ID, "run_2")
	if err != nil || m.ID != "steer_one" {
		t.Fatalf("yield lost order %+v %v", m, err)
	}
	if ev, err := s.DeliverSteer(ctx, task.ID, "run_2", m.ID, m.Message); err != nil || ev == nil || ev.Type != "steer_delivered" {
		t.Fatalf("delivery %v %v", ev, err)
	}
	if ev, err := s.DeliverSteer(ctx, task.ID, "run_2", m.ID, m.Message); err != nil || ev != nil {
		t.Fatalf("duplicate confirmation %v %v", ev, err)
	}
	m, err = s.ClaimSteer(ctx, task.ID, "run_2")
	if err != nil || m.ID != "steer_two" {
		t.Fatalf("second %+v %v", m, err)
	}
	if err = s.FailRecoveredSteers(ctx); err != nil {
		t.Fatal(err)
	}
	m, err = s.GetSteer(ctx, "steer_two")
	if err != nil || m.Status != "failed" {
		t.Fatalf("restart replay %+v %v", m, err)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	other := &core.Task{ID: "task_other", ProjectID: "proj_botsteam", Title: "other", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err = s.CreateTask(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, run := range []*core.Run{{ID: "run_old", TaskID: task.ID}, {ID: "run_other", TaskID: other.ID}} {
		run.EmployeeID, run.Status = "bot_frontend", core.RunStarting
		if err = s.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		run  string
		want bool
	}{{"run_old", true}, {"run_other", false}, {"run_missing", false}} {
		if got, err := s.RunBelongsToTask(ctx, c.run, task.ID); err != nil || got != c.want {
			t.Fatalf("run ownership %s = %v %v", c.run, got, err)
		}
	}
	want := []string{"steer_queued", "steer_queued", "steer_delivered", "steer_failed"}
	if len(events) != len(want) {
		t.Fatalf("events %+v", events)
	}
	for i, event := range events {
		if event.Type != want[i] {
			t.Fatalf("events %+v", events)
		}
	}
}
