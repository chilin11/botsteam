package engine

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Exercise admission/settlement deterministically, without starting the timer or Pi.
func simpleLoopEngine(t *testing.T) (*Engine, *store.Store) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "loops.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	configureTestRoster(t, s)
	return &Engine{store: s, changed: make(chan struct{})}, s
}

func TestLoopJobOptionalWorkflowInstructionAndCriteria(t *testing.T) {
	e, s := simpleLoopEngine(t)
	ctx := context.Background()
	req := CreateLoopJobRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: "count", MaxRuns: 3}
	if _, err := e.CreateLoopJob(ctx, req); err == nil {
		t.Fatal("single Bot accepted an empty per-run task")
	}
	req.Goal = "Read the current issue queue once"
	bot, err := e.CreateLoopJob(ctx, req)
	if err != nil || bot.Criteria != "" || bot.Goal != req.Goal {
		t.Fatalf("task-only plan: %+v %v", bot, err)
	}
	// The old single-task Loop API keeps its existing required-criteria contract.
	if _, err = e.freezeLoop(ctx, SubmitTaskRequest{Description: req.Goal, Loop: &core.LoopConfig{MaxRounds: 3}}, core.ModeDirect, core.ChannelProject, nil, false); err == nil {
		t.Fatal("legacy Loop contract changed")
	}
	flow := testWorkflow()
	flow.ID, flow.Revision = "", 0
	if err = s.SaveWorkflow(ctx, flow, 0); err != nil {
		t.Fatal(err)
	}
	req = CreateLoopJobRequest{RequestID: "12345678-1234-1234-1234-123456789abc", ProjectID: "proj_botsteam", WorkflowID: flow.ID, Mode: "count", MaxRuns: 2}
	first, err := e.CreateLoopJob(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if first.Criteria != "" || first.Title != flow.Name || first.Goal != loopJobGoal("", first.Workflow) || first.Workflow == nil {
		t.Fatalf("workflow invented an extra goal/condition or lost its snapshot: %+v", first)
	}
	originalName := flow.Name
	flow.Name = "Renamed after the plan was saved"
	if err = s.SaveWorkflow(ctx, flow, flow.Revision); err != nil {
		t.Fatal(err)
	}
	again, err := e.CreateLoopJob(ctx, req)
	if err != nil || again.ID != first.ID || again.Goal != first.Goal || again.Workflow.Name != originalName {
		t.Fatalf("idempotent omitted instruction used the edited template: %+v %v", again, err)
	}
	req.Criteria = "Stop when the queue is empty"
	if _, err = e.CreateLoopJob(ctx, req); !errors.Is(err, store.ErrLoopConflict) {
		t.Fatalf("same request ID changed its early-stop policy: %v", err)
	}
	jobs, err := s.ListLoopJobs(ctx, "proj_botsteam")
	if err != nil || len(jobs) != 2 {
		t.Fatalf("duplicate plan/conversation: %d %v", len(jobs), err)
	}
}

func TestLoopJobSimpleRepeatAndOptInCompletion(t *testing.T) {
	for _, tc := range []struct {
		name, mode, criteria, outcome string
		taskStatus                    core.TaskStatus
		first, second                 string
	}{
		{"count runs full budget", "count", "", "COMPLETE", core.TaskCompleted, "active", "exhausted"},
		{"count whitespace is not opt-in", "count", " \n ", "COMPLETE", core.TaskCompleted, "active", "exhausted"},
		{"count condition can stop early", "count", "queue empty", "COMPLETE", core.TaskCompleted, "completed", ""},
		{"count condition not met", "count", "queue empty", "CONTINUE", core.TaskCompleted, "active", "exhausted"},
		{"interval successful pass repeats", "interval", "", "COMPLETE", core.TaskCompleted, "active", "active"},
		{"legacy interval still repeats", "interval", "check passes", "COMPLETE", core.TaskCompleted, "active", "active"},
		{"blocked still pauses", "count", "", "BLOCKED", core.TaskCompleted, "paused", ""},
		{"invalid marker still pauses", "count", "", "INVALID", core.TaskCompleted, "paused", ""},
		{"cancelled still pauses", "count", "", "COMPLETE", core.TaskCancelled, "paused", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, s := simpleLoopEngine(t)
			ctx := context.Background()
			req := CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "Run the saved task once", AssignedEmployeeID: "bot_frontend", Criteria: tc.criteria, Mode: tc.mode, MaxRuns: 2}
			if tc.mode == "interval" {
				req.MaxRuns, req.IntervalSeconds = 0, 60
			}
			job, err := e.CreateLoopJob(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			for iteration, want := range []string{tc.first, tc.second} {
				if want == "" {
					break
				}
				now := job.NextRunAt
				task := &core.Task{ID: core.NewID("task")}
				if err = s.StartLoopIteration(ctx, job, task, now); err != nil {
					t.Fatal(err)
				}
				if err = s.UpdateTaskStatus(ctx, task.ID, tc.taskStatus); err != nil {
					t.Fatal(err)
				}
				if _, err = s.RecordEvent(ctx, task.ID, "", "loop_outcome", tc.outcome); err != nil {
					t.Fatal(err)
				}
				if err = e.settleLoopIterationLocked(ctx, job, now.Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				job, err = s.GetLoopJob(ctx, job.ID)
				if err != nil || job.Status != want || job.Runs != iteration+1 || job.CurrentTaskID != "" {
					t.Fatalf("iteration %d: %+v want=%s err=%v", iteration+1, job, want, err)
				}
				attention := ""
				if tc.outcome == "BLOCKED" {
					attention = task.ID
				}
				if job.AttentionTaskID != attention {
					t.Fatalf("attention = %q, want %q for %s", job.AttentionTaskID, attention, tc.outcome)
				}
			}
		})
	}
}

func TestScheduledIterationPromptWithoutCompletionCriteria(t *testing.T) {
	e := &Engine{}
	task := &core.Task{Loop: &core.LoopConfig{JobID: "loop", Iteration: 1, MaxRounds: 1}}
	prompt, _, err := e.loopTurn(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	task.Loop.Workflow = testWorkflow()
	for _, text := range []string{prompt, workflowLoopPrompt(task, 0)} {
		if !strings.Contains(text, "No early-stop condition is configured") || !strings.Contains(text, "COMPLETE does not end the repeating plan") || strings.Contains(text, "Acceptance criteria:\n") {
			t.Fatalf("invented a completion target: %s", text)
		}
	}
	if text := scheduledLoopAssessment("queue empty"); !strings.Contains(text, "Acceptance criteria:\nqueue empty") {
		t.Fatal("explicit criteria no longer reach the model")
	}
}

// User decision: a failed workflow step is finished by the Leader within the
// current iteration, but the plan pauses before the next one.
func TestWorkflowLoopFailedStepFinishesIterationThenPauses(t *testing.T) {
	task := &core.Task{Loop: &core.LoopConfig{JobID: "loop", Iteration: 2, MaxRounds: 1, Workflow: testWorkflow()}}
	for _, text := range []string{workflowLoopPrompt(task, 1), workflowLoopPrompt(&core.Task{Loop: &core.LoopConfig{MaxRounds: 2, Workflow: testWorkflow()}}, 1)} {
		if !strings.Contains(text, "leader_takeover_tasks") || strings.Contains(text, "Do not do the steps yourself or use delegate_tasks") || strings.Contains(text, "Don't do the steps yourself or use delegate_tasks") {
			t.Fatalf("workflow Loop still contradicts Leader takeover: %s", text)
		}
	}
	for _, tc := range []struct {
		name  string
		child core.TaskStatus
		want  string
	}{{"completed steps continue", core.TaskCompleted, "active"}, {"failed step pauses next run", core.TaskFailed, "paused"}, {"stopped step pauses next run", core.TaskCancelled, "paused"}} {
		t.Run(tc.name, func(t *testing.T) {
			e, s := simpleLoopEngine(t)
			ctx := context.Background()
			job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "Run once", AssignedEmployeeID: "bot_frontend", Mode: "count", MaxRuns: 3})
			if err != nil {
				t.Fatal(err)
			}
			now := job.NextRunAt
			root := &core.Task{ID: core.NewID("task")}
			if err = s.StartLoopIteration(ctx, job, root, now); err != nil {
				t.Fatal(err)
			}
			child := &core.Task{ID: core.NewID("task"), ProjectID: root.ProjectID, ParentID: root.ID, ConversationID: root.ConversationID, AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "step"}
			if err = s.CreateTask(ctx, child); err != nil {
				t.Fatal(err)
			}
			for id, status := range map[string]core.TaskStatus{child.ID: tc.child, root.ID: core.TaskCompleted} {
				if err = s.UpdateTaskStatus(ctx, id, status); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = s.RecordEvent(ctx, root.ID, "", "loop_outcome", "COMPLETE"); err != nil {
				t.Fatal(err)
			}
			if err = e.settleLoopIterationLocked(ctx, job, now.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			job, err = s.GetLoopJob(ctx, job.ID)
			if err != nil || job.Status != tc.want || job.Runs != 1 || job.CurrentTaskID != "" || job.LastOutcome != "COMPLETE" {
				t.Fatalf("%+v err=%v", job, err)
			}
			if tc.want == "paused" && !strings.Contains(job.LastError, "coordinator finished this iteration") {
				t.Fatalf("pause reason does not explain the failed step: %q", job.LastError)
			}
		})
	}
}
