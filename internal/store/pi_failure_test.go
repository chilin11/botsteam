package store_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestPiFailureInTerminalEventOnlyForFailedRun(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status core.TaskStatus
		run    core.RunStatus
		want   bool
	}{
		{"failed", core.TaskFailed, core.RunFailed, true},
		{"cancelled", core.TaskCancelled, core.RunAborted, false},
		{"model settled failure", core.TaskFailed, core.RunSettled, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			task := &core.Task{ID: "test", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "test"}
			if err := s.CreateTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			failure := &core.PiFailure{Source: "model", Code: "rate_limit", Status: 429}
			if err := s.FinalizeTaskWithReply(ctx, task.ID, "", tc.status, tc.run, "summary", "", nil, "", failure); err != nil {
				t.Fatal(err)
			}
			events, err := s.ListEvents(ctx, task.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, event := range events {
				if event.Type != "task_"+string(tc.status) {
					continue
				}
				var payload map[string]json.RawMessage
				if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
					t.Fatal(err)
				}
				var got core.PiFailure
				if raw, ok := payload["pi_failure"]; ok {
					found = true
					if err := json.Unmarshal(raw, &got); err != nil || got != *failure {
						t.Fatalf("diagnosis=%+v error=%v", got, err)
					}
				}
			}
			if found != tc.want {
				t.Fatalf("diagnosis present=%v want %v", found, tc.want)
			}
		})
	}
}
