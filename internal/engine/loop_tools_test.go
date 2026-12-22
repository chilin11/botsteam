package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func loopToolEngine(t *testing.T) (*Engine, *store.Store) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	configureTestRoster(t, s)
	e := NewEngine(s, Options{PiPath: "/nonexistent/never-start", CleanupTimeout: time.Second})
	t.Cleanup(func() { e.Close(context.Background()) })
	return e, s
}

func TestLoopToolsMainBotCreatesSingleBotAndWorkflowLoops(t *testing.T) {
	ctx := context.Background()
	e, s := loopToolEngine(t)
	chat := &core.Task{ID: "chat-root", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "watch network"}
	if err := s.CreateTask(ctx, chat); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(3 * time.Hour).Local().Format("2006-01-02T15:04")
	args := json.RawMessage(`{"title":"Net watch","task":"Run ~/netwatch-mac/hourly_check.sh 60 and report stalls","every_minutes":60,"max_tokens":2000000,"ends_at":"` + end + `"}`)
	out, err := e.RuntimeTool(ctx, chat.ID, "loop_create", args)
	if err != nil {
		t.Fatal(err)
	}
	view := out.(map[string]any)["loop"].(loopToolView)
	job, _ := s.GetLoopJob(ctx, view.ID)
	if job == nil || job.Mode != "interval" || job.IntervalSeconds != 3600 || job.EmployeeID != "bot_frontend" || job.CreatedByTaskID != chat.ID || job.EndsAt == nil || job.MaxTokens != 2_000_000 || view.MaxTokens != job.MaxTokens || job.ConversationID == chat.ConversationID {
		t.Fatalf("Bot-created schedule: %+v", job)
	}
	// A replayed identical call returns the same plan instead of a duplicate.
	again, err := e.RuntimeTool(ctx, chat.ID, "loop_create", args)
	if err != nil || again.(map[string]any)["loop"].(loopToolView).ID != job.ID {
		t.Fatalf("replay duplicated plan: %v %v", again, err)
	}
	// End before the first run is rejected rather than silently never running.
	if _, err = e.RuntimeTool(ctx, chat.ID, "loop_create", json.RawMessage(`{"task":"x","every_minutes":60,"ends_at":"`+time.Now().Add(10*time.Minute).Local().Format("2006-01-02T15:04")+`"}`)); err == nil || !strings.Contains(err.Error(), "after the first run") {
		t.Fatalf("end before first run: %v", err)
	}

	flow := testWorkflow()
	flow.ID, flow.Revision = "", 0
	if err = s.SaveWorkflow(ctx, flow, 0); err != nil {
		t.Fatal(err)
	}
	out, err = e.RuntimeTool(ctx, chat.ID, "loop_create", json.RawMessage(`{"workflow":"Build Check","runs":2}`))
	if err != nil {
		t.Fatal(err)
	}
	wf, _ := s.GetLoopJob(ctx, out.(map[string]any)["loop"].(loopToolView).ID)
	if wf.WorkflowID != flow.ID || wf.RunMode != core.ModeLeader || wf.MaxRuns != 2 || wf.Workflow == nil {
		t.Fatalf("workflow Loop: %+v", wf)
	}
	listed, err := e.RuntimeTool(ctx, chat.ID, "loop_list", nil)
	if err != nil || len(listed.(map[string]any)["loops"].([]loopToolView)) != 2 {
		t.Fatalf("list: %v %v", listed, err)
	}
	if _, err = e.RuntimeTool(ctx, chat.ID, "loop_stop", json.RawMessage(`{"loop_id":"`+job.ID+`"}`)); err != nil {
		t.Fatal(err)
	}
	if stopped, _ := s.GetLoopJob(ctx, job.ID); stopped.Status != "paused" {
		t.Fatalf("stop: %+v", stopped)
	}
}

func TestLoopToolsRejectMembersAndLoopRuns(t *testing.T) {
	ctx := context.Background()
	e, s := loopToolEngine(t)
	parent := &core.Task{ID: "lead", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "Lead"}
	member := &core.Task{ID: "member", ProjectID: "proj_botsteam", ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Step"}
	for _, task := range []*core.Task{parent, member} {
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	args := json.RawMessage(`{"task":"again","runs":2}`)
	if _, err := e.RuntimeTool(ctx, member.ID, "loop_create", args); err == nil {
		t.Fatal("delegated member scheduled a Loop")
	}
	job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "tick", AssignedEmployeeID: "bot_frontend", Mode: "interval", IntervalSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	iteration := &core.Task{ID: core.NewID("task")}
	if err = s.StartLoopIteration(ctx, job, iteration, job.NextRunAt); err != nil {
		t.Fatal(err)
	}
	if _, err = e.RuntimeTool(ctx, iteration.ID, "loop_create", args); err == nil {
		t.Fatal("Loop run replicated itself")
	}
	if _, err = e.RuntimeTool(ctx, iteration.ID, "loop_stop", json.RawMessage(`{"loop_id":"`+job.ID+`"}`)); err == nil {
		t.Fatal("Loop run stopped a plan")
	}
}

func TestLoopEndTimeStopsAdmittingIterations(t *testing.T) {
	ctx := context.Background()
	e, s := loopToolEngine(t)
	end := time.Now().Add(90 * time.Second)
	job, err := e.CreateLoopJob(ctx, CreateLoopJobRequest{ProjectID: "proj_botsteam", Goal: "check", AssignedEmployeeID: "bot_frontend", Mode: "interval", IntervalSeconds: 60, EndsAt: &end})
	if err != nil {
		t.Fatal(err)
	}
	// Due at +60s but the App was busy/asleep until after the end: no late run.
	if err = e.DispatchLoops(ctx, end.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	latest, _ := s.GetLoopJob(ctx, job.ID)
	if latest.Status != "completed" || latest.Runs != 0 || latest.CurrentTaskID != "" {
		t.Fatalf("end time admitted a run: %+v", latest)
	}
}
