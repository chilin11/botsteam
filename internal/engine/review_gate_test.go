package engine

import (
	"botsteam/internal/core"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func toolEvent(kind, name, id, path string, failed bool) []byte {
	raw, _ := json.Marshal(map[string]any{"type": kind, "toolName": name, "toolCallId": id, "args": map[string]any{"path": path}, "isError": failed})
	return raw
}

func TestObservedChangesOnlyCountSuccessfulWrites(t *testing.T) {
	o := newObservedChanges("/work/root")
	o.record("tool_execution_start", toolEvent("tool_execution_start", "write", "w1", "src/a.go", false))
	o.record("tool_execution_end", toolEvent("tool_execution_end", "write", "w1", "", false))
	o.record("tool_execution_start", toolEvent("tool_execution_start", "edit", "e1", "/work/root/web/b.js", false))
	o.record("tool_execution_end", toolEvent("tool_execution_end", "edit", "e1", "", false))
	o.record("tool_execution_start", toolEvent("tool_execution_start", "edit", "e2", "failed.txt", false))
	o.record("tool_execution_end", toolEvent("tool_execution_end", "edit", "e2", "", true))
	o.record("tool_execution_start", toolEvent("tool_execution_start", "read", "r1", "read.txt", false))
	o.record("tool_execution_end", toolEvent("tool_execution_end", "read", "r1", "", false))
	o.record("tool_execution_start", toolEvent("tool_execution_start", "write", "w2", "src/a.go", false))
	o.record("tool_execution_end", toolEvent("tool_execution_end", "write", "w2", "", false))
	if strings.Join(o.files, ",") != "src/a.go,web/b.js" || o.shell {
		t.Fatalf("unexpected observation: %v shell=%t", o.files, o.shell)
	}
	if !strings.HasPrefix(o.evidence(), "Engine observed successful write/edit") || strings.Contains(o.evidence(), shellObservedNote) {
		t.Fatal(o.evidence())
	}
	o.record("tool_execution_end", toolEvent("tool_execution_end", "bash", "b1", "", false))
	if !o.shell || !strings.Contains(o.evidence(), shellObservedNote) {
		t.Fatal("successful shell command not reported as untracked effects")
	}
}

func TestMemberFocusIsFirstParagraphAndBounded(t *testing.T) {
	if got := memberFocus("  数据库专家：负责\nSQL 调优。\n\n第二段不应出现"); got != "数据库专家：负责 SQL 调优。" {
		t.Fatal(got)
	}
	long := memberFocus(strings.Repeat("长", 400))
	if len(long) > memberFocusBytes+len("…") || !strings.HasSuffix(long, "…") {
		t.Fatal(len(long))
	}
}

func implementationOnlyPlan(id string) DelegationPlan {
	return DelegationPlan{ID: id, Summary: "Build API and page", Tasks: []PlannedWork{
		{Key: "api", EmployeeID: "bot_backend_senior", Title: "API", Description: "Write handler", Acceptance: "go test passes"},
		{Key: "page", EmployeeID: "bot_frontend", Title: "Page", Description: "Write page", Acceptance: "Page reads API", DependsOn: []string{"api"}},
	}}
}

func TestDelegatePlanAppendsReviewGateOnlyWhenLeaderAsks(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	plain, err := e.DelegatePlan(ctx, parent.ID, implementationOnlyPlan("small-v1"))
	if err != nil || len(plain.Tasks) != 2 {
		t.Fatal("review was forced without the Leader asking for it", err)
	}
	reviewed := implementationOnlyPlan("impl-v1")
	reviewed.Review = true
	receipt, err := e.DelegatePlan(ctx, parent.ID, reviewed)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.Tasks) != 3 {
		t.Fatalf("review gate not appended: %+v", receipt.Tasks)
	}
	gate := receipt.Tasks[2]
	if gate.Kind != core.TaskKindReview || gate.EmployeeID != "bot_reviewer" || strings.Join(gate.DependsOn, ",") != "api,page" {
		t.Fatalf("bad gate node: %+v", gate)
	}
	stored, _ := s.GetTask(ctx, gate.TaskID)
	if stored == nil || stored.Kind != core.TaskKindReview || len(stored.DependencyTaskIDs) != 2 || !strings.Contains(stored.Description, "Do not modify project files") {
		t.Fatalf("gate task not persisted with kind/dependencies: %+v", stored)
	}
	again, err := e.DelegatePlan(ctx, parent.ID, reviewed)
	if err != nil || len(again.Tasks) != 3 || again.Tasks[2].TaskID != gate.TaskID {
		t.Fatal("idempotent retry duplicated the gate", err)
	}
	explicit := samplePlan()
	explicit.Review = true
	if receipt, err = e.DelegatePlan(ctx, parent.ID, explicit); err != nil || len(receipt.Tasks) != 2 {
		t.Fatal("plan with an explicit reviewer received a second review", err)
	}
}

func TestIdleReviewGateSkipsWithoutStartingModel(t *testing.T) {
	for name, evidence := range map[string]string{
		"no changes": "Engine observed no successful write/edit tool calls. Test results are model-reported only.",
		"files":      "Engine observed successful write/edit of the listed changed_files. Test results are model-reported only.",
		"shell":      "Engine observed no successful write/edit tool calls. " + shellObservedNote,
		"unobserved": "Model-reported execution settled; verify in workspace",
	} {
		t.Run(name, func(t *testing.T) {
			e, s, parent, _ := planFixture(t)
			ctx := context.Background()
			dep := &core.Task{ID: "impl", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Impl"}
			if err := s.CreateTask(ctx, dep); err != nil {
				t.Fatal(err)
			}
			var files []string
			if name == "files" {
				files = []string{"index.html"}
			}
			h := BuildHandoff(dep.ID, dep.AssignedEmployeeID, "", "done", "", files, evidence, "", 1)
			if err := s.FinalizeTask(ctx, dep.ID, "", core.TaskCompleted, core.RunSettled, "done", "", h); err != nil {
				t.Fatal(err)
			}
			review := &core.Task{ID: "gate", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "Review", Kind: core.TaskKindReview, DependencyTaskIDs: []string{dep.ID}}
			if err := s.CreateTask(ctx, review); err != nil {
				t.Fatal(err)
			}
			skipped, err := e.skipIdleReview(ctx, review)
			if err != nil || skipped != (name == "no changes") {
				t.Fatalf("skipped=%t err=%v", skipped, err)
			}
			latest, _ := s.GetTask(ctx, review.ID)
			if skipped && (latest.Status != core.TaskCompleted || !strings.HasPrefix(latest.ResultSummary, reviewSkippedPrefix)) {
				t.Fatalf("skip not persisted: %+v", latest)
			}
			if !skipped && latest.Status != core.TaskPending {
				t.Fatal("review with work was settled without running", latest.Status)
			}
		})
	}
}

func TestFailedDependencyNamesTheUpstream(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	dep := &core.Task{ID: "impl", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Build page"}
	if err := s.CreateTask(ctx, dep); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTask(ctx, dep.ID, "", core.TaskFailed, core.RunFailed, "boom", "boom", nil); err != nil {
		t.Fatal(err)
	}
	child := &core.Task{ID: "next", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "Review", DependencyTaskIDs: []string{dep.ID}}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := e.ExecuteTask(ctx, child.ID); err == nil {
		t.Fatal("downstream of a failed task executed")
	}
	latest, _ := s.GetTask(ctx, child.ID)
	if latest.Status != core.TaskFailed || !strings.Contains(latest.ResultSummary, `Not executed: dependency "Build page"`) {
		t.Fatalf("unclear failure summary: %s %q", latest.Status, latest.ResultSummary)
	}
}

func TestFullEightTaskPlanCanAppendReview(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	plan := DelegationPlan{ID: "full-review", Summary: "Eight independent changes", Review: true}
	for _, key := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		plan.Tasks = append(plan.Tasks, PlannedWork{Key: key, EmployeeID: "bot_frontend", Title: "Change " + key, Description: "Own one file", Acceptance: "Targeted check"})
	}
	receipt, err := e.DelegatePlan(context.Background(), parent.ID, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.Tasks) != 9 {
		t.Fatalf("got %d tasks", len(receipt.Tasks))
	}
	gate, err := s.GetTask(context.Background(), receipt.Tasks[8].TaskID)
	if err != nil || gate == nil || gate.Kind != core.TaskKindReview || len(gate.DependencyTaskIDs) != 8 {
		t.Fatalf("review gate: %+v, %v", gate, err)
	}
}
