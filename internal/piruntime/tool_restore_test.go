package piruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// A resumed Pi session restores the tool loadout recorded in its transcript.
// Tools registered after that transcript was written (new BotsTeam features or
// re-enabled role capabilities) must still reach the model; capability
// filtering must still apply. Real bundled Pi + loopback fake upstream only.
func TestPiResumedSessionActivatesCurrentExtensionTools(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	var mu sync.Mutex
	var requests [][]string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		names := []string{}
		for _, tool := range body.Tools {
			names = append(names, tool.Function.Name)
		}
		mu.Lock()
		requests = append(requests, names)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": "ok"}, "finish_reason": nil}, {"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}} {
			raw, _ := json.Marshal(map[string]any{"id": "restore-fixture", "object": "chat.completion.chunk", "created": 1, "model": "chat-fixture", "choices": []any{choice}})
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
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
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"fixture": map[string]any{"api": "openai-completions", "baseUrl": upstream.URL + "/v1", "apiKey": "local-fixture", "models": []any{map[string]any{"id": "chat-fixture", "contextWindow": 32768, "maxTokens": 1024}}}}})
	if err := os.WriteFile(filepath.Join(agent, "models.json"), models, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false,"retry":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, caps := range []string{`["files"]`, "null", `["files"]`} {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		client, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: dir, AgentDir: agent, ExtensionPath: extension, SystemPrompt: "Tool restore fixture.", ProviderID: "fixture", ModelID: "chat-fixture", ThinkingLevel: "off", SessionDir: sessions, SessionID: "tool-restore-session", Env: map[string]string{"HOME": home, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": bridge.URL, "BOTSTEAM_RUN_TOKEN": "fixture-run-token", "BOTSTEAM_TOOLSET": "member", "BOTSTEAM_TOOL_CAPABILITIES": caps, "BOTSTEAM_MCP_CONFIG": "", "BOTSTEAM_SSH_TOOLS": "", "BOTSTEAM_CACHE_KEY": "", "OPENAI_API_KEY": "", "OPENAI_BASE_URL": ""}})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if err = client.Start(ctx); err == nil {
			if _, err = client.Prompt(ctx, "hello"); err == nil {
				err = client.WaitSettled(ctx)
			}
		}
		client.Close()
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 {
		t.Fatalf("requests=%d", len(requests))
	}
	has := func(names []string, want string) bool {
		for _, name := range names {
			if name == want {
				return true
			}
		}
		return false
	}
	for i, names := range requests {
		if !has(names, "GenerateImages") || !has(names, "write") {
			t.Fatalf("request %d lost always-enabled tools: %v", i, names)
		}
	}
	if has(requests[0], "bash") || has(requests[0], "Browser") {
		t.Fatalf("files-only run exposed disabled tools: %v", requests[0])
	}
	if !has(requests[1], "bash") || !has(requests[1], "Browser") {
		t.Fatalf("resumed session did not activate newly registered tools: %v", requests[1])
	}
	if has(requests[2], "bash") || has(requests[2], "Browser") {
		t.Fatalf("resumed files-only run kept disabled tools: %v", requests[2])
	}
}
