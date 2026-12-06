package acp_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/acp"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

// A settled agy turn keeps its full reply even when tearing agy down uses the
// whole cleanup budget (unanswered session/close plus a process that ignores
// stdin EOF). Previously the expired teardown context rolled back the terminal
// write and the task became "Execution failed before a final result" with its
// Run stuck in "starting".
func TestACPReplySurvivesSlowTeardown(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("ACP task execution is Mac-only")
	}
	ctx, cancel := context.WithTimeout(engine.InteractiveMacRequest(context.Background()), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := acp.NewManager(dir)
	acp.SetTestCommand(m, func(args ...string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestFakeAgent$")
		cmd.Env = append(os.Environ(), "ACPTEST_FAKE_AGENT=1", "ACPTEST_HANG_EXIT=1", "ACPTEST_FAKE_LOG="+filepath.Join(dir, "fake"))
		return cmd
	})
	emp, err := s.GetEmployee(ctx, "bot_researcher")
	if err != nil || emp == nil {
		t.Fatal("seed Bot missing", err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.Disabled = core.ACPProviderID, "gemini-b", "off", false
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "work")
	if err = os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	project := &core.Project{ID: "agy_slow", Name: "slow teardown", RootPath: root, Mode: core.ModeDirect, DefaultEmployeeID: emp.ID, LeaderEmployeeID: "bot_leader"}
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	const cleanupBudget = 2 * time.Second
	eng := engine.NewEngine(s, engine.Options{PiPath: "/nonexistent/pi", SessionDir: filepath.Join(dir, "sessions"), MaxConcurrentRuns: 2, CleanupTimeout: cleanupBudget, ACPTransport: m.Factory,
		PrepareRun: func(context.Context, *core.Task, *core.Project, *core.Employee, string) (engine.RunSetup, error) {
			return engine.RunSetup{}, nil
		}})
	defer eng.Close(context.Background())
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "research", Description: "Summarize the findings"})
	if err != nil {
		t.Fatal(err)
	}
	var row *core.Task
	for {
		if row, err = s.GetTask(ctx, task.ID); err != nil {
			t.Fatal(err)
		}
		if store.Terminal(row.Status) {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("task did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var reply string
	var closeStarted, terminalAt time.Time
	for _, e := range events {
		if e.Type == "task_completed" {
			var p struct{ Reply string }
			_ = json.Unmarshal([]byte(e.Payload), &p)
			reply, terminalAt = p.Reply, e.CreatedAt
		}
		if e.Type == "assistant_message_end" {
			closeStarted = e.CreatedAt
		}
	}
	if row.Status != core.TaskCompleted || !strings.Contains(reply, "Summarize the findings") {
		t.Fatalf("status %s summary %q reply %q", row.Status, row.ResultSummary, reply)
	}
	if !closeStarted.IsZero() && terminalAt.Sub(closeStarted) < cleanupBudget {
		t.Fatalf("teardown did not exceed the cleanup budget (%s); fixture no longer covers the bug", terminalAt.Sub(closeStarted))
	}
	run, err := s.GetLatestRunByTask(ctx, task.ID)
	if err != nil || run == nil || run.Status != core.RunSettled {
		t.Fatalf("run left unfinished: %+v %v", run, err)
	}
}
