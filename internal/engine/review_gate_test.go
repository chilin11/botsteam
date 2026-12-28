package engine

import (
	"botsteam/internal/core"
	"context"
	"encoding/json"
	"fmt"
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
	o.record("tool_execution_start", toolEvent("tool_execution_start", "edit", "unknown", "unknown.txt", false))
	o.record("tool_execution_end", []byte(`{"toolName":"edit","toolCallId":"unknown","outcomeUnconfirmed":true}`))
	o.record("tool_execution_end", []byte(`{"toolName":"bash","toolCallId":"unknown-shell","outcomeUnconfirmed":true}`))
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
	reviewed.ReviewScope = "changes"
	receipt, err := e.DelegatePlan(ctx, parent.ID, reviewed)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.Tasks) != 3 {
		t.Fatalf("review gate not appended: %+v", receipt.Tasks)
	}
	gate := receipt.Tasks[2]
	if gate.ReviewScope != "changes" || !gate.ReadOnly || gate.Kind != core.TaskKindReview || gate.EmployeeID != "bot_reviewer" || strings.Join(gate.DependsOn, ",") != "api,page" {
		t.Fatalf("bad gate node: %+v", gate)
	}
	stored, _ := s.GetTask(ctx, gate.TaskID)
	if stored == nil || !stored.ReadOnly || stored.Kind != core.TaskKindReview || len(stored.DependencyTaskIDs) != 2 || !strings.Contains(stored.Description, "Do not modify project files") {
		t.Fatalf("gate task not persisted with kind/dependencies: %+v", stored)
	}
	again, err := e.DelegatePlan(ctx, parent.ID, reviewed)
	if err != nil || len(again.Tasks) != 3 || again.Tasks[2].TaskID != gate.TaskID {
		t.Fatal("idempotent retry duplicated the gate", err)
	}
	reviewed.ReviewScope = "content"
	if _, err := e.DelegatePlan(ctx, parent.ID, reviewed); err == nil {
		t.Fatal("scope was not hashed")
	}
	explicit := samplePlan()
	explicit.Review = true
	if receipt, err = e.DelegatePlan(ctx, parent.ID, explicit); err != nil || len(receipt.Tasks) != 2 {
		t.Fatal("plan with an explicit reviewer received a second review", err)
	}
}

func TestIdleReviewGateSkipsWithoutStartingModel(t *testing.T) {
	for name, evidence := range map[string]string{
		"no changes":      "Engine observed no successful write/edit tool calls. Test results are model-reported only.",
		"missing version": "Engine observed no successful write/edit tool calls. Test results are model-reported only.",
		"files":           "Engine observed successful write/edit of the listed changed_files. Test results are model-reported only.",
		"shell":           "Engine observed no successful write/edit tool calls. " + shellObservedNote,
		"unobserved":      "Model-reported execution settled; verify in workspace",
	} {
		t.Run(name, func(t *testing.T) {
			e, s, parent := reviewFixture(t)
			p, _ := s.GetProject(t.Context(), parent.ProjectID)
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
			var settleErr error
			if name == "missing version" {
				settleErr = s.FinalizeTask(ctx, dep.ID, "", core.TaskCompleted, core.RunSettled, "done", "", h)
			} else {
				settleErr = s.FinalizeDelivery(ctx, dep.ID, "", core.TaskCompleted, core.RunSettled, "done", "", h, "", nil, newObservedChanges(p.RootPath).version())
			}
			if settleErr != nil {
				t.Fatal(settleErr)
			}
			review := &core.Task{ID: "gate", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_reviewer", Mode: core.ModeDirect, Title: "Review", Kind: core.TaskKindReview, DependencyTaskIDs: []string{dep.ID}}
			if err := s.CreateTask(ctx, review); err != nil {
				t.Fatal(err)
			}
			reviewTestScope(t, e, review, "changes")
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

func TestFailedShellCountsAsUntrackedActivity(t *testing.T) {
	o := newObservedChanges("/work/root")
	o.record("tool_execution_end", toolEvent("tool_execution_end", "bash", "b1", "", true))
	ev := o.evidence()
	if !strings.Contains(ev, shellAttemptedNote) || strings.Contains(ev, shellObservedNote) {
		t.Fatal(ev)
	}
	dep := &core.Task{Handoff: &core.HandoffContract{TestEvidence: ev}}
	if !reviewHasWork([]*core.Task{dep}) {
		t.Fatal("a failing shell command (e.g. gofmt -w && failing tests) let the review be skipped")
	}
	o.record("tool_execution_end", toolEvent("tool_execution_end", "bash", "b2", "", false))
	if ev = o.evidence(); !strings.Contains(ev, shellObservedNote) || strings.Contains(ev, shellAttemptedNote) {
		t.Fatal("successful shell must use the ran note", ev)
	}
}

func TestReviewPendingSurvivesAcknowledgedDelivery(t *testing.T) {
	e, db, parent, _ := planFixture(t)
	ctx := context.Background()
	settle := func(id, kind, result string, deps ...string) {
		t.Helper()
		child := &core.Task{ID: id, ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: id, Kind: kind, DependencyTaskIDs: deps}
		if err := db.CreateTask(ctx, child); err != nil {
			t.Fatal(err)
		}
		h := BuildHandoff(id, child.AssignedEmployeeID, "", result, "", nil, "", "", 1)
		if err := db.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, result, "", h); err != nil {
			t.Fatal(err)
		}
	}
	settle("work", "", "done")
	settle("gate", core.TaskKindReview, "CHANGES_REQUESTED\nOriginal finding", "work")
	_, cursor, err := e.resumePromptSince(ctx, parent, nil)
	if err != nil || cursor["gate"] == "" {
		t.Fatal(cursor, err)
	}
	check := func(pending bool) {
		t.Helper()
		for _, resume := range []func(context.Context, *core.Task, map[string]string, string) (string, map[string]string, error){e.resumeWithReads, e.structuredResume} {
			prompt, _, err := resume(ctx, parent, cursor, "")
			_, raw, ok := strings.Cut(prompt, "Delegation update (JSON):\n")
			var packet struct {
				Children []childState `json:"delegated_task_statuses"`
			}
			if err != nil || !ok || json.Unmarshal([]byte(raw), &packet) != nil || strings.Contains(prompt, "Original finding") {
				t.Fatal(err, prompt)
			}
			found := false
			for _, state := range packet.Children {
				if state.TaskID == "gate" {
					found = state.Verdict == "CHANGES_REQUESTED" && state.Reverify == pending
				}
			}
			if !found {
				t.Fatal(packet.Children)
			}
		}
	}
	settle("other", "", "done")
	settle("unrelated", core.TaskKindReview, "APPROVE", "other")
	settle("fix", "", "reported fixed", "work", "gate")
	check(true)
	settle("recheck", core.TaskKindReview, "APPROVE", "fix")
	check(false)
}

func TestResumeIncludesEveryDeliveryOfAFullReviewedPlan(t *testing.T) {
	rows := []core.Task{}
	for i := 0; i < 9; i++ {
		rows = append(rows, core.Task{ID: fmt.Sprintf("t%d", i), Status: core.TaskCompleted, ResultSummary: "short"})
	}
	out, omitted := readyDeliveries(rows)
	if len(out) != 9 || len(omitted) != 0 {
		t.Fatalf("8 implementation tasks + review must all resume: %d delivered, omitted %v", len(out), omitted)
	}
	raw, _ := json.Marshal(out)
	if len(raw) > 12*1024 {
		t.Fatal("total resume budget exceeded", len(raw))
	}
}

func TestDependencyMetadataBudgetNeverDropsFullReplies(t *testing.T) {
	const count = 8
	list := make([]dependencyOutcome, count)
	want := make([]string, count)
	for i := range list {
		files := []string{}
		for j := 0; j < 40; j++ {
			files = append(files, fmt.Sprintf("%s/%02d.go", strings.Repeat("deep/", 49), j))
		}
		want[i] = strings.Repeat("设计细节😀\n", 6000) + fmt.Sprint(i)
		list[i] = dependencyOutcome{TaskID: fmt.Sprintf("t%d", i), Title: strings.Repeat("T", 100), Reply: want[i], ReplyMode: dependencyInline, ChangedFiles: files, Evidence: strings.Repeat("e", 400), Blockers: strings.Repeat("b", 600)}
	}
	bounded := boundDependencyMetadata(list, dependencyMetadataBudget)
	metadata := make([]dependencyOutcome, len(bounded))
	copy(metadata, bounded)
	for i, dep := range bounded {
		if dep.TaskID != fmt.Sprintf("t%d", i) || dep.ReplyMode != dependencyInline || dep.Reply != want[i] || !dep.Truncated {
			t.Fatalf("dependency %d lost identity or part of its reply", i)
		}
		metadata[i].Reply = ""
	}
	if raw, _ := json.Marshal(metadata); len(raw) > dependencyMetadataBudget {
		t.Fatalf("metadata exceeded budget: %d", len(raw))
	}
	small := []dependencyOutcome{{TaskID: "x", Reply: "ok", ReplyMode: dependencyInline}}
	if got := boundDependencyMetadata(small, dependencyMetadataBudget); got[0].Truncated {
		t.Fatal("small outcomes must be untouched")
	}

}

func TestReviewGateRejectsUntrackedToolEffects(t *testing.T) {
	for _, raw := range []string{`{"toolName":"computer_action"}`, `{"toolName":"preview_service","args":{"action":"start"}}`, `{"toolName":"GenerateImages","args":{"output_path":"private.png"}}`} {
		t.Run(raw, func(t *testing.T) {
			e, s, parent := reviewFixture(t)
			p, _ := s.GetProject(t.Context(), parent.ProjectID)
			ctx := t.Context()
			o := newObservedChanges(p.RootPath)
			payload := toolEventPayload([]byte(raw))
			o.record("tool_execution_start", []byte(payload))
			if o.version().PathsComplete || strings.Contains(payload, "private.png") {
				t.Fatal(payload, o.version())
			}
			dep := &core.Task{ID: "member", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Title: "member", Mode: core.ModeDirect}
			if err := s.CreateTask(ctx, dep); err != nil {
				t.Fatal(err)
			}
			if _, err := s.RecordEvent(ctx, dep.ID, "", "tool_execution_start", payload); err != nil {
				t.Fatal(err)
			}
			clean := newObservedChanges(p.RootPath)
			h := BuildHandoff(dep.ID, dep.AssignedEmployeeID, "", "done", "", nil, clean.evidence(), "", 1)
			if err := s.FinalizeDelivery(ctx, dep.ID, "", core.TaskCompleted, core.RunSettled, "done", "", h, "", nil, clean.version()); err != nil {
				t.Fatal(err)
			}
			gate := &core.Task{ID: "gate", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_reviewer", Kind: core.TaskKindReview, ReadOnly: true, Title: "review", Mode: core.ModeDirect, DependencyTaskIDs: []string{dep.ID}}
			if err := s.CreateTask(ctx, gate); err != nil {
				t.Fatal(err)
			}
			reviewTestScope(t, e, gate, "changes")
			if skipped, err := e.skipIdleReview(ctx, gate); err != nil || skipped {
				t.Fatal("unsafe historical tool skipped", err)
			}
		})
	}
}
