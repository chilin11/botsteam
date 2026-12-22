package engine

import (
	"context"
	"errors"
	"slices"
	"testing"

	"botsteam/internal/core"
)

// Teardown fences the Run first, releases host resources only once the process is
// gone, and writes the terminal state last. A failed preparation still owns the
// setup it returned.
func TestAttemptTeardownOrder(t *testing.T) {
	for name, prepareErr := range map[string]error{"settled": nil, "prepare failed": errors.New("bridge unavailable")} {
		t.Run(name, func(t *testing.T) {
			var e *Engine
			var steps []string
			note := func(step, taskID, runID string) {
				run, err := e.store.GetLatestRunByTask(context.Background(), taskID)
				if err != nil || run == nil || run.ID != runID || run.Status == core.RunSettled || run.Status == core.RunFailed {
					t.Errorf("%s after the terminal state: %+v %v", step, run, err)
				}
				e.mu.Lock()
				client := e.activeRuns[taskID]
				e.mu.Unlock()
				if step == "cleanup" && client != nil {
					if _, err := client.GetSessionStats(context.Background()); err == nil {
						t.Error("host resources released while the process was answering")
					}
				}
				steps = append(steps, step)
			}
			e, s := offlineEngine(t, func(_ context.Context, task *core.Task, _ *core.Project, _ *core.Employee, runID string) (RunSetup, error) {
				e.opts.OnRunCleanup = func(id string) { note("fence", task.ID, id) }
				return RunSetup{Cleanup: func() { note("cleanup", task.ID, runID) }}, prepareErr
			})
			task, err := e.SubmitTask(t.Context(), SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "order", Mode: core.ModeDirect})
			if err != nil {
				t.Fatal(err)
			}
			want := core.TaskCompleted
			if prepareErr != nil {
				want = core.TaskFailed
			}
			if got := awaitTask(t, s, task.ID); got.Status != want {
				t.Fatalf("status %s, want %s", got.Status, want)
			}
			if !slices.Equal(steps, []string{"fence", "cleanup"}) {
				t.Fatalf("teardown steps %v", steps)
			}
		})
	}
}
