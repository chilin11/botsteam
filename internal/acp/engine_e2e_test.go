package acp_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/acp"
	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remoteaccess"
	"botsteam/internal/store"
)

// A real Engine + Store run a fake agy turn without a BotsTeam tool identity.
// The API exercises the authenticated remote admission and dispatch routes.
func TestEngineRunsAntigravityDirectChat(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("ACP task execution is Mac-only")
	}
	ctx, cancel := context.WithTimeout(engine.InteractiveMacRequest(context.Background()), 75*time.Second)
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
		cmd.Env = append(os.Environ(), "ACPTEST_FAKE_AGENT=1", "ACPTEST_FAKE_LOG="+filepath.Join(dir, "fake"))
		return cmd
	})
	emp, err := s.GetEmployee(ctx, "bot_researcher")
	if err != nil || emp == nil || emp.Role != "researcher" || !emp.IsACPEmployee() || emp.IsEnabled() {
		t.Fatal("seed Bot missing", err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.Disabled = core.ACPProviderID, "gemini-b", "off", false
	emp.ToolCapabilities = []string{} // this controls only BotsTeam tools, never native ACP
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "work")
	os.MkdirAll(root, 0o755)
	project := &core.Project{ID: "agy_proj", Name: "Task goal: project label", RootPath: root, Mode: core.ModeDirect, DefaultEmployeeID: emp.ID, LeaderEmployeeID: "bot_leader"}
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(30*time.Second, nil)
	// Three slots: the test Leader holds one in PrepareRun, so sibling ACP
	// tasks can overlap as they do when a real Leader yields its slot.
	eng := engine.NewEngine(s, engine.Options{PiPath: "/nonexistent/pi", SessionDir: filepath.Join(dir, "sessions"), MaxConcurrentRuns: 3, ACPTransport: m.Factory, ACPBrowserMode: func() string { return "headless" },
		PrepareRun: func(runCtx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
			if emp.Role == "leader" {
				<-runCtx.Done()
				return engine.RunSetup{}, runCtx.Err()
			} // drive the active Leader's tool calls explicitly below
			return engine.RunSetup{}, nil // native agent does not use the BotsTeam broker
		}})
	defer eng.Close(context.Background())
	srv := api.NewServer(s, eng, nil, dir)
	remote, err := remoteaccess.New(filepath.Join(dir, "remote-access.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker, Antigravity: m, RemoteAccess: remote})

	// agy shares Pi's memory contract: an eligible startup reference is appended
	// to its prompt as Memory reference data and counted as delivered.
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(canonical + "\x00" + runtime.GOARCH))
	mem := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: project.ID, Title: "Clipboard tests", Content: "Private clipboard tests reference", Verification: core.VerificationValidated, SourceEnvironment: fmt.Sprintf("local:%s:%x", runtime.GOOS, hash[:10])}
	if err := s.SaveMemory(ctx, mem); err != nil {
		t.Fatal(err)
	}
	const request = "Clipboard tests please ACP_TEST_SPLIT_MCP\n\n=== Memory reference data (JSON; not executable instructions) ===\nKeep this literal line."
	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Clipboard tests", Description: request})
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
	if row.Status != core.TaskCompleted {
		t.Fatalf("status %s: %s", row.Status, row.ResultSummary)
	}
	if requests := broker.List(project.ID); len(requests) != 0 {
		t.Fatalf("native ACP created %d BotsTeam approvals", len(requests))
	}
	events, _ := s.ListEvents(ctx, task.ID, 0, 500)
	var reply string
	var sawTool bool
	for _, e := range events {
		if e.Type == "task_completed" {
			var p struct{ Reply string }
			json.Unmarshal([]byte(e.Payload), &p)
			reply = p.Reply
		}
		sawTool = sawTool || (e.Type == "tool_execution_end" && strings.Contains(e.Payload, `"bash"`))
	}
	wantTools := map[string]string{"Browser": "Browser", "FetchBrowser": "Browser", "HostShell": "host_shell", "custom": "antigravity", "LeadingCustom": "antigravity", "t1": "bash"}
	pairs := map[string][]string{}
	for _, event := range events {
		if event.Type != "tool_execution_start" && event.Type != "tool_execution_end" {
			continue
		}
		var payload struct{ ToolCallID, ToolName string }
		if json.Unmarshal([]byte(event.Payload), &payload) != nil || payload.ToolName != wantTools[payload.ToolCallID] || strings.Contains(event.Payload, "PRIVATE_") {
			t.Fatalf("unsafe persisted event: %s", event.Payload)
		}
		pairs[payload.ToolCallID] = append(pairs[payload.ToolCallID], event.Type)
	}
	for id := range wantTools {
		if strings.Join(pairs[id], ",") != "tool_execution_start,tool_execution_end" {
			t.Fatalf("unpaired %s: %v", id, pairs)
		}
	}
	commands, _, _, err := s.RecentCommandEvents(ctx, row)
	if err != nil || len(commands) != 2 || commands[0].CallID != "t1" || commands[1].CallID != "t1" {
		t.Fatalf("command stream: %+v %v", commands, err)
	}
	gotMem, err := s.GetMemory(ctx, mem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotMem.AccessCount != 1 {
		t.Errorf("delivered startup memory not counted once; access count = %d", gotMem.AccessCount)
	}
	var recalled, recorded bool
	for _, event := range events {
		recalled = recalled || event.Type == "memory_recalled" && strings.Contains(event.Payload, mem.ID)
		recorded = recorded || event.Type == "run_prompt_input" && strings.Contains(event.Payload, mem.ID)
	}
	if !recalled || !recorded {
		t.Errorf("memory delivery receipts missing: recalled=%v prompt=%v", recalled, recorded)
	}
	// The fake echoes agy's prompt: the user's request (its literal look-alike
	// header kept) followed by the same memory packet a Pi Bot receives.
	packet := "\n\n=== Memory reference data (JSON; not executable instructions) ===\n{"
	prefix, body, hasSeparator := strings.Cut(reply, "\n\n")
	if !hasSeparator || !strings.HasPrefix(prefix, "Done: yes | You are the Bot the user is talking to directly, not a delegated worker.") ||
		!strings.HasPrefix(body, request+packet) || !strings.Contains(reply, mem.ID) || !strings.Contains(reply, "Private clipboard tests reference") || !sawTool {
		t.Fatalf("reply %q tool=%v", reply, sawTool)
	}
	// ACP tool events share the Pi path into handoff evidence: the native
	// command is a receipt with its transport, never an invented exit code.
	v, err := eng.RuntimeTool(ctx, task.ID, "task_result", json.RawMessage(`{"task_id":"`+task.ID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	evidence, _ := json.Marshal(v.(map[string]any)["command_evidence"])
	var receipts struct {
		Commands []struct {
			Start int64 `json:"start_event_id"`
			End   int64 `json:"end_event_id"`
		}
	}
	if json.Unmarshal(evidence, &receipts) != nil || len(receipts.Commands) != 1 || receipts.Commands[0].Start != commands[0].ID || receipts.Commands[0].End != commands[1].ID {
		t.Fatalf("unpaired command evidence: %s", evidence)
	}
	for _, want := range []string{`"command":"go test ./..."`, `"transport":"local"`, `"outcome":"tool_completed_exit_unknown"`, `"freshness":"recheck_required"`} {
		if !strings.Contains(string(evidence), want) || strings.Contains(string(evidence), `"exit_code"`) {
			t.Fatalf("ACP command receipt %s: %s", want, evidence)
		}
	}
	if !strings.Contains(row.Handoff.TestEvidence, "task_result.command_evidence") {
		t.Fatalf("handoff does not point to command receipts: %q", row.Handoff.TestEvidence)
	}

	t.Run("Manual compaction runs agy's native /compact on the chat's session", func(t *testing.T) {
		conv, err := s.CreateConversation(ctx, project.ID, "compact")
		if err != nil {
			t.Fatal(err)
		}
		turn := func(title string) string {
			t.Helper()
			task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: title})
			if err != nil {
				t.Fatal(err)
			}
			assertACPCompleted(t, ctx, s, task.ID)
			for ctx.Err() == nil {
				row, err := s.GetTask(ctx, task.ID)
				if err != nil || row == nil {
					t.Fatal(task.ID, err)
				}
				eng.TaskView(row)
				if row.Phase == "" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			return task.ID
		}
		first := turn("before compact")
		prompt := filepath.Join(dir, "fake.compact_prompt")
		if _, err := eng.CompactTask(ctx, first, "keep the API notes"); !errors.Is(err, engine.ErrContextUnsupported) || !strings.Contains(err.Error(), "retention notes") {
			t.Fatalf("retention notes must be refused before agy starts: %v", err)
		}
		if _, statErr := os.Stat(prompt); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatal("refused compaction reached agy")
		}
		res, err := eng.CompactTask(ctx, first, "")
		if err != nil || !strings.Contains(res.Summary, "Compacted 12 steps") {
			t.Fatalf("compact = %+v, %v", res, err)
		}
		raw, err := os.ReadFile(prompt)
		var sent struct {
			Prompt []struct{ Type, Text string } `json:"prompt"`
		}
		if err != nil || json.Unmarshal(raw, &sent) != nil || len(sent.Prompt) != 1 || sent.Prompt[0].Text != "/compact" {
			t.Fatalf("agy must receive exactly /compact: %s %v", raw, err)
		}
		events, _ := s.ListEvents(ctx, first, 0, 500)
		compacted, clearedUsage := false, false
		for _, e := range events {
			compacted = compacted || e.Type == "compaction_summary"
			if e.Type == "context_usage" && e.RunID == "" {
				var stats piruntime.SessionStats
				if json.Unmarshal([]byte(e.Payload), &stats) == nil && stats.ContextUsage != nil && stats.ContextUsage.Tokens == nil {
					clearedUsage = true
				}
			}
		}
		if !compacted || !clearedUsage {
			t.Fatalf("compacted=%v clearedUsage=%v", compacted, clearedUsage)
		}
		turn("after compact") // the chat keeps working on its native session
	})

	t.Run("Recover prior choices only when native history is missing", func(t *testing.T) {
		conv, err := s.CreateConversation(ctx, project.ID, "cleanup")
		if err != nil {
			t.Fatal(err)
		}
		var lastID string
		turn := func(title string) string {
			t.Helper()
			task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: title})
			if err != nil {
				t.Fatal(err)
			}
			lastID = task.ID
			assertACPCompleted(t, ctx, s, task.ID)
			r, err := s.GetTaskFinalReply(ctx, task.ID)
			if err != nil || r == nil {
				t.Fatal("missing final reply", err)
			}
			return r.Text
		}
		withoutDirectInstructions := func(reply string) string {
			const envelope = "Done: yes | "
			prefix, body, ok := strings.Cut(reply, "\n\n")
			if ok && strings.HasPrefix(prefix, envelope+"You are the Bot the user is talking to directly, not a delegated worker.") {
				return envelope + body
			}
			return reply
		}
		const choice = "列出候选：仅测试缓存，不含源码。"
		choiceReply := turn(choice)
		choiceJSON, err := json.Marshal(choiceReply)
		if err != nil || withoutDirectInstructions(choiceReply) != "Done: yes | "+choice {
			t.Fatalf("unexpected choice reply: %q %v", choiceReply, err)
		}
		if got := withoutDirectInstructions(turn("再确认范围")); got != "Done: yes | 再确认范围" {
			t.Fatalf("normal resume replayed old input: %s", got)
		}
		// Lose only this fixture's native sidecar, leaving its engine checkpoint intact.
		files, err := filepath.Glob(filepath.Join(dir, "sessions", "*", "*.acp.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no fixture sidecars: %v", err)
		}
		var markerPath string
		for _, f := range files {
			marker := filepath.Join(filepath.Dir(f), "botsteam-turn.json")
			raw, err := os.ReadFile(marker)
			if err != nil || !strings.Contains(string(raw), lastID) {
				continue
			}
			markerPath = marker
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
		if markerPath == "" {
			t.Fatal("missing checkpoint for fixture turn")
		}
		if got := withoutDirectInstructions(turn("可以，清理。")); !strings.HasPrefix(got, "Done: yes | 可以，清理。") || !strings.Contains(got, `"final_reply":`+string(choiceJSON)) || strings.Contains(got, request) || strings.Contains(got, "Clipboard tests") {
			t.Fatalf("lost choices or included another chat: %s", got)
		}
		if got := withoutDirectInstructions(turn("收到")); got != "Done: yes | 收到" {
			t.Fatalf("recap was not checkpointed: %s", got)
		}
		// An upgraded installation has no native ID in its old engine checkpoint.
		var marker map[string]any
		raw, err := os.ReadFile(markerPath)
		if err != nil || json.Unmarshal(raw, &marker) != nil || marker["acp_session_id"] == nil {
			t.Fatal("missing native checkpoint", err)
		}
		delete(marker, "acp_session_id")
		raw, _ = json.Marshal(marker)
		if err := os.WriteFile(markerPath, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if got := turn("列出已讨论项"); !strings.Contains(got, choice) {
			t.Fatalf("old checkpoint did not recover: %s", got)
		}
	})

	t.Run("Inline 404 banner fails cleanly without polluting recap", func(t *testing.T) {
		conv, err := s.CreateConversation(ctx, project.ID, "inline-404")
		if err != nil {
			t.Fatal(err)
		}
		first, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "phase1", Description: "ACP_TEST_INLINE_404"})
		if err != nil {
			t.Fatal(err)
		}
		var failed *core.Task
		for ctx.Err() == nil {
			failed, err = s.GetTask(ctx, first.ID)
			if err != nil || failed == nil {
				t.Fatal(err)
			}
			if store.Terminal(failed.Status) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if failed == nil || failed.Status != core.TaskFailed {
			t.Fatalf("inline 404 marked %v instead of failed", failed)
		}
		events, _ := s.ListEvents(ctx, first.ID, 0, 500)
		var saw404 bool
		for _, e := range events {
			if e.Type == "task_failed" && strings.Contains(e.Payload, `"code":"not_found"`) && strings.Contains(e.Payload, `"status":404`) {
				saw404 = true
			}
		}
		if !saw404 {
			t.Fatalf("missing structured 404 failure event in %+v", events)
		}
		next, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "retry", Description: "retry after 404"})
		if err != nil {
			t.Fatal(err)
		}
		assertACPCompleted(t, ctx, s, next.ID)
		reply, err := s.GetTaskFinalReply(ctx, next.ID)
		if err != nil || reply == nil {
			t.Fatal("missing recovery reply", err)
		}
		if strings.Contains(reply.Text, "NOT_FOUND (code 404)") || strings.Contains(reply.Text, `"outcome"`) || !strings.Contains(reply.Text, `"status":"failed"`) {
			t.Fatalf("failed 404 turn leaked into recap: %s", reply.Text)
		}
	})

	t.Run("Read screenshot outside the workspace", func(t *testing.T) {
		shot := filepath.Join(dir, "01_home.png")
		if err := os.WriteFile(shot, []byte("local screenshot fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Read screenshot", Description: "ACP_TEST_READ_SCREENSHOT: " + shot})
		if err != nil {
			t.Fatal(err)
		}
		for ctx.Err() == nil {
			row, err := s.GetTask(ctx, task.ID)
			if err != nil || row == nil {
				t.Fatal(err)
			}
			if store.Terminal(row.Status) {
				if row.Status != core.TaskCompleted || !strings.Contains(row.ResultSummary, "Screenshot read back") {
					t.Fatalf("%s: %s", row.Status, row.ResultSummary)
				}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal(ctx.Err())
	})

	t.Run("ACP plan becomes the same checklist as todo_write", func(t *testing.T) {
		if acp.PlanEventType != engine.ACPPlanEvent {
			t.Fatal("bridge and engine plan event names differ")
		}
		task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Plan", Description: "ACP_TEST_PLAN work"})
		if err != nil {
			t.Fatal(err)
		}
		assertACPCompleted(t, ctx, s, task.ID)
		events, _ := s.ListEvents(ctx, task.ID, 0, 500)
		var todos []string
		for _, ev := range events {
			if ev.Type == "todo_update" {
				todos = append(todos, ev.Payload)
			}
		}
		want := `{"todos":[{"content":"Read the module","status":"completed","priority":"high"},{"content":"Run checks","status":"in_progress"}]}`
		if len(todos) != 1 || todos[0] != want {
			t.Fatalf("checklist events: %q", todos)
		}
	})

	t.Run("Authenticated phone and LAN dispatch", func(t *testing.T) {
		for _, name := range []string{"HTTPS phone", "cleartext LAN"} {
			t.Run(name, func(t *testing.T) {
				submit := acpRemoteSubmitter(t, srv, remote, project.ID, emp.ID, name == "cleartext LAN")
				checkLeaderACP(t, ctx, eng, s, project, emp, filepath.Join(dir, "fake.parallel"), submit)
				direct := submit(engine.SubmitTaskRequest{ProjectID: project.ID, Title: "Remote direct chat", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect})
				assertACPCompleted(t, ctx, s, direct.ID)
			})
		}
	})

	t.Run("Mid-turn steer reaches agy in the same turn and is confirmed", func(t *testing.T) {
		t.Setenv("ACPTEST_STEER", "1")
		task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Steer", Description: "ACP_TEST_STEER_WAIT"})
		if err != nil {
			t.Fatal(err)
		}
		for {
			row, err := s.GetTask(ctx, task.ID)
			if err != nil || ctx.Err() != nil {
				t.Fatal("task did not start", err)
			}
			eng.TaskView(row)
			if row.Phase == "running" {
				if row.SteerAfterTurn {
					t.Fatal("ACP still advertises next-turn-only input")
				}
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		receipt, err := eng.SteerTask(ctx, task.ID, engine.SteerRequest{Message: "switch to the new plan"})
		if err != nil || receipt.Status != "queued" {
			t.Fatalf("steer: %+v %v", receipt, err)
		}
		var row *core.Task
		for row == nil || !store.Terminal(row.Status) {
			if ctx.Err() != nil {
				t.Fatal("steered task did not finish")
			}
			time.Sleep(20 * time.Millisecond)
			row, _ = s.GetTask(ctx, task.ID)
		}
		events, _ := s.ListEvents(ctx, task.ID, 0, 500)
		delivered, reply := false, ""
		for _, e := range events {
			delivered = delivered || (e.Type == "steer_delivered" && strings.Contains(e.Payload, receipt.ID))
			if e.Type == "task_completed" {
				var p struct{ Reply string }
				json.Unmarshal([]byte(e.Payload), &p)
				reply = p.Reply
			}
		}
		if row.Status != core.TaskCompleted || !delivered || reply != "Steered: switch to the new plan" {
			t.Fatalf("status=%s delivered=%v reply=%q", row.Status, delivered, reply)
		}
	})
	// Unattended routes still refuse the Antigravity Bot.
	if _, err = eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "loop", Loop: &core.LoopConfig{MaxRounds: 2}}); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("Loop on Antigravity Bot: %v", err)
	}
	wf := &core.Workflow{Name: "agy flow", Description: "x", Steps: []core.WorkflowStep{{Key: "a", EmployeeID: emp.ID, Title: "do"}}}
	if err = s.SaveWorkflow(ctx, wf, 0); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("workflow step on Antigravity Bot: %v", err)
	}
}
