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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadOnlyRuntimeEndpointsRejectMutations(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := evalSymlinks(t, t.TempDir())
	os.WriteFile(filepath.Join(root, "fixture.txt"), []byte("hello\n"), 0o600)
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "ro-api-task", ProjectID: p.ID, AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Title: "Audit", ReadOnly: true}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	if err := broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_write", "shell", "plugin_execute", "mcp_execute", "computer_control"}}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: t.TempDir()})
	token, cleanup := broker.Register(ctx, permissions.Run{
		RunID: "ro-run", TaskID: task.ID, ProjectID: p.ID, EmployeeID: "bot_backend_senior",
		Root: root, MCPServers: []string{"demo"}, ReadOnly: true,
	})
	defer cleanup()

	for _, tc := range []struct{ path, body string }{
		{"file", `{"name":"write","call_id":"c1","args":{"path":"new.txt","content":"nope"}}`},
		{"file", `{"name":"edit","call_id":"c2","args":{"path":"fixture.txt","content":"nope","expected_version":"v1"}}`},
		{"authorize", `{"call_id":"c3","tool":"bash","input":{"command":"echo hi"}}`},
		{"authorize", `{"call_id":"c4","tool":"write","input":{"path":"new.txt","content":"nope"}}`},
		{"authorize", `{"call_id":"c5","tool":"mcp__demo__mutate","input":{}}`},
		{"tool", `{"name":"memory_save","call_id":"c6","args":{"title":"t","content":"c","scope":"project"}}`},
		{"tool", `{"name":"memory_forget","call_id":"c7","args":{"id":"mem_1","revision":1}}`},
		{"tool", `{"name":"skill_save","call_id":"c8","args":{"name":"s","description":"d","body":"b"}}`},
		{"tool", `{"name":"plugin_call","call_id":"c9","args":{"plugin_id":"p","tool":"t","input":{}}}`},
		{"tool", `{"name":"computer_action","call_id":"c10","args":{"action":"click","x":1,"y":1}}`},
		{"catalog", `{}`},
	} {
		t.Run(tc.path+"_"+tc.body[:min(24, len(tc.body))], func(t *testing.T) {
			r := request("POST", "/api/runtime/"+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, r)
			if w.Code != 403 {
				t.Fatalf("expected 403 for %s %s, got %d: %s", tc.path, tc.body, w.Code, w.Body.String())
			}
		})
	}
	// Read-only operations still succeed cleanly.
	for _, tc := range []struct{ path, body string }{
		{"file", `{"name":"read","call_id":"r1","args":{"path":"fixture.txt"}}`},
		{"tool", `{"name":"ls","call_id":"r2","args":{"path":"."}}`},
		{"tool", `{"name":"grep","call_id":"r3","args":{"pattern":"hello"}}`},
		{"tool", `{"name":"memory_list","call_id":"list","args":{"limit":2}}`},
		{"tool", `{"name":"memory_search","call_id":"r4","args":{"query":"audit"}}`},
	} {
		r := request("POST", "/api/runtime/"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("read-only allowed call %s failed: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("blocked write created file")
	}
	if len(broker.List("")) != 0 {
		t.Fatal("read-only rejections created approval requests")
	}
}

// Real bundled Pi + real production control.ts + loopback SSE upstream.
// Verifies 3 parallel read_only shards of the SAME Bot:
//  1. Mutating tools (write/edit/bash/memory_save/etc.) are absent from wire tool schemas.
//  2. All 3 shards share identical tools, system, prompt_cache_key, x-session-affinity,
//     and shared project-rules prefix.
//  3. Cold-start single-flight holds siblings until shard 1 starts streaming, then
//     siblings run concurrently in parallel.
//  4. Zero persistent member session files are written on disk for read-only shards.
func TestBundledPiParallelSameBotReadOnlyCacheAndStagger(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform Pi is unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	dir := evalSymlinks(t, t.TempDir())
	root := filepath.Join(dir, "workspace")
	agent := filepath.Join(dir, "private/agent")
	sessions := filepath.Join(dir, "private/sessions")
	for _, p := range []string{root, agent, sessions} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("SHARED_AUDIT_RULE_MARKER"), 0o600); err != nil {
		t.Fatal(err)
	}

	type wireCapture struct {
		shard     string
		arrival   time.Time
		cacheKey  string
		affinity  string
		system    string
		user      string
		toolsJSON string
		toolNames []string
	}
	var mu sync.Mutex
	var shardFirstCaptures []wireCapture
	var leaderAffinity string
	var firstStreamSent time.Time
	var totalRequests atomic.Int32
	shardCalls := map[string]int{}
	// Synchronize shards 2 & 3 after shard 1 warms the prefix to prove parallel execution.
	var siblingsArrived atomic.Int32
	siblingsBothIn := make(chan struct{})
	var siblingsOnce sync.Once
	var siblingsOverlapped atomic.Bool
	var leaderDone atomic.Bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrival := time.Now()
		var body struct {
			PromptCacheKey string `json:"prompt_cache_key"`
			Tools          []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || totalRequests.Add(1) > 20 {
			http.Error(w, "bad fixture request", 500)
			return
		}
		var system, user strings.Builder
		for _, m := range body.Messages {
			var text string
			if json.Unmarshal(m.Content, &text) != nil {
				var blocks []struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(m.Content, &blocks)
				for _, b := range blocks {
					text += b.Text
				}
			}
			switch m.Role {
			case "system", "developer":
				system.WriteString(text)
			case "user":
				user.WriteString(text)
			}
		}
		toolNames := make([]string, 0, len(body.Tools))
		for _, tl := range body.Tools {
			toolNames = append(toolNames, tl.Function.Name)
		}
		toolsRaw, _ := json.Marshal(body.Tools)
		affinity := r.Header.Get("x-session-affinity")

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		emit := func(delta any, reason any) {
			raw, _ := json.Marshal(map[string]any{"id": "ro-fixture", "object": "chat.completion.chunk", "created": 1, "model": "ro-model", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
			if flusher != nil {
				flusher.Flush()
			}
		}
		call := func(id, name string, args any) {
			raw, _ := json.Marshal(args)
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(raw)}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		}
		final := func(text string) {
			emit(map[string]any{"role": "assistant", "content": text}, nil)
			emit(map[string]any{}, "stop")
		}
		defer fmt.Fprint(w, "data: [DONE]\n\n")

		sysStr, userStr := system.String(), user.String()
		if strings.Contains(sysStr, "Selected role: Backend Auditor") {
			shard := "unknown"
			for _, key := range []string{"SHARD_ACP", "SHARD_ENGINE", "SHARD_API"} {
				if strings.Contains(userStr, key) {
					shard = key
					break
				}
			}
			mu.Lock()
			shardCalls[shard]++
			step := shardCalls[shard]
			firstOrder := 0
			if step == 1 {
				shardFirstCaptures = append(shardFirstCaptures, wireCapture{
					shard: shard, arrival: arrival, cacheKey: body.PromptCacheKey, affinity: affinity,
					system: sysStr, user: userStr, toolsJSON: string(toolsRaw), toolNames: toolNames,
				})
				firstOrder = len(shardFirstCaptures)
			}
			mu.Unlock()

			if step == 1 && firstOrder == 1 {
				// Hold the cold-start leader briefly before streaming to confirm
				// siblings wait for the first stream event rather than stampeding.
				time.Sleep(180 * time.Millisecond)
				mu.Lock()
				firstStreamSent = time.Now()
				mu.Unlock()
				call("ro-read-"+shard, "read", map[string]any{"path": "AGENTS.md"})
				return
			}
			if step == 1 && firstOrder >= 2 {
				// Prove the remaining 2 siblings run concurrently after warmup.
				if siblingsArrived.Add(1) == 2 {
					siblingsOverlapped.Store(true)
					siblingsOnce.Do(func() { close(siblingsBothIn) })
				} else {
					select {
					case <-siblingsBothIn:
					case <-time.After(5 * time.Second):
					}
				}
				final("Audited " + shard + " cleanly.")
				return
			}
			final("Audited " + shard + " after reading AGENTS.md.")
			return
		}

		// Coordinator turns
		mu.Lock()
		leaderAffinity = affinity
		mu.Unlock()
		if strings.Contains(userStr, `"status":"completed"`) {
			leaderDone.Store(true)
			final("All 3 read-only audit shards finished.")
			return
		}
		call("plan-ro", "delegate_tasks", map[string]any{
			"plan_id": "ro-parallel-v1",
			"summary": "Parallel read-only module audit",
			"tasks": []any{
				map[string]any{"key": "acp", "assigned_employee_id": "bot_backend_senior", "read_only": true, "assessment": map[string]any{"work_class": "routine", "selection_reason": "Read-only ACP shard", "required_tools": []string{"files"}}, "title": "Audit ACP", "description": "Inspect SHARD_ACP module.", "acceptance": "Report ACP findings"},
				map[string]any{"key": "engine", "assigned_employee_id": "bot_backend_senior", "read_only": true, "assessment": map[string]any{"work_class": "routine", "selection_reason": "Read-only engine shard", "required_tools": []string{"files"}}, "title": "Audit Engine", "description": "Inspect SHARD_ENGINE module.", "acceptance": "Report engine findings"},
				map[string]any{"key": "api", "assigned_employee_id": "bot_backend_senior", "read_only": true, "assessment": map[string]any{"work_class": "routine", "selection_reason": "Read-only API shard", "required_tools": []string{"files"}}, "title": "Audit API", "description": "Inspect SHARD_API module.", "acceptance": "Report API findings"},
			},
		})
	}))
	defer upstream.Close()

	models := map[string]any{"providers": map[string]any{"offline-ro": map[string]any{
		"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "test-only-no-billing",
		"models": []any{map[string]any{"id": "ro-model", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096, "compat": map[string]any{"supportsLongCacheRetention": true}}},
	}}}
	rawModels, _ := json.Marshal(models)
	os.WriteFile(filepath.Join(agent, "models.json"), rawModels, 0o600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600)

	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath, p.Mode = root, core.ModeLeader
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"bot_leader": "Leader Fixture", "bot_backend_senior": "Backend Auditor"} {
		emp, _ := db.GetEmployee(ctx, id)
		emp.Name, emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.AutoCompact = name, "offline-ro", "ro-model", "off", false
		emp.ToolCapabilities = []string{"files", "shell", "planning"}
		if id != "bot_leader" {
			emp.ToolCapabilities = []string{"files", "shell"}
		}
		if err = db.UpsertEmployee(ctx, emp); err != nil {
			t.Fatal(err)
		}
	}
	broker := permissions.New(time.Second, nil)
	if err = broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_write", "shell"}}); err != nil {
		t.Fatal(err)
	}
	bridgeURL := ""
	eng := engine.NewEngine(db, engine.Options{
		PiPath: piPath, AgentDir: agent, SessionDir: sessions, MaxConcurrentRuns: 4,
		PrepareRun: func(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
			token, cleanup := broker.Register(ctx, permissions.Run{
				RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID,
				Root: root, ToolCapabilities: emp.ToolCapabilities, ReadOnly: task.ReadOnly,
			})
			return engine.RunSetup{
				ExtensionPath: extension,
				Env: map[string]string{
					"BOTSTEAM_BRIDGE_URL": bridgeURL + "/api/runtime",
					"BOTSTEAM_RUN_TOKEN":  token,
					"PI_CACHE_RETENTION":  "long",
					"PI_OFFLINE":          "1",
					"PI_TELEMETRY":        "0",
				},
				Cleanup: cleanup,
			}, nil
		},
	})
	defer eng.Close(context.Background())
	srv := api.NewServer(db, eng, nil, root)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: filepath.Join(dir, "private")})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	bridgeURL = bridge.URL

	task, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, Mode: core.ModeLeader, Title: "Parallel read-only audit"})
	if err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		if latest, _ := db.GetTask(ctx, task.ID); latest != nil && store.Terminal(latest.Status) {
			task = latest
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if task.Status != core.TaskCompleted || !leaderDone.Load() {
		t.Fatalf("coordinator did not complete: %s %q", task.Status, task.ResultSummary)
	}
	children, err := db.ListSubtasks(ctx, task.ID)
	if err != nil || len(children) != 3 {
		t.Fatalf("expected 3 children, got %d err=%v", len(children), err)
	}
	for _, child := range children {
		if child.Status != core.TaskCompleted || !child.ReadOnly {
			t.Fatalf("child not completed/read-only: %+v", child)
		}
	}

	mu.Lock()
	captures := append([]wireCapture(nil), shardFirstCaptures...)
	sentAt := firstStreamSent
	leadAff := leaderAffinity
	mu.Unlock()
	if len(captures) != 3 {
		t.Fatalf("expected 3 first-turn shard captures, got %d", len(captures))
	}

	// 1. Cold-start single-flight stagger: shards 2 & 3 waited until shard 1 started streaming.
	for i := 1; i < len(captures); i++ {
		if captures[i].arrival.Before(sentAt) {
			t.Fatalf("shard %d (%s) arrived at %v BEFORE leader streamed at %v (cache stampede)", i+1, captures[i].shard, captures[i].arrival, sentAt)
		}
	}
	if !siblingsOverlapped.Load() {
		t.Fatal("shards 2 & 3 did not run concurrently after leader warmed the prefix")
	}

	// 2. Identical tools, system, cache key, session affinity, and shared project-rules prefix.
	first := captures[0]
	if first.cacheKey == "" || first.affinity == "" || first.affinity == leadAff {
		t.Fatalf("missing/colliding cache routing: key=%q affinity=%q leaderAffinity=%q", first.cacheKey, first.affinity, leadAff)
	}
	for _, blocked := range []string{"write", "edit", "bash", "powershell", "memory_save", "memory_forget", "skill_save", "plugin_call", "plugin_list", "computer_action"} {
		if slices.Contains(first.toolNames, blocked) {
			t.Fatalf("read-only shard advertised forbidden tool %q in %v", blocked, first.toolNames)
		}
	}
	for _, required := range []string{"read", "grep", "find", "ls", "memory_list", "memory_search"} {
		if !slices.Contains(first.toolNames, required) {
			t.Fatalf("read-only shard missing allowed tool %q in %v", required, first.toolNames)
		}
	}
	for i := 1; i < len(captures); i++ {
		c := captures[i]
		if c.toolsJSON != first.toolsJSON || c.system != first.system || c.cacheKey != first.cacheKey || c.affinity != first.affinity {
			t.Fatalf("shard %d diverged from shared cache prefix: key=%q/%q aff=%q/%q", i+1, c.cacheKey, first.cacheKey, c.affinity, first.affinity)
		}
		common := 0
		for common < len(first.user) && common < len(c.user) && first.user[common] == c.user[common] {
			common++
		}
		if !strings.Contains(first.user[:common], "SHARED_AUDIT_RULE_MARKER") {
			t.Fatalf("shared user prefix missed AGENTS.md rules: common=%d", common)
		}
	}

	// 3. No durable member session directory written for read-only shards.
	entries, err := os.ReadDir(sessions)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "w-") || strings.HasPrefix(entry.Name(), "t-") {
			t.Fatalf("read-only shards left member session dir %s", entry.Name())
		}
	}
}
