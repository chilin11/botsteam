package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestPersistCheckpoints(t *testing.T) {
	const more = "one gap remains\n<!-- PERSIST: CONTINUE -->"
	const complete = "tests passed\n<!-- PERSIST: COMPLETE -->"
	for _, tc := range []struct {
		name, replies string
		persist       bool
		count         int
		status        core.TaskStatus
		summary       string
	}{
		{"continue", more + "|" + complete, true, 2, core.TaskCompleted, "tests passed"},
		{"early completion", complete, true, 1, core.TaskCompleted, "tests passed"},
		{"blocked", "missing access\n<!-- PERSIST: BLOCKED -->", true, 1, core.TaskFailed, "Persist blocked"},
		{"repair", "unclear|" + complete, true, 2, core.TaskCompleted, "tests passed"},
		{"invalid", complete + "\nnot actually done", true, 2, core.TaskFailed, "no valid completion"},
		{"budget", more, true, persistLimit, core.TaskFailed, "round limit"},
		{"ordinary", more, false, 1, core.TaskCompleted, more},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, s, _, runs := fallbackFixture(t, "", "")
			t.Setenv("BOTSTEAM_TEST_PERSIST_REPLIES", tc.replies)
			ctx := context.Background()
			task, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "check tests", Mode: core.ModeDirect, Persist: tc.persist})
			if err != nil {
				t.Fatal(err)
			}
			result := awaitTask(t, s, task.ID)
			if result.Persist != tc.persist || result.Status != tc.status || !strings.Contains(result.ResultSummary, tc.summary) || tc.persist && tc.status == core.TaskCompleted && strings.Contains(result.ResultSummary, "PERSIST:") {
				t.Fatalf("unexpected result %+v", result)
			}
			got := runs()
			if len(got) != tc.count || strings.Contains(got[0].Prompt, "[BotsTeam Persistent mode") != tc.persist {
				t.Fatalf("unexpected prompts: %d", len(got))
			}
			events, err := s.ListEvents(ctx, task.ID, 0, 500)
			if err != nil {
				t.Fatal(err)
			}
			count, run := 0, ""
			for _, event := range events {
				if event.Type == "persist_round" {
					if run != "" && run != event.RunID {
						t.Fatal("continuation created a new run")
					}
					count++
					run = event.RunID
				}
			}
			if tc.persist && count != tc.count || !tc.persist && count != 0 {
				t.Fatalf("persist events: %d", count)
			}
		})
	}
}

func TestPersistRest(t *testing.T) {
	for _, action := range []string{"steer", "stop"} {
		t.Run(action, func(t *testing.T) {
			e, s, _, runs := fallbackFixture(t, "", "")
			t.Setenv("BOTSTEAM_TEST_PERSIST_REPLIES", "watching\n<!-- PERSIST: REST 300 -->|received\n<!-- PERSIST: COMPLETE -->")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req := SubmitTaskRequest{ProjectID: "proj_botsteam", Title: "watch for feedback", Mode: core.ModeDirect, Persist: true, Loop: &core.LoopConfig{Criteria: "check", MaxRounds: 3}}
			if _, err := e.SubmitTask(ctx, req); err == nil {
				t.Fatal("persist and Loop must not mix")
			}
			req.Loop = nil
			task, err := e.SubmitTask(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			view := *task
			for view.Phase != "resting" {
				if ctx.Err() != nil {
					t.Fatal("never rested")
				}
				time.Sleep(10 * time.Millisecond)
				e.TaskView(&view)
			}
			if action == "stop" {
				if err := e.CancelTask(ctx, task.ID); err != nil {
					t.Fatal(err)
				}
				if result := awaitTask(t, s, task.ID); result.Status != core.TaskCancelled || len(runs()) != 1 {
					t.Fatalf("continued after stop: %+v", result)
				}
				control, err := s.TaskControl(ctx, task.ID)
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("BOTSTEAM_TEST_PERSIST_REPLIES", "verified after restart\n<!-- PERSIST: COMPLETE -->")
				next, err := e.RetryTask(ctx, task.ID, RetryRequest{Revision: control.Revision})
				if err != nil {
					t.Fatal(err)
				}
				if result := awaitTask(t, s, next.ID); !result.Persist || result.Status != core.TaskCompleted || len(runs()) != 2 || !strings.Contains(runs()[1].Prompt, "checkpoint 1/12") {
					t.Fatalf("explicit continuation lost mode or budget: %+v", result)
				}
			} else {
				if _, err := e.SteerTask(ctx, task.ID, SteerRequest{Message: "feedback arrived"}); err != nil {
					t.Fatal(err)
				}
				if result := awaitTask(t, s, task.ID); result.Status != core.TaskCompleted || len(runs()) != 2 || !strings.Contains(runs()[1].Prompt, "feedback arrived") {
					t.Fatalf("did not wake with feedback: %+v", result)
				}
			}
		})
	}
}
