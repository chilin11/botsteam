package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestPlanOwnedPathsConflictDetectionAndSerialization(t *testing.T) {
	e, _, parent, _ := planFixture(t)
	ctx := context.Background()

	// Concurrent tasks with overlapping file or directory owned_paths must fail upfront.
	conflictCases := []struct {
		name string
		a, b []string
	}{
		{"exact_match", []string{"gui/src/dx12fg.cpp"}, []string{"./gui/src/dx12fg.cpp"}},
		{"case_variant", []string{"gui/src/DX12FG.cpp"}, []string{"gui/src/dx12fg.cpp"}},
		{"dir_prefix", []string{"gui/src/qml"}, []string{"gui/src/qml/HudOverlay.qml"}},
	}
	for _, tc := range conflictCases {
		t.Run(tc.name, func(t *testing.T) {
			plan := DelegationPlan{
				ID:      "conflict-" + tc.name,
				Summary: "Overlapping scopes",
				Tasks: []PlannedWork{
					{Key: "a", EmployeeID: "bot_backend_senior", Title: "Task A", Description: "Do A", Acceptance: "A done", OwnedPaths: tc.a},
					{Key: "b", EmployeeID: "bot_frontend", Title: "Task B", Description: "Do B", Acceptance: "B done", OwnedPaths: tc.b},
				},
			}
			if _, err := e.DelegatePlan(ctx, parent.ID, plan); err == nil || !strings.Contains(err.Error(), "overlapping owned_paths") {
				t.Fatalf("expected overlap rejection, got %v", err)
			}
		})
	}

	// read_only tasks cannot declare owned_paths.
	roPlan := DelegationPlan{
		ID:      "ro-owned",
		Summary: "Invalid read_only owned_paths",
		Tasks: []PlannedWork{
			{Key: "ro", EmployeeID: "bot_backend_senior", Title: "Audit", Description: "Inspect", Acceptance: "Report", ReadOnly: true, OwnedPaths: []string{"gui/src"}},
		},
	}
	if _, err := e.DelegatePlan(ctx, parent.ID, roPlan); err == nil || !strings.Contains(err.Error(), "read_only") {
		t.Fatalf("expected read_only owned_paths rejection, got %v", err)
	}

	// Overlapping owned_paths ARE allowed when serialized via depends_on.
	serialPlan := DelegationPlan{
		ID:            "serialized-ok",
		Summary:       "Batch 1 + Batch 2 wiring",
		SharedContext: "Build check: c++ -std=c++11 -fsyntax-only. Donor repo: .reference/chiaki-ng-kbm.",
		Tasks: []PlannedWork{
			{Key: "core", EmployeeID: "bot_backend_senior", Title: "Core services", Description: "Build core", Acceptance: "Core ready", OwnedPaths: []string{"gui/include/configstore.h", "gui/src/configstore.cpp"}},
			{Key: "ui", EmployeeID: "bot_frontend", Title: "QML HUD", Description: "Build HUD", Acceptance: "HUD ready", OwnedPaths: []string{"gui/src/qml"}},
			{Key: "wire", EmployeeID: "bot_backend_senior", Title: "Wire together", Description: "Wire core and UI", Acceptance: "Wired", DependsOn: []string{"core", "ui"}, OwnedPaths: []string{"gui/src/configstore.cpp", "gui/CMakeLists.txt"}},
		},
	}
	receipt, err := e.DelegatePlan(ctx, parent.ID, serialPlan)
	if err != nil {
		t.Fatalf("serialized plan should succeed: %v", err)
	}
	if receipt.SharedContext != serialPlan.SharedContext || len(receipt.Tasks) != 3 {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	if got := e.TaskOwnedPaths(ctx, &core.Task{ID: receipt.Tasks[0].TaskID, ParentID: parent.ID}); len(got) != 2 {
		t.Fatalf("TaskOwnedPaths mismatch: %v", got)
	}
}

func TestBatchSharedContextInCachePrefixAndParallelSiblingsAfterTaskID(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	shared := "SHARED_CONTRACT_SENTINEL: donor at .reference/chiaki-ng-kbm and contract.go:40"
	plan := DelegationPlan{
		ID:            "parallel-batch",
		Summary:       "Two concurrent modules",
		SharedContext: shared,
		Tasks: []PlannedWork{
			{Key: "mod_a", EmployeeID: "bot_backend_senior", Title: "Module A", Description: "Implement A", Acceptance: "A done", OwnedPaths: []string{"gui/src/a.cpp"}},
			{Key: "mod_b", EmployeeID: "bot_backend_senior", Title: "Module B", Description: "Implement B", Acceptance: "B done", OwnedPaths: []string{"gui/src/b.cpp"}},
		},
	}
	receipt, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil {
		t.Fatal(err)
	}
	proj, _ := s.GetProject(ctx, parent.ProjectID)
	emp, _ := s.GetEmployee(ctx, "bot_backend_senior")
	taskA, _ := s.GetTask(ctx, receipt.Tasks[0].TaskID)
	taskB, _ := s.GetTask(ctx, receipt.Tasks[1].TaskID)
	reads := dispatchReads{root: proj.RootPath}
	reads.record("tool_execution_end", "read_batch", "batch", false, false, []byte(`{"toolItems":[{"path":"gui/src/a.cpp","status":"ok","lines":"1-44"},{"path":"gui/src/b.cpp","status":"ok","lines":"52-88"},{"path":"contract.go","status":"ok","lines":"1-80"},{"path":"uncited.go","status":"ok","lines":"1-10"}]}`))
	ctx = reads.freeze(ctx, parent)
	reads.record("tool_execution_start", "write", "change", false, false, nil)

	pA, _, _, err := e.assemble(ctx, taskA, proj, emp, proj.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	pB, _, _, err := e.assemble(ctx, taskB, proj, emp, proj.RootPath)
	if err != nil {
		t.Fatal(err)
	}

	// batch_shared_context must appear BEFORE task_id and match byte-for-byte across siblings.
	idxSharedA := strings.Index(pA.context, shared)
	idxTaskA := strings.Index(pA.context, `"task_id"`)
	idxSiblingsA := strings.Index(pA.context, `"parallel_siblings"`)
	if idxSharedA < 0 || idxTaskA < 0 || idxSharedA > idxTaskA {
		t.Fatalf("shared_context must precede task_id for prompt caching: shared=%d task_id=%d", idxSharedA, idxTaskA)
	}
	if idxSiblingsA < 0 || idxSiblingsA < idxTaskA {
		t.Fatalf("parallel_siblings must follow task_id: siblings=%d task_id=%d", idxSiblingsA, idxTaskA)
	}
	prefixA, _, _ := strings.Cut(pA.context, `"task_id"`)
	prefixB, _, _ := strings.Cut(pB.context, `"task_id"`)
	if prefixA != prefixB {
		t.Fatalf("shared cache prefix diverged between sibling shards:\nA: %s\nB: %s", prefixA, prefixB)
	}
	for i, p := range []promptPayload{pA, pB} {
		child := []*core.Task{taskA, taskB}[i]
		if p.dispatchHint == nil || len(p.dispatchHint.Read.Files) != 2 || p.dispatchHint.Read.Files[0].Path != receipt.Tasks[i].OwnedPaths[0] || p.dispatchHint.Read.Files[1].Path != "contract.go" {
			t.Fatal("wrong dispatch paths", i)
		}
		for _, text := range []string{p.full, newTurnPrompt(child, p, nil, "", nil, sessionMarker{})} {
			if strings.Count(text, `"suggested_read_batch"`) != 1 || strings.Index(text, `"suggested_read_batch"`) < strings.Index(text, `"task_id"`) || !strings.Contains(text, `[[28,52]]`) || strings.Contains(text, "uncited.go") || strings.Contains(p.system, "suggested_read_batch") {
				t.Fatal("unsafe member suggestion", i)
			}
		}
	}
	// Task A should see Task B's title and owned_paths in parallel_siblings.
	if !strings.Contains(pA.context, "Module B") || !strings.Contains(pA.context, "gui/src/b.cpp") {
		t.Fatalf("Task A missing sibling B awareness: %s", pA.context)
	}
}

func TestCrossTurnSameConversationDependencyAllowedWhileOtherConvRejected(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()

	// Create Turn 1 (earlier completed root in the SAME conversation) with a completed architect child.
	turn1 := &core.Task{
		ID:                 core.NewID("task"),
		ProjectID:          parent.ProjectID,
		ConversationID:     parent.ConversationID,
		Channel:            core.ChannelProject,
		AssignedEmployeeID: parent.AssignedEmployeeID,
		Mode:               core.ModeLeader,
		Title:              "Turn 1 Design",
		CreatedAt:          parent.CreatedAt.Add(-10 * time.Minute),
	}
	if err := s.CreateTask(ctx, turn1); err != nil {
		t.Fatal(err)
	}
	arch := &core.Task{
		ID:                 core.NewID("task"),
		ProjectID:          parent.ProjectID,
		ParentID:           turn1.ID,
		AssignedEmployeeID: "bot_architect",
		Mode:               core.ModeDirect,
		Title:              "Architecture contract",
		CreatedAt:          parent.CreatedAt.Add(-9 * time.Minute),
	}
	if err := s.CreateTask(ctx, arch); err != nil {
		t.Fatal(err)
	}
	const archReply = "ADR-01: keep single feedback writer and 4ms kbm loop."
	if err := s.FinalizeTaskWithReply(ctx, arch.ID, "", core.TaskCompleted, core.RunSettled, archReply, "", BuildHandoff(arch.ID, arch.AssignedEmployeeID, "", archReply, "struct FeedbackMux {}", []string{"docs/architecture-design.md"}, "reviewed", "", 1), archReply); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTaskWithReply(ctx, turn1.ID, "", core.TaskCompleted, core.RunSettled, "Design complete", "", nil, "Design complete"); err != nil {
		t.Fatal(err)
	}

	// Create another conversation's completed task (must remain isolated and rejected).
	otherConv, err := s.CreateConversation(ctx, parent.ProjectID, "Other thread")
	if err != nil {
		t.Fatal(err)
	}
	otherRoot := &core.Task{
		ID:                 core.NewID("task"),
		ProjectID:          parent.ProjectID,
		ConversationID:     otherConv.ID,
		Channel:            core.ChannelProject,
		AssignedEmployeeID: parent.AssignedEmployeeID,
		Mode:               core.ModeLeader,
		Title:              "Other convo",
		CreatedAt:          parent.CreatedAt.Add(-10 * time.Minute),
	}
	if err := s.CreateTask(ctx, otherRoot); err != nil {
		t.Fatal(err)
	}
	otherChild := &core.Task{
		ID:                 core.NewID("task"),
		ProjectID:          parent.ProjectID,
		ParentID:           otherRoot.ID,
		AssignedEmployeeID: "bot_architect",
		Mode:               core.ModeDirect,
		Title:              "Other secret design",
		CreatedAt:          parent.CreatedAt.Add(-9 * time.Minute),
	}
	if err := s.CreateTask(ctx, otherChild); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTaskWithReply(ctx, otherChild.ID, "", core.TaskCompleted, core.RunSettled, "OTHER_SECRET", "", nil, "OTHER_SECRET"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinalizeTaskWithReply(ctx, otherRoot.ID, "", core.TaskCompleted, core.RunSettled, "done", "", nil, "done"); err != nil {
		t.Fatal(err)
	}

	// Reject cross-conversation dependency.
	badPlan := DelegationPlan{
		ID:      "bad-cross-conv",
		Summary: "Should reject other conversation",
		Tasks: []PlannedWork{
			{Key: "impl", EmployeeID: "bot_backend_senior", Title: "Impl", Description: "Build", Acceptance: "Done", DependencyTaskIDs: []string{otherChild.ID}},
		},
	}
	if _, err := e.DelegatePlan(ctx, parent.ID, badPlan); err == nil {
		t.Fatal("cross-conversation dependency must be rejected")
	}

	// Accept earlier settled turn deliverable in the SAME conversation.
	goodPlan := DelegationPlan{
		ID:      "cross-turn-ok",
		Summary: "Consume Turn 1 architect contract",
		Tasks: []PlannedWork{
			{Key: "impl", EmployeeID: "bot_backend_senior", Title: "Impl", Description: "Build", Acceptance: "Done", DependencyTaskIDs: []string{arch.ID}},
		},
	}
	receipt, err := e.DelegatePlan(ctx, parent.ID, goodPlan)
	if err != nil {
		t.Fatalf("same-conversation prior-turn dependency failed: %v", err)
	}
	child, _ := s.GetTask(ctx, receipt.Tasks[0].TaskID)
	proj, _ := s.GetProject(ctx, parent.ProjectID)
	emp, _ := s.GetEmployee(ctx, "bot_backend_senior")
	prompt, _, _, err := e.assemble(ctx, child, proj, emp, proj.RootPath)
	if err != nil {
		t.Fatalf("assemble with cross-turn dependency failed: %v", err)
	}
	if !strings.Contains(prompt.full, archReply) || !strings.Contains(prompt.full, "FeedbackMux") {
		t.Fatalf("expected prior-turn reply and api_spec in prompt, got: %s", prompt.full)
	}
}

func TestReadyDeliveriesPreserveChangedFilesWithinBudget(t *testing.T) {
	files := make([]string, 15)
	for i := range files {
		files[i] = fmt.Sprintf("gui/src/module_%02d.cpp", i)
	}
	rows := []core.Task{{
		ID:            "child-many-files",
		Status:        core.TaskCompleted,
		ResultSummary: "Implemented 15 files cleanly with syntax checks passing.",
		Handoff: &core.HandoffContract{
			Revision:     1,
			ChangedFiles: files,
			TestEvidence: "Engine observed successful write/edit of the listed changed_files.",
		},
	}}
	out, omitted := readyDeliveries(rows)
	if len(out) != 1 || len(omitted) != 0 {
		t.Fatalf("unexpected delivery count: %d omitted=%v", len(out), omitted)
	}
	if len(out[0].ChangedFiles) != 15 {
		t.Fatalf("expected all 15 changed_files preserved inside 2KB budget, got %d: %v", len(out[0].ChangedFiles), out[0].ChangedFiles)
	}
	raw, _ := json.Marshal(out[0])
	if len(raw) > 2048 {
		t.Fatalf("exceeded per-delivery 2KB bound: %d", len(raw))
	}
}
