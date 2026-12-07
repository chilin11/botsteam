package acp_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func checkLeaderACP(t *testing.T, local context.Context, eng *engine.Engine, s *store.Store, p *core.Project, emp *core.Employee, trace string, submit func(engine.SubmitTaskRequest) *core.Task) {
	t.Helper()
	wire := context.Background() // no local-UI marker on a runtime callback
	leader, err := s.GetEmployee(local, p.LeaderEmployeeID)
	if err != nil || leader == nil {
		t.Fatal(err)
	}
	leader.ProviderID, leader.ModelID = "offline", "offline"
	if err = s.UpsertEmployee(local, leader); err != nil {
		t.Fatal(err)
	}
	start := func(ctx context.Context) *core.Task {
		t.Helper()
		parent, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Build the feature"})
		if err != nil {
			t.Fatal(err)
		}
		return parent
	}
	brief := []byte(`{"assigned_employee_id":"bot_researcher","title":"Open-source approaches","description":"Compare open-source approaches to handling 'Task goal: '","assessment":{"work_class":"standard","selection_reason":"Researcher owns external discovery","required_tools":["browser","files"]}}`)
	remote := start(wire)
	if _, err := eng.RuntimeTool(wire, remote.ID, "delegate_task", brief); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("remote Leader: %v", err)
	}
	if err := eng.CancelTask(local, remote.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SubmitTask(wire, engine.SubmitTaskRequest{ProjectID: p.ID, AssignedEmployeeID: emp.ID, Title: "remote chat"}); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("remote direct: %v", err)
	}
	parent := submit(engine.SubmitTaskRequest{ProjectID: p.ID, Title: "Build the feature", Mode: core.ModeLeader})
	defer eng.CancelTask(local, parent.ID)
	roster, err := eng.RuntimeTool(wire, parent.ID, "team_list", nil)
	raw, _ := json.Marshal(roster)
	if err != nil || !strings.Contains(string(raw), emp.ID) || !strings.Contains(string(raw), `"role":"researcher"`) || !strings.Contains(string(raw), `"tool_capabilities":["files","shell"]`) || !strings.Contains(string(raw), `"browser_runtime":"none"`) || !strings.Contains(string(raw), `"tool_runtime":"antigravity"`) {
		t.Fatalf("local roster: %s %v", raw, err)
	}
	if _, err = eng.DelegateSubtask(wire, parent.ID, emp.ID, "raw REST", "not a Leader callback", nil); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("unscoped delegation: %v", err)
	}
	first, err := eng.RuntimeTool(wire, parent.ID, "delegate_task", brief)
	if err != nil {
		t.Fatal(err)
	}
	id := first.(map[string]any)["task_id"].(string)
	wait := func(id string) string {
		t.Helper()
		for local.Err() == nil {
			task, err := s.GetTask(local, id)
			if err != nil || task == nil {
				t.Fatal(id, err)
			}
			if store.Terminal(task.Status) {
				if task.Status != core.TaskCompleted || task.ParentID != parent.ID {
					t.Fatalf("%s: %s %s", id, task.Status, task.ResultSummary)
				}
				events, err := s.ListEvents(local, id, 0, 500)
				if err != nil {
					t.Fatal(err)
				}
				for _, ev := range events {
					if ev.Type == "task_completed" {
						var v struct{ Reply string }
						if err = json.Unmarshal([]byte(ev.Payload), &v); err != nil {
							t.Fatal(err)
						}
						return v.Reply
					}
				}
				t.Fatal("missing delivery")
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal(local.Err())
		return ""
	}
	if reply := wait(id); !strings.Contains(reply, "Compare open-source approaches") {
		t.Fatal(reply)
	}
	resultArgs, _ := json.Marshal(map[string]string{"task_id": id})
	visible, err := eng.RuntimeTool(wire, parent.ID, "task_result", resultArgs)
	report, ok := visible.(map[string]any)
	if err != nil || !ok || report["reply_available"] != true || report["reply"] != wait(id) {
		t.Fatalf("coordinator cannot read the persisted ACP delivery: %v", err)
	}
	plan := engine.DelegationPlan{ID: "follow-up", Summary: "Address the remaining change", Tasks: []engine.PlannedWork{{
		Key: "fix", EmployeeID: emp.ID, Title: "Follow-up", Description: "Fix the edge case", Acceptance: "Tests pass", DependencyTaskIDs: []string{id},
		Assessment: &engine.WorkAssessment{Class: "routine", Reason: "Continue with native Antigravity", RequiredTools: []string{"files"}},
	}}}
	payload, _ := json.Marshal(plan)
	result, err := eng.RuntimeTool(wire, parent.ID, "delegate_tasks", payload)
	if err != nil {
		t.Fatal(err)
	}
	reply := wait(result.(*engine.PlanReceipt).Tasks[0].TaskID)
	for _, want := range []string{"Fix the edge case", "Tests pass", id, "Compare open-source approaches"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("missing %q in second delivery: %s", want, reply)
		}
	}
	// Both agy processes must accept their work before either may finish.
	for _, suffix := range []string{"-A", "-B", "-release"} {
		_ = os.Remove(trace + suffix)
	}
	defer os.WriteFile(trace+"-release", nil, 0600)
	parallel := engine.DelegationPlan{ID: "parallel", Summary: "Two independent checks", Tasks: []engine.PlannedWork{
		{Key: "a", EmployeeID: emp.ID, Title: "Check A", Description: "ACP_TEST_PARALLEL check A", Acceptance: "A reported",
			Assessment: &engine.WorkAssessment{Class: "routine", Reason: "Native Antigravity", RequiredTools: []string{"files"}}},
		{Key: "b", EmployeeID: emp.ID, Title: "Check B", Description: "ACP_TEST_PARALLEL check B", Acceptance: "B reported",
			Assessment: &engine.WorkAssessment{Class: "routine", Reason: "Native Antigravity", RequiredTools: []string{"files"}}},
	}}
	payload, _ = json.Marshal(parallel)
	result, err = eng.RuntimeTool(wire, parent.ID, "delegate_tasks", payload)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(7 * time.Second)
	for _, id := range []string{"-A", "-B"} {
		for {
			if _, err := os.Stat(trace + id); err == nil {
				break
			}
			if time.Now().After(until) || local.Err() != nil {
				t.Fatalf("Antigravity sibling %s never reached the prompt while the other was active", id)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err := os.WriteFile(trace+"-release", nil, 0600); err != nil {
		t.Fatal(err)
	}
	for i, node := range result.(*engine.PlanReceipt).Tasks {
		if reply := wait(node.TaskID); !strings.Contains(reply, "check "+string(rune('A'+i))) {
			t.Fatalf("parallel %d: %s", i, reply)
		}
	}
}
