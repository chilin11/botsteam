package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Real bundled Pi + localhost fake model: a saved workflow runs verbatim from a
// Leader chat request and from a workflow Loop (strict, one plan per round).
func TestBundledPiWorkflowLoopAndLeaderRun(t *testing.T) {
	t.Run("loop", func(t *testing.T) { runBundledWorkflow(t, true) })
	t.Run("leader", func(t *testing.T) { runBundledWorkflow(t, false) })
}

func runBundledWorkflow(t *testing.T, loop bool) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	agent := filepath.Join(dir, "private/agent")
	os.MkdirAll(root, 0700)
	os.MkdirAll(agent, 0700)
	var requests, builds, checks atomic.Int32
	var mu sync.Mutex
	var sawRejected, sawNotes, sawDependency, sawWorkflowTools, sawCatalog, sawMissingBrief, sawRole, sawBrief bool
	text := func(raw json.RawMessage) string {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		var blocks []struct {
			Text string `json:"text"`
		}
		json.Unmarshal(raw, &blocks)
		for _, b := range blocks {
			s += b.Text
		}
		return s
	}
	briefs := func(build string) []any {
		return []any{map[string]any{"key": "build", "brief": build}, map[string]any{"key": "check", "brief": "Verify the delivered build."}}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
			Tools json.RawMessage `json:"tools"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) == 0 {
			http.Error(w, "bad fixture request", 400)
			return
		}
		if requests.Add(1) > 24 {
			http.Error(w, "fixture request budget exceeded", 500)
			return
		}
		system, user := "", ""
		for _, m := range body.Messages {
			if m.Role == "system" || m.Role == "developer" {
				system += text(m.Content)
			}
			if m.Role == "user" {
				user = text(m.Content) // latest user turn only
			}
		}
		last := body.Messages[len(body.Messages)-1]
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "offline-wf", "object": "chat.completion.chunk", "created": 1, "model": "wf-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		call := func(id, name string, args any) {
			raw, _ := json.Marshal(args)
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		}
		final := func(s string) {
			emit(map[string]any{"role": "assistant", "content": s}, nil)
			emit(map[string]any{}, "stop")
		}
		defer fmt.Fprint(w, "data: [DONE]\n\n")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(system, "Selected role: Builder Fixture"):
			n := builds.Add(1)
			if strings.Contains(user, "Saved workflow \"Build Check\", step 1/2") && strings.Contains(user, "Leader's brief for this step (this run):\nRebuild and fix the failing check") {
				sawNotes = true
			}
			if strings.Contains(user, "Leader's brief for this step (this run):\nBuild app.bin for this request") {
				sawBrief = true
			}
			final(fmt.Sprintf("Build %d produced app.bin.", n))
		case strings.Contains(system, "Selected role: Checker Fixture"):
			n := checks.Add(1)
			if strings.Contains(user, "Step role defined in the workflow:\nCheck the build output.") {
				sawRole = true
			}
			if strings.Contains(user, `"dependency_deliveries"`) && strings.Contains(user, fmt.Sprintf("Build %d produced app.bin.", n)) {
				sawDependency = true
			}
			if n == 1 && loop {
				final("Check FAILED on build 1.")
			} else {
				final(fmt.Sprintf("Check PASSED on build %d.", n))
			}
		default: // Leader
			tools := string(body.Tools)
			sawWorkflowTools = sawWorkflowTools || (strings.Contains(tools, `"workflow_list"`) && strings.Contains(tools, `"workflow_run"`))
			if last.Role == "tool" {
				result := text(last.Content)
				switch {
				case strings.Contains(result, "runs only its saved workflow"):
					sawRejected = true
					call("wf-run-1", "workflow_run", map[string]any{"workflow": "Build Check", "goal": "ignored in loops", "steps": briefs("Build app.bin for this request")})
				case strings.Contains(result, "missing: build"):
					sawMissingBrief = true
					call("wf-run", "workflow_run", map[string]any{"workflow": "build check", "goal": "Ship the app", "steps": briefs("Build app.bin for this request")})
				default:
					final("Waiting for workflow steps.")
				}
				return
			}
			switch {
			case strings.Contains(user, "Workflow rounds already run: 0"):
				call("try-delegate", "delegate_tasks", map[string]any{"plan_id": "own", "summary": "re-plan", "tasks": []any{map[string]any{"key": "a", "assigned_employee_id": "bot_frontend", "title": "x", "description": "x", "acceptance": "x", "assessment": map[string]any{"work_class": "routine", "selection_reason": "fixture"}}}})
			case strings.Contains(user, "Workflow rounds already run: 1"):
				call("wf-run-2", "workflow_run", map[string]any{"workflow": "Build Check", "goal": "ignored", "steps": briefs("Rebuild and fix the failing check")})
			case strings.Contains(user, "Workflow rounds already run: 2"):
				final("Round 2 check PASSED per delivered evidence.\nLOOP_STATUS: COMPLETE")
			case strings.Contains(user, "Delegation update"):
				final("Workflow delivered: check PASSED.")
			default:
				// The catalog with "when to use" arrives in the task context; the
				// first call omits the brief the build step requires.
				if strings.Contains(user, `"saved_workflows"`) && strings.Contains(user, `"when_to_use":"When an app build must be shipped"`) {
					sawCatalog = true
				}
				call("wf-run-0", "workflow_run", map[string]any{"workflow": "Build Check", "goal": "Ship the app", "steps": []any{}})
			}
		}
	}))
	defer upstream.Close()
	models := map[string]any{"providers": map[string]any{"offline-wf": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test-only-no-billing", "models": []any{map[string]any{"id": "wf-fixture", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	raw, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), raw, 0600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath, p.Mode = root, core.ModeLeader
	db.UpsertProject(ctx, p)
	for id, name := range map[string]string{"bot_leader": "", "bot_frontend": "Builder Fixture", "bot_reviewer": "Checker Fixture"} {
		emp, _ := db.GetEmployee(ctx, id)
		emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = "offline-wf", "wf-fixture", "off", false
		if name != "" {
			emp.Name = name
		}
		if err = db.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
	}
	flow := &core.Workflow{Name: "Build Check", Description: "When an app build must be shipped", Steps: []core.WorkflowStep{
		{Key: "build", EmployeeID: "bot_frontend", Title: "Build"},
		{Key: "check", EmployeeID: "bot_reviewer", Title: "Check", Instructions: "Check the build output.", DependsOn: []string{"build"}},
	}}
	if err = db.SaveWorkflow(ctx, flow, 0); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{PiPath: piPath, AgentDir: agent, MaxConcurrentRuns: 2, SessionDir: filepath.Join(dir, "sessions"), PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	req := engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Use the Build Check workflow", Description: "Use the Build Check workflow to ship the app"}
	if loop {
		req.Loop = &core.LoopConfig{Criteria: "Check passes", MaxRounds: 2, WorkflowID: flow.ID}
	}
	task, err := eng.SubmitTask(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	// Editing the saved workflow after submission must not change the Loop.
	edited := *flow
	edited.Steps = append([]core.WorkflowStep(nil), flow.Steps...)
	edited.Steps[0].Title = "Edited later"
	if err = db.SaveWorkflow(ctx, &edited, 1); err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		latest, _ := db.GetTask(ctx, task.ID)
		if latest != nil && store.Terminal(latest.Status) {
			task = latest
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ctx.Err() != nil || task.Status != core.TaskCompleted {
		t.Fatalf("workflow failed: status=%s result=%s context=%v", task.Status, task.ResultSummary, ctx.Err())
	}
	children, _ := db.ListSubtasks(ctx, task.ID)
	rounds := 1
	if loop {
		rounds = 2
	}
	if len(children) != 2*rounds {
		t.Fatalf("children=%d want %d", len(children), 2*rounds)
	}
	for _, child := range children {
		if child.Status != core.TaskCompleted || !strings.Contains(child.Description, `Saved workflow "Build Check"`) {
			t.Fatalf("child not a completed verbatim workflow step: %+v", child)
		}
		if loop && child.Title == "Edited later" {
			t.Fatal("running Loop used the edited workflow instead of its snapshot")
		}
	}
	plans, err := db.TaskPlans(ctx, task.ID)
	if err != nil || len(plans) != rounds {
		t.Fatalf("plans=%d err=%v", len(plans), err)
	}
	for i, raw := range plans {
		var receipt engine.PlanReceipt
		if json.Unmarshal([]byte(raw), &receipt) != nil || receipt.Workflow == nil || receipt.Workflow.ID != flow.ID || len(receipt.Tasks) != 2 {
			t.Fatalf("plan %d is not a workflow receipt: %s", i, raw)
		}
		if loop && (receipt.Workflow.Round != i+1 || receipt.Workflow.MaxRounds != 2) {
			t.Fatalf("plan %d round=%d/%d", i, receipt.Workflow.Round, receipt.Workflow.MaxRounds)
		}
		if receipt.Tasks[1].EmployeeID != "bot_reviewer" || len(receipt.Tasks[1].DependsOn) != 1 || receipt.Tasks[1].DependsOn[0] != "build" {
			t.Fatalf("workflow members/dependencies changed: %+v", receipt.Tasks)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !sawDependency || !sawWorkflowTools || !sawRole || !sawBrief {
		t.Fatalf("dependency=%t tools=%t role=%t brief=%t", sawDependency, sawWorkflowTools, sawRole, sawBrief)
	}
	if !loop && (!sawCatalog || !sawMissingBrief) {
		t.Fatalf("catalog=%t missingBrief=%t", sawCatalog, sawMissingBrief)
	}
	if loop {
		if !sawRejected || !sawNotes || !strings.Contains(task.ResultSummary, "not independently verified") {
			t.Fatalf("rejected=%t notes=%t summary=%q", sawRejected, sawNotes, task.ResultSummary)
		}
		if task.Loop == nil || task.Loop.Workflow == nil || task.Loop.Workflow.Steps[0].Title != "Build" {
			t.Fatalf("loop snapshot lost: %+v", task.Loop)
		}
	}
	t.Logf("bundled Pi workflow loop=%t: %d children, %d localhost requests, zero paid inference", loop, len(children), requests.Load())
}
