package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestPromptSeparatesFixedRoleAndDynamicTask(t *testing.T) {
	rootA, rootB := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(rootA, "AGENTS.md"), []byte("ALPHA_RULE_V1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "AGENTS.md"), []byte("BETA_RULE_V1"), 0600); err != nil {
		t.Fatal(err)
	}
	e := &Engine{}
	emp := &core.Employee{Name: "Frontend", Role: "frontend", Instructions: "FIXED_FRONTEND_ROLE"}
	a, paths, refs, err := e.assemble(context.Background(), &core.Task{ID: "task_a", Title: "ALPHA_TASK"}, &core.Project{ID: "a", Name: "Alpha"}, emp, rootA)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _, err := e.assemble(context.Background(), &core.Task{ID: "task_b", Title: "BETA_TASK", InputHandoff: &core.HandoffContract{Summary: "BETA_HANDOFF"}}, &core.Project{ID: "b", Name: "Beta"}, emp, rootB)
	if err != nil {
		t.Fatal(err)
	}
	if a.system != b.system || !strings.Contains(a.system, "FIXED_FRONTEND_ROLE") {
		t.Fatal("system depends on task/project")
	}
	for _, marker := range []string{rootA, rootB, "ALPHA_TASK", "BETA_TASK", "BETA_HANDOFF", "ALPHA_RULE_V1", "BETA_RULE_V1"} {
		if strings.Contains(a.system, marker) {
			t.Errorf("dynamic value in system: %s", marker)
		}
	}
	if len(paths) != 0 || len(refs) != 0 {
		t.Fatal("memory/skills still injected/materialized at startup")
	}
	if !strings.Contains(a.full, "ALPHA_RULE_V1") || !strings.Contains(b.full, "BETA_HANDOFF") || strings.Contains(a.full, "BETA_") {
		t.Fatal("task context lost or leaked")
	}
	old := a.full
	if err := os.WriteFile(filepath.Join(rootA, "AGENTS.md"), []byte("ALPHA_RULE_V2"), 0600); err != nil {
		t.Fatal(err)
	}
	if a.full != old || len(a.instructions) != 1 || a.instructions[0].SHA256 == "" {
		t.Fatal("active snapshot mutated or unauditable")
	}
	c, _, _, err := e.assemble(context.Background(), &core.Task{ID: "task_c", Title: "Fresh"}, &core.Project{ID: "a"}, emp, rootA)
	if err != nil || c.system != a.system || !strings.Contains(c.full, "ALPHA_RULE_V2") {
		t.Fatal("new run did not pick up selected rule revision")
	}
}

func TestProjectInstructionsRejectUnboundedOrLinkedFiles(t *testing.T) {
	for _, kind := range []string{"symlink", "oversize", "binary"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "AGENTS.md")
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(filepath.Join(t.TempDir(), "missing"), path)
			case "oversize":
				err = os.WriteFile(path, []byte(strings.Repeat("a", 64*1024+1)), 0600)
			case "binary":
				err = os.WriteFile(path, []byte{0xff, 0x00}, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = snapshotProjectInstructions(root); err == nil {
				t.Fatal("invalid project instructions accepted")
			}
		})
	}
}

func TestAssignmentGoalDeduplicatesOnlyExactCopies(t *testing.T) {
	const goal = "保留原文件🙂\n  不上传"
	task := &core.Task{ID: "child", ParentID: "parent", Title: goal, Description: goal}
	sources := []dependencyOutcome{{TaskID: "previous", Reply: strings.Repeat("证据", 300), Revision: 2, ReplyMode: dependencyInline}}
	brief := assignmentBrief(task, sources)
	if strings.Count(brief, goal) != 1 || !strings.HasPrefix(brief[deliveryOffset(task, sources):], `{"dependency_deliveries":`) {
		t.Fatal("duplicate goal or shifted upstream delivery offset")
	}
	task.Description += "，只运行测试"
	if !strings.Contains(assignmentBrief(task, sources), task.Title+"\n"+task.Description) {
		t.Fatal("distinct scope or formatting lost")
	}
}

func TestHandoffOnlyReplacesColdRecap(t *testing.T) {
	e, p, emp, _, next := handoverFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	ordinary, _, _, err := e.assemble(ctx, next, p, emp, root)
	if err != nil || !strings.Contains(ordinary.full, `"conversation_recap"`) {
		t.Fatal(err, ordinary.full)
	}
	portable, err := e.prepareAttemptPrompt(ctx, "", next, p, emp, root, sessionPlan{kind: sessionFresh, reason: portablePiReason}, false, false, false)
	if err != nil || ordinary.system != portable.prompt.system || strings.Contains(portable.prompt.full, `"conversation_recap"`) || strings.Count(portable.prompt.full, "confirmed choice") != 1 {
		t.Fatal(err, portable.prompt.full)
	}
	warm, err := e.prepareAttemptPrompt(ctx, "", next, p, emp, root, sessionPlan{kind: sessionNewTurn}, false, false, false)
	if err != nil || ordinary.full != warm.prompt.full || ordinary.system != warm.prompt.system {
		t.Fatal("native prompt changed", err)
	}
}
