package piruntime_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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

// Real bundled Pi + an isolated HOME/agent/session + loopback-only fake upstream.
// No credentials, real provider, tool execution, cache override or warm-up call.
func TestPiAnthropicModelObservationNativeCacheAndResumeWire(t *testing.T) {
	piPath, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	if _, err := os.Stat(piPath); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	var mu sync.Mutex
	var bodies, observations []map[string]any
	var wireValues []map[string]json.RawMessage
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("x-api-key") != "wire-fixture-not-a-credential" {
			t.Error("fixture provider key not used")
		}
		var body map[string]any
		var values map[string]json.RawMessage
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2*1024*1024))
		if err != nil || json.Unmarshal(raw, &body) != nil || json.Unmarshal(raw, &values) != nil {
			t.Error("invalid provider body")
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		bodies = append(bodies, body)
		wireValues = append(wireValues, values)
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []map[string]any{
			{"type": "message_start", "message": map[string]any{"id": fmt.Sprintf("msg-%d", n), "type": "message", "role": "assistant", "model": "claude-fixture", "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 8, "output_tokens": 0, "cache_read_input_tokens": 20, "cache_creation_input_tokens": 5}}},
			{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}},
			{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": fmt.Sprintf("wire-reply-%d", n)}},
			{"type": "content_block_stop", "index": 0},
			{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 3}},
			{"type": "message_stop"},
		} {
			raw, _ := json.Marshal(event)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		}
	}))
	defer upstream.Close()
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/model-observation" || r.Header.Get("Authorization") != "Bearer fixture-run-token" {
			t.Error("unexpected diagnostic bridge route/identity")
			w.WriteHeader(403)
			return
		}
		var body map[string]any
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body) != nil {
			t.Error("invalid observation")
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		observations = append(observations, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer bridge.Close()
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	home := filepath.Join(dir, "home")
	for _, path := range []string{agent, home} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"wire": map[string]any{"api": "anthropic-messages", "baseUrl": upstream.URL, "apiKey": "wire-fixture-not-a-credential", "models": []any{map[string]any{"id": "claude-fixture", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}})
	if err := os.WriteFile(filepath.Join(agent, "models.json"), models, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(dir, "sessions")
	for _, prompt := range []string{"wire-first-secret-question", "wire-second-secret-question"} {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		client, err := piruntime.NewClient(piruntime.Config{PiPath: piPath, WorkDir: dir, AgentDir: agent, ExtensionPath: extension, SystemPrompt: "wire-fixed-secret-system", ProviderID: "wire", ModelID: "claude-fixture", ThinkingLevel: "off", SessionDir: sessions, SessionID: "wire-cache-session", Env: map[string]string{"HOME": home, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": bridge.URL, "BOTSTEAM_RUN_TOKEN": "fixture-run-token", "BOTSTEAM_SERVICE_TIER": "", "BOTSTEAM_CACHE_KEY": "", "BOTSTEAM_MCP_CONFIG": "", "BOTSTEAM_TOOL_CAPABILITIES": "[\"files\"]", "ANTHROPIC_API_KEY": "", "ANTHROPIC_BASE_URL": "", "CLAUDE_CODE_USE_BEDROCK": "", "CLAUDE_CODE_USE_VERTEX": ""}})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if err = client.Start(ctx); err != nil {
			client.Close()
			cancel()
			t.Fatal(err)
		}
		if _, err = client.Prompt(ctx, prompt); err == nil {
			err = client.WaitSettled(ctx)
		}
		client.Close()
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || len(observations) != 2 {
		t.Fatalf("wire calls=%d observations=%d (no warmup allowed)", len(bodies), len(observations))
	}
	// Compare native cache-control metadata with the read-only observations.
	for i, body := range bodies {
		system := body["system"].([]any)
		tools := body["tools"].([]any)
		countControls := func(items []any) int {
			n := 0
			for _, item := range items {
				if block, ok := item.(map[string]any); ok && block["cache_control"] != nil {
					n++
				}
			}
			return n
		}
		systemPoints, toolPoints := countControls(system), countControls(tools)
		if systemPoints == 0 || toolPoints == 0 {
			t.Fatal("native system/tools cache_control absent")
		}
		for _, block := range system {
			if control, ok := block.(map[string]any)["cache_control"].(map[string]any); ok {
				if control["type"] != "ephemeral" || control["ttl"] != nil && control["ttl"] != "5m" {
					t.Fatalf("native cache policy changed: %v", control)
				}
			}
		}
		points := systemPoints + toolPoints
		for _, raw := range body["messages"].([]any) {
			m := raw.(map[string]any)
			if content, ok := m["content"].([]any); ok {
				points += countControls(content)
			}
		}
		o := observations[i]
		for _, key := range []string{"system", "tools"} {
			sum := sha256.Sum256(wireValues[i][key])
			if o[key+"_sha256"] != hex.EncodeToString(sum[:]) || o[key+"_bytes"] != float64(len(wireValues[i][key])) {
				t.Fatalf("%s observation is not the actual wire payload", key)
			}
		}
		if o["protocol"] != "anthropic-messages" || o["requested_cache_policy"] != "ephemeral_5m" || o["breakpoint_count"] != float64(points) || o["settled"] != true || o["gap_ms"] != nil || o["call"] != float64(1) {
			t.Fatalf("native metadata mismatch: %v", o)
		}
		tokens := o["tokens"].(map[string]any)
		if tokens["cacheRead"] != float64(20) || tokens["cacheWrite"] != float64(5) || tokens["input"] != float64(8) {
			t.Fatalf("native usage mismatch: %v", tokens)
		}
		raw, _ := json.Marshal(o)
		if bytes.Contains(raw, []byte("secret")) || bytes.Contains(raw, []byte("fixture-run-token")) || bytes.Contains(raw, []byte(upstream.URL)) {
			t.Fatal("diagnostic leaked request content/identity")
		}
		t.Logf("call %d: native system breakpoints=%d tools breakpoints=%d total=%d", i+1, systemPoints, toolPoints, points)
	}
	for _, key := range []string{"system", "tools"} {
		a, _ := json.Marshal(bodies[0][key])
		b, _ := json.Marshal(bodies[1][key])
		if !bytes.Equal(a, b) {
			t.Fatalf("%s changed across resume", key)
		}
		if observations[0][key+"_sha256"] != observations[1][key+"_sha256"] {
			t.Fatalf("%s hash changed across resume", key)
		}
	}
	second, _ := json.Marshal(bodies[1]["messages"])
	previousIndex := -1
	for _, prefix := range []string{"wire-first-secret-question", "wire-reply-1", "wire-second-secret-question"} {
		index := strings.Index(string(second), prefix)
		if index <= previousIndex {
			t.Fatalf("resume prefix missing or reordered: %s", prefix)
		}
		previousIndex = index
	}
	// Exact wire hashes, native cache breakpoints and history prefix all matched.
}
