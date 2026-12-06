package store_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestStopAndModelFailureCommitOrder(t *testing.T) {
	for _, stopFirst := range []bool{true, false} {
		ctx := context.Background()
		db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		task := &core.Task{ID: "order", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "test"}
		if err := db.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		run := &core.Run{ID: "attempt", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, ModelID: "fixture", Status: core.RunStarting}
		if err := db.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		stop := func() {
			t.Helper()
			if _, err := db.InterruptControl(ctx, task.ID, run.ID, "user"); err != nil {
				t.Fatal(err)
			}
		}
		fail := func() {
			t.Helper()
			if err := db.FinalizeTaskWithReply(ctx, task.ID, run.ID, core.TaskFailed, core.RunFailed, "model unavailable", "503", nil, "", &core.PiFailure{Code: "unavailable", Status: 503}); err != nil {
				t.Fatal(err)
			}
		}
		if stopFirst {
			stop()
			fail()
		} else {
			fail()
			stop()
		}
		fail()
		want, wantRun := core.TaskFailed, core.RunFailed
		if stopFirst {
			want, wantRun = core.TaskCancelled, core.RunAborted
		}
		got, err := db.GetTask(ctx, task.ID)
		if err != nil || got.Status != want {
			t.Fatalf("stopFirst=%v task=%v err=%v", stopFirst, got, err)
		}
		attempt, err := db.GetLatestRunByTask(ctx, task.ID)
		if err != nil || attempt.Status != wantRun {
			t.Fatalf("run=%v err=%v", attempt, err)
		}
		events, err := db.ListEvents(ctx, task.ID, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, ev := range events {
			if ev.Type != "task_failed" && ev.Type != "task_cancelled" {
				continue
			}
			n++
			var out map[string]json.RawMessage
			if err := json.Unmarshal([]byte(ev.Payload), &out); err != nil {
				t.Fatal(err)
			}
			if ev.Type != "task_"+string(want) || (out["pi_failure"] != nil) == stopFirst || out["reply"] != nil {
				t.Fatalf("unexpected terminal event %s: %s", ev.Type, ev.Payload)
			}
		}
		if n != 1 {
			t.Fatalf("terminal events: %d", n)
		}
	}
}
