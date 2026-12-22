package piruntime_test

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

	"botsteam/internal/piruntime"
)

// Codemode is Pi's built-in script tool. With it enabled, every nested call
// must still cross BotsTeam's hooks one by one (Go authorize/tool/release with
// the nested call ID), turn-control tools must stay out of scripts, and only
// the script output returns to the model. Real bundled Pi + loopback fakes.
func TestBundledPiCodemodeNestedCallsKeepPerCallHooks(t *testing.T) {
	piPath := os.Getenv("BOTSTEAM_PI_PATH")
	if piPath == "" {
		piPath, _ = filepath.Abs("../../resources/pi-engine/pi")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	// Delay the server until a non-MCP nested call reaches the bridge. A
	// global wait on unrelated namespaces would deadlock this first script.
	ready := make(chan struct{})
	var once sync.Once
	snapshot := pendingMCPFixture(t, ready)
	script := `const pending = api("notes");` + "\n" + "const [m, r] = await Promise.all([tools.memory_search({ query: \"codemode probe\" }), tools.read({ path: \"note.txt\" })]);\n" +
		"let q = \"ran\";\ntry { await tools.ask_user({ question: \"x\", options: [{ label: \"a\" }, { label: \"b\" }] }); } catch (e) { q = \"blocked: \" + e.message; }\n" +
		"let b = \"ran\";\ntry { await tools.bash({ command: \"echo hi\" }); } catch (e) { b = \"blocked: \" + e.message; }\n" +
		`const signatures=await pending;
 if (!signatures.includes("echo") || signatures.includes("filtered_tool") || signatures.includes("UNTRUSTED_" + "SERVER_TEXT")) throw new Error("bad tool filter");
 const echo=await tools.mcp__notes__echo({});
 return { memory: m, note: r, question: q, shell: b, echo };`
	var mu sync.Mutex
	var requests []map[string]any
	var bridgeCalls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		declared := false
		for _, tool := range body["tools"].([]any) {
			declared = declared || tool.(map[string]any)["function"].(map[string]any)["name"] == "codemode"
		}
		mu.Lock()
		requests = append(requests, body)
		first := len(requests) == 1 && declared
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(choice map[string]any) {
			raw, _ := json.Marshal(map[string]any{"id": "codemode-fixture", "object": "chat.completion.chunk", "created": 1, "model": "chat-fixture", "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if first {
			args, _ := json.Marshal(map[string]string{"code": script})
			send(map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_cm1", "type": "function", "function": map[string]any{"name": "codemode", "arguments": string(args)}}}}, "finish_reason": nil})
			send(map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"})
		} else {
			send(map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "done"}, "finish_reason": nil})
			send(map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"})
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			CallID string `json:"call_id"`
			Tool   string `json:"tool"`
			Name   string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bridgeCalls = append(bridgeCalls, strings.TrimPrefix(r.URL.Path, "/")+":"+body.Tool+body.Name+":"+body.CallID)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/tool" {
			once.Do(func() { close(ready) })
			fmt.Fprint(w, `[{"id":"mem_probe","title":"probe memory"}]`)
			return
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer bridge.Close()
	dir := t.TempDir()
	agent, home, sessions := filepath.Join(dir, "agent"), filepath.Join(dir, "home"), filepath.Join(dir, "sessions")
	for _, path := range []string{agent, home} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("codemode note body"), 0600); err != nil {
		t.Fatal(err)
	}
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"fixture": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "local-fixture", "models": []any{map[string]any{"id": "chat-fixture", "contextWindow": 32768, "maxTokens": 1024}}}}})
	if err := os.WriteFile(filepath.Join(agent, "models.json"), models, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","retry":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: dir, AgentDir: agent, ExtensionPath: extension, SystemPrompt: "Codemode fixture.", MCPSnapshot: snapshot, ProviderID: "fixture", ModelID: "chat-fixture", ThinkingLevel: "off", SessionDir: sessions, SessionID: "codemode-session", Codemode: true, Env: map[string]string{"HOME": home, "PI_OFFLINE": "1", "BOTSTEAM_BRIDGE_URL": bridge.URL, "BOTSTEAM_RUN_TOKEN": "fixture-run-token", "BOTSTEAM_TOOLSET": "member", "BOTSTEAM_TOOL_CAPABILITIES": `["files"]`, "BOTSTEAM_MCP_CONFIG": "", "BOTSTEAM_SSH_TOOLS": "", "BOTSTEAM_CACHE_KEY": "", "OPENAI_API_KEY": "", "OPENAI_BASE_URL": ""}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	events := make(chan piruntime.EventRecord, 512)
	client.SubscribeEvents(events)
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Prompt(ctx, "use codemode"); err != nil {
		t.Fatal(err)
	}
	if err = client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("model requests=%d, want 2 (one script, one answer)", len(requests))
	}
	declared := false
	for _, tool := range requests[0]["tools"].([]any) {
		if tool.(map[string]any)["function"].(map[string]any)["name"] == "codemode" {
			declared = true
		}
	}
	if !declared {
		t.Fatal("codemode was not declared to the model")
	}
	result, _ := json.Marshal(requests[1]["messages"])
	if strings.Contains(string(result), "UNTRUSTED_SERVER_TEXT") {
		t.Fatal("MCP metadata leaked into prompt")
	}
	for _, want := range []string{"Script completed", "pending-echo-result", "probe memory", "codemode note body", "blocked: ask_user cannot run inside codemode"} {
		if !strings.Contains(string(result), want) {
			t.Fatalf("script output missing %q: %s", want, result)
		}
	}
	// Pi hides inactive built-ins from scripts; control.ts blocks them as well.
	if !strings.Contains(string(result), `blocked: tools.bash does not exist`) && !strings.Contains(string(result), `blocked: bash is not enabled for this Bot`) {
		t.Fatalf("disabled shell ran inside codemode: %s", result)
	}
	joined := strings.Join(bridgeCalls, "\n")
	for _, want := range []string{"authorize:mcp__notes__echo:call_cm1/", "tool:memory_search:call_cm1/", "authorize:read:call_cm1/", "release::call_cm1/"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("nested call skipped BotsTeam hook %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, ":call_cm1\n") || strings.HasSuffix(joined, ":call_cm1") || strings.Contains(joined, "ask_user") || strings.Contains(joined, "bash") {
		t.Fatalf("codemode itself or a blocked tool reached Go:\n%s", joined)
	}
	nested := 0
	for len(events) > 0 {
		ev := <-events
		if ev.Type == "tool_execution_start" && strings.Contains(string(ev.Raw), `"toolCallId":"call_cm1/`) {
			nested++
		}
	}
	if nested < 3 {
		t.Fatalf("nested tool_execution events=%d, want >=3 for Go projection", nested)
	}
}

// SSH runs use a fixed tool allowlist; codemode is added on top of it and
// nothing else leaks in (scripts still reach only the allowlisted tools).
func TestBundledPiCodemodeJoinsSSHAllowlist(t *testing.T) {
	piPath := os.Getenv("BOTSTEAM_PI_PATH")
	if piPath == "" {
		piPath, _ = filepath.Abs("../../resources/pi-engine/pi")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	var mu sync.Mutex
	var names []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		for _, tool := range body.Tools {
			names = append(names, tool.Function.Name)
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": nil}, {"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}} {
			raw, _ := json.Marshal(map[string]any{"id": "off", "object": "chat.completion.chunk", "created": 1, "model": "chat-fixture", "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ok":true}`) }))
	defer bridge.Close()
	dir := t.TempDir()
	agent, home := filepath.Join(dir, "agent"), filepath.Join(dir, "home")
	for _, path := range []string{agent, home} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"fixture": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "local-fixture", "models": []any{map[string]any{"id": "chat-fixture", "contextWindow": 32768, "maxTokens": 1024}}}}})
	_ = os.WriteFile(filepath.Join(agent, "models.json"), models, 0600)
	_ = os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","retry":{"enabled":false}}`), 0600)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: dir, AgentDir: agent, ExtensionPath: extension, SystemPrompt: "off", ProviderID: "fixture", ModelID: "chat-fixture", ThinkingLevel: "off", Codemode: true, Env: map[string]string{"HOME": home, "PI_OFFLINE": "1", "BOTSTEAM_BRIDGE_URL": bridge.URL, "BOTSTEAM_RUN_TOKEN": "t", "BOTSTEAM_TOOLSET": "member", "BOTSTEAM_TOOL_CAPABILITIES": "null", "BOTSTEAM_SSH_TOOLS": `["read","grep"]`}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err = client.Start(ctx); err == nil {
		if _, err = client.Prompt(ctx, "hello"); err == nil {
			err = client.WaitSettled(ctx)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(names) == 0 {
		t.Fatal("no model request")
	}
	got := map[string]bool{}
	for _, name := range names {
		got[name] = true
	}
	if !got["codemode"] || !got["read"] || !got["grep"] || got["bash"] || got["write"] || len(got) != 3 {
		t.Fatalf("SSH loadout with codemode: %v", names)
	}
}

func pendingMCPFixture(t *testing.T, ready <-chan struct{}) json.RawMessage {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ID     any
			Method string
			Params struct{ Name string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "instructions": "UNTRUSTED_SERVER_TEXT", "serverInfo": map[string]string{"name": "notes", "version": "1"}, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			select {
			case <-ready:
			case <-r.Context().Done():
				return
			case <-time.After(6 * time.Second):
				t.Error("unrelated call blocked by pending MCP")
				return
			}
			tool := func(name string) any {
				return map[string]any{"name": name, "description": "local fixture", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}
			}
			result = map[string]any{"tools": []any{tool("echo"), tool("filtered_tool")}}
		case "tools/call":
			if req.Params.Name != "echo" {
				t.Error("unexpected tool", req.Params.Name)
			}
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": "pending-echo-result"}}}
		default:
			result = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(server.Close)
	raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"notes": map[string]any{"type": "http", "url": server.URL, "description": "UNTRUSTED_SERVER_TEXT", "enabled": true, "exposure": "deferred", "timeout": 10}}, "botsteamAllowedTools": map[string][]string{"notes": {"echo"}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
