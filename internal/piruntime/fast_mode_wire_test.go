package piruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Proves with the real bundled Pi binary + resources/extensions/control.ts that
// OpenAI Responses requests carry service_tier="priority" only when Fast mode
// is explicitly enabled for that frozen Run, and omit it when off or on Chat.
func TestPiFastModeResponsesWire(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled Pi unavailable")
	}

	var mu sync.Mutex
	var bodies []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2*1024*1024))
		if err != nil {
			w.WriteHeader(400)
			return
		}
		var body map[string]any
		if json.Unmarshal(raw, &body) != nil {
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		bodies = append(bodies, body)
		n := len(bodies)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		switch r.URL.Path {
		case "/v1/responses", "/responses":
			events := []map[string]any{
				{"type": "response.created", "response": map[string]any{"id": fmt.Sprintf("resp_%d", n), "status": "in_progress"}},
				{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"id": "msg_1", "type": "message", "role": "assistant", "status": "in_progress", "content": []any{}}},
				{"type": "response.content_part.added", "item_id": "msg_1", "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": ""}},
				{"type": "response.output_text.delta", "item_id": "msg_1", "output_index": 0, "content_index": 0, "delta": fmt.Sprintf("fast-wire-%d", n)},
				{"type": "response.content_part.done", "item_id": "msg_1", "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": fmt.Sprintf("fast-wire-%d", n)}},
				{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{"id": "msg_1", "type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": fmt.Sprintf("fast-wire-%d", n)}}}},
				{"type": "response.completed", "response": map[string]any{"id": fmt.Sprintf("resp_%d", n), "status": "completed", "service_tier": "default", "usage": map[string]any{"input_tokens": 10, "output_tokens": 4, "total_tokens": 14}}},
			}
			for _, ev := range events {
				b, _ := json.Marshal(ev)
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev["type"], b)
			}
		case "/v1/chat/completions", "/chat/completions":
			chunks := []map[string]any{
				{"id": fmt.Sprintf("chat_%d", n), "object": "chat.completion.chunk", "model": "gpt-6.2-chat", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": "chat-wire"}, "finish_reason": nil}}},
				{"id": fmt.Sprintf("chat_%d", n), "object": "chat.completion.chunk", "model": "gpt-6.2-chat", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14}},
			}
			for _, ch := range chunks {
				b, _ := json.Marshal(ch)
				fmt.Fprintf(w, "data: %s\n\n", b)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer bridge.Close()

	dir := t.TempDir()
	agent, home := filepath.Join(dir, "agent"), filepath.Join(dir, "home")
	for _, p := range []string{agent, home} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	models, _ := json.Marshal(map[string]any{
		"providers": map[string]any{
			"resp": map[string]any{
				"api":     "openai-responses",
				"baseUrl": upstream.URL + "/v1",
				"apiKey":  "fixture-not-a-secret",
				"models":  []any{map[string]any{"id": "gpt-6.2-astra", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}},
			},
			"chat": map[string]any{
				"api":     "openai-completions",
				"baseUrl": upstream.URL + "/v1",
				"apiKey":  "fixture-not-a-secret",
				"models":  []any{map[string]any{"id": "gpt-6.2-chat", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}},
			},
		},
	})
	if err := os.WriteFile(filepath.Join(agent, "models.json"), models, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600); err != nil {
		t.Fatal(err)
	}

	// Even if parent environment had BOTSTEAM_FAST_MODE set, off runs must not inherit it.
	t.Setenv("BOTSTEAM_FAST_MODE", "priority")
	t.Setenv("BOTSTEAM_FAST_MODE_PROVIDER", "resp")
	t.Setenv("BOTSTEAM_FAST_MODE_MODEL", "gpt-6.2-astra")

	runOnce := func(provider, model string, extra map[string]string) map[string]any {
		t.Helper()
		mu.Lock()
		before := len(bodies)
		mu.Unlock()
		env := map[string]string{
			"HOME":                       home,
			"PI_OFFLINE":                 "1",
			"PI_TELEMETRY":               "0",
			"BOTSTEAM_BRIDGE_URL":        bridge.URL,
			"BOTSTEAM_RUN_TOKEN":         "fixture-run-token",
			"BOTSTEAM_CACHE_KEY":         "",
			"BOTSTEAM_MCP_CONFIG":        "",
			"BOTSTEAM_TOOL_CAPABILITIES": `["files"]`,
			"OPENAI_API_KEY":             "",
			"OPENAI_BASE_URL":            "",
		}
		for k, v := range extra {
			env[k] = v
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		client, err := piruntime.NewClient(piruntime.Config{
			PiPath: piPath, WorkDir: dir, AgentDir: agent, ExtensionPath: extension,
			SystemPrompt: "fast-mode wire fixture", ProviderID: provider, ModelID: model,
			ThinkingLevel: "off", Env: env,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		if err = client.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = client.Prompt(ctx, "hello"); err != nil {
			t.Fatal(err)
		}
		if err = client.WaitSettled(ctx); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(bodies) <= before {
			t.Fatalf("no upstream request recorded for %s/%s", provider, model)
		}
		return bodies[len(bodies)-1]
	}

	// 1. Fast mode ON on openai-responses -> service_tier == "priority".
	onBody := runOnce("resp", "gpt-6.2-astra", map[string]string{
		"BOTSTEAM_FAST_MODE":          "priority",
		"BOTSTEAM_FAST_MODE_PROVIDER": "resp",
		"BOTSTEAM_FAST_MODE_MODEL":    "gpt-6.2-astra",
	})
	if got, _ := onBody["service_tier"].(string); got != "priority" {
		t.Fatalf("expected service_tier=priority when fast mode is on, got %#v", onBody["service_tier"])
	}

	// 2. Fast mode OFF on openai-responses -> no service_tier injected (and no env leak).
	offBody := runOnce("resp", "gpt-6.2-astra", nil)
	if _, exists := offBody["service_tier"]; exists {
		t.Fatalf("expected no service_tier when fast mode is off, got %#v", offBody["service_tier"])
	}

	// 3. Even if fast env were passed for openai-completions, hook refuses non-Responses wires.
	chatBody := runOnce("chat", "gpt-6.2-chat", map[string]string{
		"BOTSTEAM_FAST_MODE":          "priority",
		"BOTSTEAM_FAST_MODE_PROVIDER": "chat",
		"BOTSTEAM_FAST_MODE_MODEL":    "gpt-6.2-chat",
	})
	if _, exists := chatBody["service_tier"]; exists {
		t.Fatalf("expected no service_tier on openai-completions, got %#v", chatBody["service_tier"])
	}
}
