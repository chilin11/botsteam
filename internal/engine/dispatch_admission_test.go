package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func revokeTestBot(t *testing.T, s *store.Store, id string, disabled bool) {
	t.Helper()
	ctx := context.Background()
	emp, err := s.GetEmployee(ctx, id)
	if err != nil || emp == nil {
		t.Fatalf("get Bot %s: %v", id, err)
	}
	emp.Disabled = disabled
	if !disabled {
		emp.ProviderID, emp.ModelID = "default", "claude-sonnet-4"
	}
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
}

func TestDispatchRejectsUnavailableTargetsBeforeCommittingWork(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		disabled bool
		want     error
	}{
		{"disabled", true, ErrEmployeeDisabled}, {"placeholder", false, ErrModelNotConfigured},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, s, parent, _ := planFixture(t)
			const target = "bot_reviewer"
			selection := &core.ModelSelection{ProviderID: "override", ModelID: "chosen", ThinkingLevel: "off"}
			if _, err := s.UpdateConversationModel(ctx, parent.ConversationID, parent.ProjectID, target, 0, selection); err != nil {
				t.Fatal(err)
			}
			wf := testWorkflow()
			wf.ID = ""
			if err := s.SaveWorkflow(ctx, wf, 0); err != nil {
				t.Fatal(err)
			}
			planReq := CreateLoopJobRequest{ProjectID: parent.ProjectID, WorkflowID: wf.ID, Mode: "interval", IntervalSeconds: 60}
			job, err := e.CreateLoopJob(ctx, planReq)
			if err != nil {
				t.Fatal(err)
			}
			revokeTestBot(t, s, target, tc.disabled)
			check := func(label string, err error) {
				t.Helper()
				if !errors.Is(err, tc.want) {
					t.Fatalf("%s: got %v, want %v", label, err, tc.want)
				}
			}
			for _, tool := range []string{"team_list", "workflow_list"} {
				res, err := e.RuntimeTool(ctx, parent.ID, tool, json.RawMessage(`{}`))
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(res)
				if strings.Contains(string(raw), target) {
					t.Fatalf("%s exposed %s: %s", tool, target, raw)
				}
			}
			project, _ := s.GetProject(ctx, parent.ProjectID)
			leader, _ := s.GetEmployee(ctx, parent.AssignedEmployeeID)
			prompt, _, _, err := e.assemble(ctx, parent, project, leader, project.RootPath)
			if err != nil || strings.Contains(prompt.context, `"id":"`+target+`"`) || strings.Contains(prompt.context, `"review_gate_member_id":"`+target+`"`) {
				t.Fatalf("startup context advertised unavailable reviewer: %v", err)
			}
			for _, channel := range []string{core.ChannelProject, core.ChannelDirect} {
				_, err = e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: parent.ProjectID, ConversationID: parent.ConversationID, Title: "stale choice", Channel: channel, AssignedEmployeeID: target})
				check(channel, err)
			}
			_, err = e.DelegateSubtask(ctx, parent.ID, target, "single", "", nil)
			check("single", err)
			_, err = e.DelegatePlan(ctx, parent.ID, samplePlan())
			check("batch", err)
			// Simulate a stale preflight: the first child is valid; rejecting the
			// second inside the transaction must roll back the first and all receipts.
			var children []*core.Task
			for _, id := range []string{"bot_frontend", target} {
				children = append(children, &core.Task{ID: core.NewID("task"), ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: id, Mode: core.ModeDirect, Title: id})
			}
			check("transactional batch", s.CreateDispatchTasks(ctx, children, `{}`))
			review := implementationOnlyPlan("gate")
			review.Review = true
			if _, err := e.DelegatePlan(ctx, parent.ID, review); err == nil {
				t.Fatal("unavailable requested review silently dropped")
			}
			_, err = e.workflowRun(ctx, parent, json.RawMessage(`{"workflow":"Build Check","goal":"do not reroute"}`))
			check("saved workflow", err)
			_, err = e.CreateLoopJob(ctx, planReq)
			check("new workflow loop", err)
			check("transactional iteration", s.StartLoopIteration(ctx, job, &core.Task{}, job.NextRunAt))
			if err = e.DispatchLoops(ctx, job.NextRunAt); err != nil {
				t.Fatal(err)
			}
			paused, err := s.GetLoopJob(ctx, job.ID)
			if err != nil || paused.Status != "paused" || paused.Runs != 0 || !strings.Contains(paused.LastError, target) {
				t.Fatalf("stale loop fired: %+v %v", paused, err)
			}
			_, err = e.SetLoopJobActive(ctx, paused.ID, paused.Revision, true)
			check("resume", err)
			revokeTestBot(t, s, parent.AssignedEmployeeID, tc.disabled)
			_, err = e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: parent.ProjectID, Mode: core.ModeLeader, Title: "team"})
			check("team", err)
			rows, err := s.ListTasksByProject(ctx, parent.ProjectID)
			if err != nil || len(rows) != 1 {
				t.Fatalf("rejection left partial tasks: %+v %v", rows, err)
			}
			receipts, err := s.TaskPlans(ctx, parent.ID)
			if err != nil || len(receipts) != 0 {
				t.Fatal("rejection left receipts", receipts, err)
			}
		})
	}
}

func TestAlreadyDispatchedChildAndYieldedLeaderCanFinishAfterRevocation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	e, s := offlineEngine(t, func(ctx context.Context, task *core.Task, _ *core.Project, _ *core.Employee, _ string) (RunSetup, error) {
		if task.Mode == core.ModeLeader {
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-ctx.Done():
				return RunSetup{}, ctx.Err()
			}
		}
		return RunSetup{}, nil
	})
	parent, err := e.SubmitTask(ctx, SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeLeader, Title: "finish existing work"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	child, err := e.DelegateSubtask(ctx, parent.ID, "bot_frontend", "already admitted", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	revokeTestBot(t, s, parent.AssignedEmployeeID, true)
	revokeTestBot(t, s, child.AssignedEmployeeID, false)
	close(release)
	for _, id := range []string{child.ID, parent.ID} {
		if got := awaitTask(t, s, id); got.Status != core.TaskCompleted {
			t.Fatalf("admitted task did not finish: %+v", got)
		}
	}
	if _, err := e.RetryTask(ctx, child.ID, RetryRequest{}); !errors.Is(err, ErrModelNotConfigured) {
		t.Fatal("retry bypassed revocation", err)
	}
	if _, err := e.RetryTask(ctx, child.ID, RetryRequest{EmployeeID: parent.AssignedEmployeeID}); !errors.Is(err, ErrEmployeeDisabled) {
		t.Fatal("reassignment bypassed revocation", err)
	}
}
