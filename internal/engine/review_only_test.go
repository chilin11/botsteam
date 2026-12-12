package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func TestEndedLeaderReviewRetry(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		for _, member := range []string{"", "bot_frontend"} {
			t.Run(fmt.Sprintf("readOnly=%t/reassign=%s", readOnly, member), func(t *testing.T) {
				e, s, parent, _ := planFixture(t)
				ctx := t.Context()
				gate := &core.Task{ID: "gate", Kind: core.TaskKindReview, ReadOnly: readOnly, ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "review"}
				if err := s.CreateTask(ctx, gate); err != nil {
					t.Fatal(err)
				}
				if err := s.UpdateTaskStatus(ctx, gate.ID, core.TaskFailed); err != nil {
					t.Fatal(err)
				}
				if err := s.UpdateTaskStatus(ctx, parent.ID, core.TaskCompleted); err != nil {
					t.Fatal(err)
				}
				c, err := s.TaskControl(ctx, gate.ID)
				if err != nil {
					t.Fatal(err)
				}
				next, err := e.RetryTask(ctx, gate.ID, RetryRequest{Revision: c.Revision, EmployeeID: member})
				if next != nil || err == nil || !strings.Contains(err.Error(), "waiting coordinator") {
					t.Fatal(next, err)
				}
			})
		}
	}
}

func TestWaitingLeaderLegacyReviewRetry(t *testing.T) {
	e, s, parent, leader := planFixture(t)
	ctx := context.WithValue(t.Context(), interactiveMacKey{}, true)
	leader.ctx = context.WithValue(leader.ctx, acpScopeKey{}, acpScope{task: parent.ID, leader: true})
	leader.phase = "waiting_children"
	e.opts.ACPTransport = func(func(string) string) piruntime.TransportFactory { return nil }
	acp, err := s.GetEmployee(ctx, "bot_reviewer")
	if err != nil {
		t.Fatal(err)
	}
	acp.ID, acp.Name, acp.ProviderID, acp.ModelID = "acp-reviewer", "ACP reviewer", core.ACPProviderID, "fixture"
	if err := s.UpsertEmployee(ctx, acp); err != nil {
		t.Fatal(err)
	}
	gate := &core.Task{ID: "gate", Kind: core.TaskKindReview, ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "review"}
	if err := s.CreateTask(ctx, gate); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, gate.ID, core.TaskFailed); err != nil {
		t.Fatal(err)
	}
	if next, err := e.RetryTask(ctx, gate.ID, RetryRequest{EmployeeID: acp.ID}); next != nil || !errors.Is(err, ErrLocalACPReviewUnsupported) {
		t.Fatal(next, err)
	}
	next, err := e.RetryTask(ctx, gate.ID, RetryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := s.GetTask(ctx, next.ID)
	if err != nil || persisted.ParentID != parent.ID || persisted.Kind != core.TaskKindReview || !persisted.ReadOnly {
		t.Fatal(persisted, err)
	}
}

func TestReviewGateLiveProfile(t *testing.T) {
	for _, change := range []string{"role", "capability", "acp"} {
		t.Run(change, func(t *testing.T) {
			e, s, parent, _ := planFixture(t)
			ctx := t.Context()
			admitted, err := s.GetEmployee(ctx, "bot_reviewer")
			if err != nil || !hasReviewCapability(admitted) {
				t.Fatal(admitted, err)
			}
			if change == "acp" {
				admitted.ProviderID, admitted.ModelID = core.ACPProviderID, "fixture"
				if err := s.UpsertEmployee(ctx, admitted); err != nil {
					t.Fatal(err)
				}
			}
			gate := &core.Task{ID: "gate", Kind: core.TaskKindReview, ReadOnly: true, ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: admitted.ID, Mode: core.ModeDirect, Title: "review"}
			if err := s.CreateTask(ctx, gate); err != nil {
				t.Fatal(err)
			}
			live := *admitted
			if change == "role" {
				live.Role = "backend"
			} else {
				live.ToolCapabilities = []string{"files"}
			}
			if err := s.UpsertEmployee(ctx, &live); err != nil {
				t.Fatal(err)
			}
			err = e.execute(&job{ctx: ctx, taskID: gate.ID, projectID: parent.ProjectID, admitted: admitted})
			if err == nil || !strings.Contains(err.Error(), "enabled reviewer") {
				t.Fatal(err)
			}
		})
	}
}

func TestReviewCapabilityRevokedInSlotQueue(t *testing.T) {
	e, s, parent := memoryFixture(t)
	configureTestRoster(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	p, err := s.GetProject(ctx, parent.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = t.TempDir()
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	var held []func()
	for range e.SchedulerStats().Limit {
		release, err := e.acquire(ctx, p.RootPath)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, release)
		defer release()
	}
	admitted, err := s.GetEmployee(ctx, "bot_reviewer")
	if err != nil {
		t.Fatal(err)
	}
	gate := &core.Task{ID: "queued-gate", Kind: core.TaskKindReview, ReadOnly: true, ParentID: parent.ID, ProjectID: p.ID, AssignedEmployeeID: admitted.ID, Mode: core.ModeDirect, Title: "review"}
	if err := s.CreateTask(ctx, gate); err != nil {
		t.Fatal(err)
	}
	events := make(chan core.Event, 8)
	e.SubscribeEvents(events)
	defer e.UnsubscribeEvents(events)
	done := make(chan error, 1)
	go func() { done <- e.execute(&job{ctx: ctx, taskID: gate.ID, projectID: p.ID, admitted: admitted}) }()
	select {
	case ev := <-events:
		if ev.Type != "task_phase" || !strings.Contains(ev.Payload, "run_slot_queue") {
			t.Fatal(ev)
		}
	case err := <-done:
		t.Fatal("not queued", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	live := *admitted
	live.ToolCapabilities = []string{"files"}
	if err := s.UpsertEmployee(ctx, &live); err != nil {
		t.Fatal(err)
	}
	for _, release := range held {
		release()
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "enabled reviewer") {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if got, err := s.GetTask(ctx, gate.ID); err != nil || got.Status != core.TaskFailed {
		t.Fatal(got, err)
	}
	if run, err := s.GetLatestRunByTask(ctx, gate.ID); err != nil || run != nil {
		t.Fatal(run, err)
	}
	if stats := e.SchedulerStats(); stats.Active != 0 || stats.Queued != 0 {
		t.Fatal(stats)
	}
}

func TestReviewerImplementationWithoutReviewCapability(t *testing.T) {
	e, s := offlineEngine(t, nil)
	defer s.Close()
	ctx := t.Context()
	emp, err := s.GetEmployee(ctx, "bot_reviewer")
	if err != nil {
		t.Fatal(err)
	}
	emp.ToolCapabilities = []string{"files"}
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "implement", ProjectID: "proj_botsteam", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "implement", Description: "implement"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := e.execute(&job{ctx: ctx, taskID: task.ID, projectID: task.ProjectID, admitted: emp}); err != nil {
		t.Fatal(err)
	}
	if got := awaitTask(t, s, task.ID); got.Status != core.TaskCompleted {
		t.Fatal(got)
	}
}

func TestLegacyGateToolIsolationAndCache(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	legacy := &core.Task{ID: "legacy-gate", Kind: core.TaskKindReview, ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "review"}
	if err := s.CreateTask(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	emp, err := s.GetEmployee(ctx, legacy.AssignedEmployeeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"delegate_tasks", "loop_create", "loop_stop", "context_compact", "memory_save", "memory_forget", "skill_save"} {
		if _, err := e.RuntimeTool(ctx, legacy.ID, name, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "review gate") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := e.RuntimeTool(ctx, legacy.ID, "skill_list", json.RawMessage(`{"query":"release"}`)); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, remote := range []bool{false, true} {
		for _, task := range []*core.Task{legacy, {ReadOnly: true}, {}} {
			env := map[string]string{}
			applyRunCacheEnv(env, task, emp, "same", sessionPlan{}, remote, "run")
			key := env["BOTSTEAM_CACHE_KEY"]
			if keys[key] || key == "" || (env["BOTSTEAM_REVIEW_ONLY"] == "1") != (task == legacy) || (env["BOTSTEAM_READ_ONLY"] == "1") != (task == legacy || task.ReadOnly) {
				t.Fatal(env)
			}
			keys[key] = true
		}
	}
}
