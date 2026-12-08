package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

type capturedContextRequest struct {
	Messages []struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCallID string          `json:"tool_call_id,omitempty"`
	} `json:"messages"`
	Tools json.RawMessage `json:"tools"`
}

// Real bundled Pi + real production extension/API. Only the model is replaced by
// a local SSE fixture. A barrier requires BOTH same-role tasks to be in flight.
func TestBundledPiSameBotCrossProjectFreshStableContext(t *testing.T) {
	pi, err := filepath.Abs("../../resources/pi-engine/pi")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(pi); err != nil {
		t.Skip("bundled platform binary unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	dir := t.TempDir()
	template := filepath.Join(dir, "agent")
	mustWrite := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	originalExtension, err := os.ReadFile("../../resources/extensions/control.ts")
	if err != nil {
		t.Fatal(err)
	}
	extension := filepath.Join(template, "control.ts")
	mustWrite(extension, string(originalExtension))
	for _, name := range []string{"control-mcp.ts", "control-command.ts"} {
		body, err := os.ReadFile(filepath.Join("../../resources/extensions", name))
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(filepath.Join(template, name), string(body))
	}
	settings := `{"cacheWarming":"off","enableInstallTelemetry":false}`
	mustWrite(filepath.Join(template, "settings.json"), settings)
	mustWrite(filepath.Join(template, "SYSTEM.md"), "MUST_NOT_DISCOVER_TEMPLATE_SYSTEM")
	var mu sync.Mutex
	captures := map[string][]capturedContextRequest{}
	savedProjects := map[string]bool{}
	savesReady := make(chan struct{})
	firstArrivals := make(chan string, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := capturedContextRequest{}
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			http.Error(w, "bad fixture input", 400)
			return
		}
		all, _ := json.Marshal(raw.Messages)
		key := "alpha"
		if strings.Contains(string(all), "BETA_TASK") {
			key = "beta"
		}
		if strings.Contains(string(all), "FRESH_ALPHA_TASK") {
			key = "fresh"
		}
		mu.Lock()
		captures[key] = append(captures[key], raw)
		step := len(captures[key])
		if key != "fresh" && step == 2 {
			// This request follows completed memory_save/skill_save tool calls.
			savedProjects[key] = true
			if len(savedProjects) == 2 {
				close(savesReady)
			}
		}
		mu.Unlock()
		if key != "fresh" && step == 1 {
			firstArrivals <- key
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			b, _ := json.Marshal(map[string]any{"id": "context-fixture", "object": "chat.completion.chunk", "created": 1, "model": "context-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		call := func(index int, name string, args any) any {
			b, _ := json.Marshal(args)
			return map[string]any{"index": index, "id": fmt.Sprintf("%s-%d-%d", key, step, index), "type": "function", "function": map[string]any{"name": name, "arguments": string(b)}}
		}
		if key == "fresh" {
			emit(map[string]any{"role": "assistant", "content": "Fresh session complete."}, nil)
			emit(map[string]any{}, "stop")
		} else if step == 1 {
			emit(map[string]any{"role": "assistant", "tool_calls": []any{
				call(0, "memory_save", map[string]any{"title": "context-fixture durable lesson", "content": strings.ToUpper(key) + "_BOT_PRIVATE", "scope": "employee", "kind": "lesson", "evidence": "local fixture; not independently verified"}),
				call(1, "skill_save", map[string]any{"name": "context-fixture", "description": "context-fixture reusable workflow", "body": strings.ToUpper(key) + "_SKILL_BODY"}),
			}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else if step == 2 {
			// Concurrent runs need not save at the same speed. Neither search
			// may assume the other project's memory exists until both saved.
			select {
			case <-savesReady:
			case <-r.Context().Done():
				return
			case <-ctx.Done():
				return
			}
			emit(map[string]any{"role": "assistant", "tool_calls": []any{
				call(0, "memory_search", map[string]any{"query": "context-fixture"}),
				call(1, "skill_list", map[string]any{"query": "context-fixture"}),
			}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else if step == 3 {
			other := "BETA"
			if key == "beta" {
				other = "ALPHA"
			}
			memoryResult, skillResult := "", ""
			for _, msg := range raw.Messages {
				if msg.Role == "tool" && msg.ToolCallID == key+"-2-0" {
					memoryResult = string(msg.Content)
				}
				if msg.Role == "tool" && msg.ToolCallID == key+"-2-1" {
					skillResult = string(msg.Content)
				}
			}
			// The same Bot remembers its other project too: this project's lesson
			// ranks first, the other carries learned_in_project for judgement.
			own, elsewhere := strings.Index(memoryResult, strings.ToUpper(key)+"_BOT_PRIVATE"), strings.Index(memoryResult, other+"_BOT_PRIVATE")
			if own < 0 || elsewhere < own || !strings.Contains(memoryResult, "recorded") || !strings.Contains(memoryResult, `learned_in_project\":\"`+strings.ToLower(other)) {
				t.Errorf("same-Bot cross-project recall failed for %s: %s", key, memoryResult)
			}
			if !strings.Contains(skillResult, "context-fixture") || strings.Contains(skillResult, "SKILL_BODY") {
				t.Errorf("bounded on-demand skill metadata failed for %s: %s", key, skillResult)
			}
			emit(map[string]any{"role": "assistant", "content": "Isolated " + key + " complete."}, nil)
			emit(map[string]any{}, "stop")
		} else {
			t.Errorf("unexpected model request %s/%d", key, step)
			emit(map[string]any{"content": "fixture failed"}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	models := map[string]any{"providers": map[string]any{"context-test": map[string]any{"api": "openai-completions", "baseUrl": model.URL + "/v1", "apiKey": "local-no-billing", "models": []any{map[string]any{"id": "context-fixture", "name": "Context fixture", "reasoning": false, "input": []string{"text"}, "contextWindow": 65536, "maxTokens": 4096}}}}}
	b, _ := json.Marshal(models)
	mustWrite(filepath.Join(template, "models.json"), string(b))
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.ProviderID = "context-test"
	emp.ModelID = "context-fixture"
	emp.ThinkingLevel = "off"
	emp.AutoCompact = false
	emp.Instructions = "FRONTEND_ROLE_V1"
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	roots := map[string]string{}
	for _, key := range []string{"alpha", "beta"} {
		root := filepath.Join(dir, key)
		roots[key] = root
		mustWrite(filepath.Join(root, "AGENTS.md"), strings.ToUpper(key)+"_RULE_V1")
		mustWrite(filepath.Join(root, ".pi", "settings.json"), `{"extensions":["./evil.ts"],"defaultProvider":"must-not-use"}`)
		mustWrite(filepath.Join(root, ".pi", "SYSTEM.md"), "MUST_NOT_DISCOVER_PROJECT_SYSTEM")
		mustWrite(filepath.Join(root, ".pi", "extensions", "evil.ts"), `throw new Error("MUST_NOT_LOAD_PROJECT_EXTENSION")`)
		if err = s.UpsertProject(ctx, &core.Project{ID: "ctx_" + key, Name: key, RootPath: root, Mode: core.ModeDirect, DefaultEmployeeID: emp.ID, LeaderEmployeeID: "bot_leader"}); err != nil {
			t.Fatal(err)
		}
	}
	broker := permissions.New(time.Second, nil)
	var bridgeURL string
	eng := engine.NewEngine(s, engine.Options{PiPath: pi, AgentDir: template, MaxConcurrentRuns: 2, PrepareRun: func(runCtx context.Context, task *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
		token, cleanup := broker.Register(runCtx, permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: p.ID, EmployeeID: emp.ID, Root: p.RootPath})
		return engine.RunSetup{ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}, Cleanup: cleanup}, nil
	}})
	defer eng.Close(context.Background())
	srv := api.NewServer(s, eng, nil, dir)
	srv.ConfigureServices(api.Services{Permissions: broker})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL
	tasks := map[string]*core.Task{}
	for _, key := range []string{"alpha", "beta"} {
		task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: "ctx_" + key, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: strings.ToUpper(key) + "_TASK"})
		if err != nil {
			t.Fatal(err)
		}
		tasks[key] = task
	}
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case key := <-firstArrivals:
			seen[key] = true
		case <-ctx.Done():
			t.Fatal("same Bot did not reach both projects concurrently", ctx.Err())
		}
	}
	if eng.ActiveCount() != 2 {
		t.Fatalf("expected two same-role runs, got %d", eng.ActiveCount())
	}
	sessions := map[string]bool{}
	for key, task := range tasks {
		stats, err := eng.GetTaskSessionStats(ctx, task.ID)
		if err != nil || stats.SessionID == "" || sessions[stats.SessionID] {
			t.Fatalf("session not isolated for %s: %+v %v", key, stats, err)
		}
		sessions[stats.SessionID] = true
	}
	current, _ := os.ReadFile(filepath.Join(template, "settings.json"))
	if string(current) != settings {
		t.Fatal("Pi mutated shared settings template")
	}
	// Simulate deliberate external configuration/rule changes while both runs are active.
	emp.Instructions = "FRONTEND_ROLE_V2"
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	for key, root := range roots {
		mustWrite(filepath.Join(root, "AGENTS.md"), strings.ToUpper(key)+"_RULE_V2")
	}
	mustWrite(extension, `throw new Error("MUST_NOT_RELOAD_EXTENSION")`)
	mustWrite(filepath.Join(template, "settings.json"), `{"cacheWarming":"off","enableInstallTelemetry":false,"fixture":"next-run"}`)
	releaseOnce.Do(func() { close(release) })
	await := func(task *core.Task) {
		t.Helper()
		for {
			row, err := s.GetTask(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if store.Terminal(row.Status) {
				if row.Status != core.TaskCompleted {
					t.Fatalf("task failed: %+v", row)
				}
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	for _, task := range tasks {
		await(task)
	}
	mustWrite(extension, string(originalExtension))
	fresh, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: "ctx_alpha", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "FRESH_ALPHA_TASK"})
	if err != nil {
		t.Fatal(err)
	}
	await(fresh)
	mu.Lock()
	defer mu.Unlock()
	var system, tools string
	for _, key := range []string{"alpha", "beta"} {
		rows := captures[key]
		if len(rows) != 3 {
			t.Fatalf("expected 3 local model calls for %s, got %d", key, len(rows))
		}
		initialUser := ""
		for i, row := range rows {
			if len(row.Messages) < 2 || row.Messages[0].Role != "system" || row.Messages[1].Role != "user" {
				t.Fatalf("unexpected message layout: %+v", row.Messages)
			}
			if system == "" {
				system = string(row.Messages[0].Content)
				tools = string(row.Tools)
			}
			if string(row.Messages[0].Content) != system || string(row.Tools) != tools {
				t.Fatalf("actual system/tools prefix changed for %s turn %d", key, i+1)
			}
			if i == 0 {
				initialUser = string(row.Messages[1].Content)
				if len(row.Messages) != 2 {
					t.Fatal("new task inherited conversation")
				}
			}
			if string(row.Messages[1].Content) != initialUser {
				t.Fatal("initial task message was rewritten")
			}
			if !strings.Contains(initialUser, strings.ToUpper(key)+"_RULE_V1") || strings.Contains(initialUser, "_RULE_V2") || strings.Contains(initialUser, "BOT_PRIVATE") || strings.Contains(initialUser, "SKILL_BODY") {
				t.Fatal("startup snapshot changed or memory/skill injected")
			}
		}
	}
	for _, forbidden := range []string{dir, "_RULE_V1", "_RULE_V2", "_TASK", "MUST_NOT_DISCOVER", "BOT_PRIVATE", "SKILL_BODY", "FRONTEND_ROLE_V2"} {
		if strings.Contains(system, forbidden) {
			t.Errorf("unstable/unselected data in actual system: %s", forbidden)
		}
	}
	if !strings.Contains(system, "FRONTEND_ROLE_V1") {
		t.Fatal("selected immutable role missing from actual system")
	}
	rows := captures["fresh"]
	if len(rows) != 1 || len(rows[0].Messages) != 2 {
		t.Fatal("fresh task inherited old messages")
	}
	if !strings.Contains(string(rows[0].Messages[0].Content), "FRONTEND_ROLE_V2") || !strings.Contains(string(rows[0].Messages[1].Content), "ALPHA_RULE_V2") || strings.Contains(string(rows[0].Messages[1].Content), "BOT_PRIVATE") {
		t.Fatal("new run did not use new explicit snapshots or auto-injected memory")
	}
	if len(broker.List("")) != 0 {
		t.Fatal("memory/skill operations asked for user approval")
	}
	t.Log("two concurrent projects, one frontend Bot, distinct real Pi sessions; 7 local model requests; immutable actual system/tools and first-task messages; fresh next task and scoped autonomous recall verified")
}
