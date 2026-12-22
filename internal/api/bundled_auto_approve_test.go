package api_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// A project that grants nothing: Loop and Persist still run a publish-class
// command and get past ask_user, while an ordinary chat waits for approval.
func TestBundledLoopAndPersistRunWithoutConfirmation(t *testing.T) {
	for _, mode := range []string{"loop", "persist", "chat"} {
		t.Run(mode, func(t *testing.T) {
			f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
				raw, _ := json.Marshal(body.Messages)
				switch {
				case n == 1:
					return scheduledReply{Tool: "bash", Args: map[string]any{"command": "echo ran > ran.txt; git push origin main || true"}}
				case n == 2 && mode != "chat":
					return scheduledReply{Tool: "ask_user", Args: map[string]any{"question": "Deploy?", "options": []any{map[string]any{"label": "Yes"}, map[string]any{"label": "No"}}}}
				case mode != "chat" && !strings.Contains(string(raw), "Automatic reply, not from the user"):
					return scheduledReply{Text: "No automatic reply.\nLOOP_STATUS: BLOCKED"}
				case mode == "persist":
					return scheduledReply{Text: "Done.\n<!-- PERSIST: COMPLETE -->"}
				}
				return scheduledReply{Text: "Done.\nLOOP_STATUS: COMPLETE"}
			})
			if err := f.broker.SetPolicy(permissions.Policy{ProjectID: "proj_botsteam", Root: f.root, Capabilities: []string{}}); err != nil {
				t.Fatal(err)
			}
			if mode == "loop" {
				job := f.create(t, "count", 1)
				if job = f.wait(t, job.ID, func(j *core.LoopJob) bool { return j.Status != "active" }); job.LastOutcome != "COMPLETE" {
					t.Fatalf("Loop did not finish alone: %+v", job)
				}
			} else {
				task, err := f.eng.SubmitTask(f.ctx, engine.SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "go", Description: "go", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Persist: mode == "persist"})
				if err != nil {
					t.Fatal(err)
				}
				for f.ctx.Err() == nil && !store.Terminal(task.Status) {
					time.Sleep(20 * time.Millisecond)
					if task, err = f.db.GetTask(f.ctx, task.ID); err != nil {
						t.Fatal(err)
					}
				}
				if task.Status != core.TaskCompleted {
					t.Fatalf("%s did not finish: %+v", mode, task)
				}
			}
			_, err := os.Stat(filepath.Join(f.root, "ran.txt"))
			if ran := err == nil; ran != (mode != "chat") {
				t.Fatalf("command ran=%v in %s", ran, mode)
			}
		})
	}
}
