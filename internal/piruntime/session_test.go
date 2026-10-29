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

// A persisted session resumed by a NEW Pi process must replay the earlier turns
// to the model (same history prefix => prompt-cache reuse, no re-exploration).
func TestPiSessionResumesAcrossProcesses(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	var mu sync.Mutex
	var bodies []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body["messages"])
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []map[string]any{{"role": "assistant", "content": fmt.Sprintf("reply-%d", n)}, {}} {
			reason := any(nil)
			if len(chunk) == 0 {
				reason = "stop"
			}
			b, _ := json.Marshal(map[string]any{"id": "s", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": chunk, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer model.Close()
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	os.MkdirAll(agent, 0o700)
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"p": map[string]any{"api": "openai-completions", "baseUrl": model.URL + "/v1", "apiKey": "test", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}})
	os.WriteFile(filepath.Join(agent, "models.json"), models, 0o600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600)
	sessions := filepath.Join(dir, "sessions", "task-1")
	run := func(prompt string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		c, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: dir, AgentDir: agent, SystemPrompt: "fixed system", ProviderID: "p", ModelID: "m", ThinkingLevel: "off", SessionDir: sessions, SessionID: "bt-task-1", Env: map[string]string{"PI_OFFLINE": "1", "PI_TELEMETRY": "0"}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err = c.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if d, err := c.Prompt(ctx, prompt); err != nil || d != "accepted" {
			t.Fatalf("prompt %s %v", d, err)
		}
		if err = c.WaitSettled(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run("first question")
	run("second question")
	if len(bodies) != 2 {
		t.Fatalf("model calls = %d", len(bodies))
	}
	second := bodies[1]
	if !strings.Contains(second, "first question") || !strings.Contains(second, "reply-1") || !strings.Contains(second, "second question") {
		t.Fatalf("resumed process did not replay history: %s", second)
	}
	if i, j := strings.Index(second, "first question"), strings.Index(second, "second question"); i > j {
		t.Fatal("history order changed")
	}
	if entries, _ := os.ReadDir(sessions); len(entries) != 1 {
		t.Fatalf("expected one session file, got %d", len(entries))
	}
	if _, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, AgentDir: agent, SessionDir: sessions, SessionID: "../escape"}); err == nil {
		c, _ := piruntime.NewClient(piruntime.Config{PiPath: piPath, AgentDir: agent, SessionDir: sessions, SessionID: "../escape"})
		if err := c.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "invalid Pi session id") {
			t.Fatalf("unsafe session id accepted: %v", err)
		}
		c.Close()
	}
}

// The user's provider uses the OpenAI Responses API, where Pi always sends its
// per-session id as prompt_cache_key. Our extension must replace it with the
// stable member key supplied by Go (and leave it alone when none is supplied).
func TestExtensionStableCacheKeyOnResponsesAPI(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	keys := make(chan string, 4)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		key, _ := body["prompt_cache_key"].(string)
		keys <- key
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []map[string]any{
			{"type": "response.created", "response": map[string]any{"id": "r1", "status": "in_progress", "output": []any{}}},
			{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "message", "id": "m1", "role": "assistant", "status": "in_progress", "content": []any{}}},
			{"type": "response.content_part.added", "output_index": 0, "item_id": "m1", "content_index": 0, "part": map[string]any{"type": "output_text", "text": ""}},
			{"type": "response.output_text.delta", "output_index": 0, "item_id": "m1", "content_index": 0, "delta": "ok"},
			{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{"type": "message", "id": "m1", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "ok"}}}},
			{"type": "response.completed", "response": map[string]any{"id": "r1", "status": "completed", "usage": map[string]any{"input_tokens": 10, "output_tokens": 1, "total_tokens": 11, "input_tokens_details": map[string]any{"cached_tokens": 0}}}},
		} {
			b, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev["type"], b)
		}
	}))
	defer model.Close()
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	os.MkdirAll(agent, 0o700)
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"cpa": map[string]any{"api": "openai-responses", "baseUrl": model.URL + "/v1", "apiKey": "test", "models": []any{map[string]any{"id": "gpt", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}})
	os.WriteFile(filepath.Join(agent, "models.json"), models, 0o600)
	os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0o600)
	run := func(cacheKey string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		env := map[string]string{"PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": "http://127.0.0.1:9/api/runtime", "BOTSTEAM_RUN_TOKEN": "unused"}
		if cacheKey != "" {
			env["BOTSTEAM_CACHE_KEY"] = cacheKey
		}
		c, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: dir, AgentDir: agent, SystemPrompt: "fixed", ExtensionPath: extension, ProviderID: "cpa", ModelID: "gpt", ThinkingLevel: "off", Env: env})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err = c.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = c.Prompt(ctx, "hi"); err != nil {
			t.Fatal(err)
		}
		select {
		case key := <-keys:
			_ = c.WaitSettled(ctx)
			return key
		case <-ctx.Done():
			t.Fatal("no model request")
		}
		return ""
	}
	if got := run("bt-stable-member-key"); got != "bt-stable-member-key" {
		t.Fatalf("Responses prompt_cache_key = %q, want the stable BotsTeam key", got)
	}
	if a, b := run(""), run(""); a == "" || a == b || strings.HasPrefix(a, "bt-") {
		t.Fatalf("without a supplied key Pi keeps its own per-session key: %q %q", a, b)
	}
}
