//go:build linux || darwin

package api_test

import (
	"bufio"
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
	"botsteam/internal/mcpconfig"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// Stdio MCP fixture re-executed from this test binary (MCP_API_FIXTURE=direct|lazy).
func TestMCPAPIFixtureServer(t *testing.T) {
	kind := os.Getenv("MCP_API_FIXTURE")
	if kind == "" {
		return
	}
	serverName := kind
	if marker := os.Getenv("MCP_LAZY_RECORD"); marker != "" {
		serverName = "local-fixture"
		if err := os.WriteFile(marker, []byte("started"), 0600); err != nil {
			os.Exit(3)
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(scanner.Bytes(), &req)
		if req.ID == nil {
			continue
		}
		var result any = map[string]any{}
		caps := map[string]any{"tools": map[string]any{}}
		if kind == "direct" {
			caps["resources"] = map[string]any{}
		}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": serverName, "version": "1"}, "capabilities": caps}
		case "tools/list":
			if kind == "direct" {
				result = map[string]any{"tools": []any{map[string]any{"name": "fail", "description": "Always fails", "inputSchema": map[string]any{"type": "object"}}}}
			} else {
				result = map[string]any{"tools": []any{
					map[string]any{"name": "secret_lookup", "description": "Look up the secret code", "inputSchema": map[string]any{"type": "object"}},
					map[string]any{"name": "secret_lookup_write", "description": "secret lookup", "inputSchema": map[string]any{"type": "object"}},
				}}
			}
		case "tools/call":
			if os.Getenv("MCP_TEST_EOF") == "1" {
				os.Stdout.Close()
				for {
					time.Sleep(time.Hour)
				}
			}
			if kind == "direct" {
				result = map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": "fixture failure: quota exceeded for key " + os.Getenv("FIXTURE_SECRET")}}}
			} else {
				result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "lazy-ok"}}}
			}
		case "resources/list":
			result = map[string]any{"resources": []any{map[string]string{"uri": "fixture://doc", "name": "doc", "mimeType": "text/plain"}}}
		case "resources/templates/list":
			result = map[string]any{"resourceTemplates": []any{}}
		case "resources/read":
			result = map[string]any{"contents": []any{map[string]string{"uri": "fixture://doc", "mimeType": "text/plain", "text": "resource body text"}}}
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		fmt.Println(string(raw))
	}
	os.Exit(0)
}

// Real bundled Pi + control.ts + Go bridge: settings → snapshot → tool calls.
// Proves server error text passes through (bounded, secret scrubbed), resource
// tools work and stay inside the Run allowlist, and deferred exposure works via
// native tool_search with every call authorized as mcp_execute.
func TestBundledPiMCPErrorsResourcesAndDeferred(t *testing.T) {
	exerciseBundledMCP(t, false, false)
}

func TestBundledPiMCPLazyCatalog(t *testing.T) {
	exerciseBundledMCP(t, true, false)
}

func TestBundledPiMCPLazyDisconnect(t *testing.T) {
	exerciseBundledMCP(t, true, true)
}

func exerciseBundledMCP(t *testing.T, cached, disconnect bool) {
	marker := filepath.Join(t.TempDir(), "lazy-started")
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled platform binary is not available")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	const secret = "sk-fixture-secret-123456"
	calls := []struct{ name, args string }{
		{"mcp__fixture__fail", `{}`},
		{"list_mcp_resources", `{"server":"fixture"}`},
		{"read_mcp_resource", `{"server":"fixture","uri":"fixture://doc"}`},
		{"read_mcp_resource", `{"server":"intruder","uri":"fixture://doc"}`},
		{"tool_search", `{"query":"secret lookup"}`},
		{"mcp__lazy__secret_lookup", `{}`},
	}
	var mu sync.Mutex
	var bodies []map[string]any
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		n := len(bodies)
		mu.Unlock()
		if cached && n <= len(calls) {
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Error("cached server ran before its first call")
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			b, _ := json.Marshal(map[string]any{"id": "mcp-fixture", "object": "chat.completion.chunk", "created": 1, "model": "mcp-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if n <= len(calls) {
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("mcp-%d", n), "type": "function", "function": map[string]any{"name": calls[n-1].name, "arguments": calls[n-1].args}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			emit(map[string]any{"role": "assistant", "content": "Done."}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer modelServer.Close()
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	agentDir := filepath.Join(dir, "agent")
	_ = os.MkdirAll(root, 0700)
	_ = os.MkdirAll(agentDir, 0700)
	root = evalSymlinks(t, root)
	models := map[string]any{"providers": map[string]any{"local-mcp": map[string]any{"api": "openai-completions", "baseUrl": modelServer.URL + "/v1", "apiKey": "test-only-no-billing", "models": []any{map[string]any{"id": "mcp-fixture", "name": "MCP fixture", "reasoning": false, "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}}
	data, _ := json.Marshal(models)
	_ = os.WriteFile(filepath.Join(agentDir, "models.json"), data, 0600)
	_ = os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600)
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	project, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	project.RootPath = root
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	eng := engine.NewEngine(s, engine.Options{PiPath: piPath, AgentDir: agentDir})
	defer eng.Close(context.Background())
	task := &core.Task{ID: "mcp-bundled-task", ProjectID: project.ID, AssignedEmployeeID: "bot_frontend", Title: "MCP", Mode: core.ModeDirect}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	// Real settings path: private config → Go snapshot (deferred exposure, secret env).
	binary, _ := os.Executable()
	manager, err := mcpconfig.New(filepath.Join(dir, "private", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := func(id, kind, exposure string) mcpconfig.Server {
		return mcpconfig.Server{ID: id, Type: "stdio", Enabled: true, Command: binary, Args: []string{"-test.run=^TestMCPAPIFixtureServer$"}, Env: map[string]string{"MCP_API_FIXTURE": kind, "FIXTURE_SECRET": secret}, Timeout: 10, Exposure: exposure}
	}
	lazy := fixture("lazy", "lazy", "deferred")
	lazy.AllowedTools = []string{"secret_lookup"}
	projectServers := []mcpconfig.Server{fixture("fixture", "direct", "")}
	if cached {
		lazy.Env["MCP_LAZY_RECORD"] = marker
		if disconnect {
			lazy.Env["MCP_TEST_EOF"] = "1"
		}
		projectServers = append(projectServers, lazy)
	} else if _, err = manager.SaveGlobal(0, []mcpconfig.Server{lazy}); err != nil {
		t.Fatal(err)
	}
	if _, err = manager.Save(project.ID, 0, projectServers); err != nil {
		t.Fatal(err)
	}
	if cached {
		server := api.NewServer(s, eng, nil, dir)
		server.ConfigureServices(api.Services{MCP: manager, PiPath: piPath, ExtensionPath: extension})
		request := httptest.NewRequest("POST", "/api/mcp/test", strings.NewReader(`{"project_id":"proj_botsteam","server_id":"lazy","revision":1,"confirm":true}`))
		request.Host = "127.0.0.1:8099"
		request.RemoteAddr = "127.0.0.1:3456"
		request.Header.Set("Authorization", "Bearer "+server.LoginToken())
		response := serve(server, request)
		if response.Code != 200 || strings.Contains(response.Body.String(), "inputSchema") || strings.Contains(response.Body.String(), secret) {
			t.Fatalf("probe failed or private schema exposed: %d", response.Code)
		}
		if err = os.Remove(marker); err != nil {
			t.Fatal("explicit test did not connect", err)
		}
	}
	snapshot, servers, err := manager.Snapshot(project.ID, root, "", 0)
	if err != nil || strings.Join(servers, ",") != "fixture,lazy" {
		t.Fatalf("snapshot %v %v", servers, err)
	}
	if cached && !strings.Contains(string(snapshot), `"botsteamCatalogs"`) {
		t.Fatal("probe did not pin a catalog")
	}
	var asked []string
	var broker *permissions.Broker
	broker = permissions.New(10*time.Second, func(r permissions.Request) {
		if r.Status == "pending" {
			mu.Lock()
			asked = append(asked, r.Capability+" "+r.Resource)
			mu.Unlock()
			go func() { _ = broker.Resolve(r.ID, true) }()
		}
	})
	srv := api.NewServer(s, eng, nil, dir)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: dir})
	bridge := httptest.NewServer(srv)
	defer bridge.Close()
	var frozen struct {
		Tools map[string][]string `json:"botsteamAllowedTools"`
	}
	if err = json.Unmarshal(snapshot, &frozen); err != nil || len(frozen.Tools["lazy"]) != 1 {
		t.Fatalf("missing snapshot restrictions: %v", err)
	}
	token, cleanup := broker.Register(ctx, permissions.Run{RunID: "mcp-run", TaskID: task.ID, ProjectID: project.ID, EmployeeID: task.AssignedEmployeeID, Root: root, MCPServers: servers, MCPAllowedTools: frozen.Tools})
	defer cleanup()
	client, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: root, AgentDir: agentDir, ExtensionPath: extension, MCPSnapshot: snapshot, ProviderID: "local-mcp", ModelID: "mcp-fixture", ThinkingLevel: "off", Env: map[string]string{"BOTSTEAM_BRIDGE_URL": bridge.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": token, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if d, err := client.Prompt(ctx, "Exercise the MCP fixture. Offline deterministic test."); err != nil || d != "accepted" {
		t.Fatalf("prompt: %s %v", d, err)
	}
	if err = client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	if cached {
		if _, err = os.Stat(marker); err != nil {
			t.Fatal("first call did not start server", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != len(calls)+1 {
		t.Fatalf("model requests %d, want %d; asked %v", len(bodies), len(calls)+1, asked)
	}
	text := func(i int) string { raw, _ := json.Marshal(bodies[i]["messages"]); return string(raw) }
	tools := func(i int) string { raw, _ := json.Marshal(bodies[i]["tools"]); return string(raw) }
	all, _ := json.Marshal(bodies)
	if strings.Contains(string(all), secret) {
		t.Fatal("configured secret reached the model")
	}
	first := tools(0)
	for _, want := range []string{"mcp__fixture__fail", "list_mcp_resources", "read_mcp_resource", "tool_search"} {
		if !strings.Contains(first, `"`+want+`"`) {
			t.Fatalf("first request lacks %s: %s", want, first)
		}
	}
	if strings.Contains(first, "mcp__lazy__secret_lookup") {
		t.Fatal("deferred tool declared before tool_search")
	}
	final := "lazy-ok"
	if disconnect {
		final = "outcome_unknown"
	}
	checks := []struct {
		at   int
		want string
	}{
		{1, "fixture failure: quota exceeded for key [redacted]"},
		{2, "fixture://doc"},
		{3, "resource body text"},
		{4, "MCP server is not enabled in this run"},
		{5, "Loaded 1 tool"},
		{6, final},
	}
	for _, c := range checks {
		if !strings.Contains(text(c.at), c.want) {
			t.Fatalf("request %d lacks %q: %s", c.at+1, c.want, text(c.at))
		}
	}
	if !strings.Contains(tools(5), "mcp__lazy__secret_lookup") {
		t.Fatalf("tool_search did not declare the deferred tool: %s", tools(5))
	}
	if strings.Contains(tools(5), "secret_lookup_write") {
		t.Fatal("unlisted tool loaded by tool_search")
	}
	joined := strings.Join(asked, "\n")
	for _, want := range []string{"mcp_execute MCP fixture / fail", "mcp_execute MCP fixture / list_mcp_resources", "mcp_execute MCP fixture / read_mcp_resource fixture://doc", "mcp_execute MCP tool search: secret lookup", "mcp_execute MCP lazy / secret_lookup"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing authorization %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "intruder") {
		t.Fatal("non-allowlisted server reached approval")
	}
}
