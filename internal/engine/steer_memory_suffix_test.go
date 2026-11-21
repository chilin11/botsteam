package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestSteerConfirmationWithMemorySuffix(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "steer.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/pi"})
	defer e.Close(ctx)
	task := &core.Task{ID: "task_steer_suffix", ProjectID: "proj_botsteam", Title: "steer", Mode: core.ModeLeader, AssignedEmployeeID: "bot_leader"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueSteer(ctx, "steer_suffix", task.ID, "run_1", "new direction"); err != nil {
		t.Fatal(err)
	}
	prompt, err := e.appendQueuedSteers(ctx, task.ID, "run_1", "work")
	if err != nil {
		t.Fatal(err)
	}
	prompt += "\n\nCurrent knowledge references:\n{\"reference\":true}"
	raw, err := json.Marshal(map[string]any{"message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": prompt}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.observeSteer(task.ID, "run_1", raw); err != nil {
		t.Fatal(err)
	}
	m, err := s.GetSteer(ctx, "steer_suffix")
	if err != nil || m.Status != "delivered" {
		t.Fatalf("confirmation lost: %+v %v", m, err)
	}
	if events, err := s.FinishSteers(ctx, task.ID, "run_1", true, false); err != nil || len(events) != 0 {
		t.Fatalf("yield: %v %v", events, err)
	}
	m, _ = s.GetSteer(ctx, "steer_suffix")
	if m.Status != "delivered" {
		t.Fatal("already consumed instruction was requeued")
	}
}
