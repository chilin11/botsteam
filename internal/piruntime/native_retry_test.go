package piruntime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Actual pinned Pi, local fake Anthropic upstream and fake SSH-tool bridge.
// No server, real credential, paid request, shell or production task is used.
func TestBundledPiNativeTransientRetry(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	for _, tc := range []struct {
		name, mode                string
		wantRequests, wantRetries int
		wantSuccess               bool
	}{
		{"recover after three resets", "recover", 5, 3, true},
		{"stop after ten rate limits", "exhausted", 12, 10, false},
		{"recover when gateway pool returns after old retry window", "cooldown", 0, 0, true},
		{"missing resource is not retried", "missing", 2, 0, false},
		{"authentication is not retried", "auth", 2, 0, false},
		{"insufficient quota is not retried", "quota", 2, 0, false},
		{"long credential pool cooldown fails immediately", "pool-long", 2, 0, false},
		{"short credential pool cooldown can recover", "pool-short", 3, 1, true},
		{"cancel during backoff", "cancel", 2, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel() // Independent loopback providers, private agents and temporary workspaces.
			var outageStart atomic.Int64
			var requests, toolCalls atomic.Int32
			bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer retry-fixture-token" {
					t.Error("unexpected bridge identity")
					w.WriteHeader(403)
					return
				}
				if r.URL.Path == "/ssh-tool" {
					var input struct {
						Name   string `json:"name"`
						CallID string `json:"call_id"`
					}
					if json.NewDecoder(r.Body).Decode(&input) != nil || input.Name != "bash" || input.CallID != "call_fixture_once" {
						t.Error("unexpected/replayed incomplete SSH tool")
					}
					toolCalls.Add(1)
					fmt.Fprint(w, `{"exit_code":0,"output":"fixture executed once"}`)
					return
				}
				if r.URL.Path != "/model-observation" {
					t.Errorf("unexpected bridge path %s", r.URL.Path)
				}
				fmt.Fprint(w, `{"ok":true}`)
			}))
			defer bridge.Close()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "retry-fixture-key" {
					t.Error("unexpected model endpoint/identity")
				}
				raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024*1024))
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				n := int(requests.Add(1))
				if n > 1 && !bytes.Contains(raw, []byte("fixture executed once")) {
					t.Error("successful tool result was lost on model retry")
				}
				if tc.mode == "cooldown" && n > 1 {
					outageStart.CompareAndSwap(0, time.Now().UnixMilli())
					if time.Now().UnixMilli()-outageStart.Load() < 80_000 {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(503)
						fmt.Fprint(w, `{"error":{"type":"server_error","message":"auth_unavailable: no auth available"}}`)
						return
					}
				}
				if n > 1 && tc.mode == "exhausted" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(429)
					fmt.Fprint(w, `{"type":"error","error":{"type":"rate_limit_error","message":"account temporarily rate limited"}}`)
					return
				}
				if n == 2 && (tc.mode == "pool-long" || tc.mode == "pool-short") {
					reset := "32m55s"
					if tc.mode == "pool-short" {
						reset = "1s"
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(429)
					fmt.Fprintf(w, `{"type":"error","error":{"type":"rate_limit_error","message":"All credentials for model claude-fixture are cooling down (last error: rate_limit_error: This request would exceed your account's rate limit. Please try again later.) (reset after %s)"}}`, reset)
					return
				}
				if n > 2 && bytes.Contains(raw, []byte("incomplete-generation")) {
					t.Error("incomplete failed response was reused on retry")
				}
				if n > 1 && (tc.mode == "auth" || tc.mode == "quota" || tc.mode == "missing") {
					status, kind, message := 401, "authentication_error", "invalid fixture key"
					if tc.mode == "quota" {
						status, kind, message = 429, "rate_limit_error", "insufficient_quota: available balance exhausted"
					}
					if tc.mode == "missing" {
						status, kind, message = 404, "not_found_error", "requested resource was not found"
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": message}})
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(event map[string]any) {
					b, _ := json.Marshal(event)
					fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], b)
				}
				send(map[string]any{"type": "message_start", "message": map[string]any{"id": fmt.Sprintf("msg-%d", n), "type": "message", "role": "assistant", "model": "claude-fixture", "content": []any{}, "stop_reason": nil, "usage": map[string]int{"input_tokens": 10, "output_tokens": 0}}})
				stop := "end_turn"
				switch {
				case n == 1:
					send(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "call_fixture_once", "name": "bash", "input": map[string]any{}}})
					send(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "input_json_delta", "partial_json": `{"command":"fixture-side-effect"}`}})
					send(map[string]any{"type": "content_block_stop", "index": 0})
					stop = "tool_use"
				case tc.mode != "cooldown" && tc.mode != "pool-short" && (tc.mode != "recover" || n < 5):
					send(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
					send(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": "incomplete-generation"}})
					send(map[string]any{"type": "content_block_stop", "index": 0})
					send(map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "tool_use", "id": "call_incomplete_do_not_execute", "name": "bash", "input": map[string]any{}}})
					send(map[string]any{"type": "error", "error": map[string]string{"type": "api_error", "message": "read tcp 172.20.0.2:60000->192.0.2.10:443: read: connection reset by peer"}})
					return
				default:
					send(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]string{"type": "text", "text": ""}})
					send(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "text_delta", "text": "recovered fixture answer"}})
					send(map[string]any{"type": "content_block_stop", "index": 0})
				}
				send(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 8}})
				send(map[string]any{"type": "message_stop"})
			}))
			defer upstream.Close()
			dir := t.TempDir()
			agent := filepath.Join(dir, "agent")
			if err := os.Mkdir(agent, 0700); err != nil {
				t.Fatal(err)
			}
			models, _ := json.Marshal(map[string]any{"providers": map[string]any{"retry-fixture": map[string]any{"api": "anthropic-messages", "baseUrl": upstream.URL, "apiKey": "retry-fixture-key", "models": []any{map[string]any{"id": "claude-fixture", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 1024}}}}})
			if err := os.WriteFile(filepath.Join(agent, "models.json"), models, 0600); err != nil {
				t.Fatal(err)
			}
			settings := `{"cacheWarming":"off","enableInstallTelemetry":false,"retry":{"enabled":false,"maxRetries":999}}`
			if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(settings), 0600); err != nil {
				t.Fatal(err)
			}
			client, err := piruntime.NewClient(piruntime.Config{PiPath: pi, WorkDir: dir, AgentDir: agent, ExtensionPath: extension, ProviderID: "retry-fixture", ModelID: "claude-fixture", ThinkingLevel: "off", TransientRetry: true, Env: map[string]string{"HOME": dir, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": bridge.URL, "BOTSTEAM_RUN_TOKEN": "retry-fixture-token", "BOTSTEAM_SSH_TOOLS": `["bash"]`, "BOTSTEAM_TOOL_CAPABILITIES": `["shell"]`, "BOTSTEAM_CACHE_KEY": "", "BOTSTEAM_MCP_CONFIG": "", "ANTHROPIC_API_KEY": "", "ANTHROPIC_BASE_URL": "", "CLAUDE_CODE_USE_BEDROCK": "", "CLAUDE_CODE_USE_VERTEX": ""}})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			defer cancel()
			if err = client.Start(ctx); err != nil {
				t.Fatal(err)
			}
			events := make(chan piruntime.EventRecord, 256)
			client.SubscribeEvents(events)
			defer client.UnsubscribeEvents(events)
			if _, err = client.Prompt(ctx, "Execute the fixture tool once, then answer."); err != nil {
				t.Fatal(err)
			}
			settled := make(chan error, 1)
			go func() { settled <- client.WaitSettled(ctx) }()
			retries, runCap := 0, 0
		wait:
			for {
				select {
				case e := <-events:
					if e.Type != "auto_retry_start" {
						continue
					}
					retries++
					var retry struct {
						Attempt int `json:"attempt"`
						Max     int `json:"maxAttempts"`
						Delay   int `json:"delayMs"`
					}
					if json.Unmarshal(e.Raw, &retry) != nil || retry.Attempt != retries || retry.Max != 10 {
						t.Fatalf("unexpected retry identity %s", e.Raw)
					}
					wantDelay := 2000 << (retries - 1)
					if retries >= 5 {
						if retries == 5 {
							runCap = retry.Delay
						}
						wantDelay = runCap
					}
					if retry.Delay != wantDelay || (retries >= 5 && (runCap < 20_000 || runCap > 24_000)) {
						t.Fatalf("unexpected native retry %s", e.Raw)
					}
					if tc.mode == "cancel" {
						if err = client.Abort(ctx); err != nil {
							t.Fatal(err)
						}
					}
				case err = <-settled:
					if err != nil {
						t.Fatal(err)
					}
					break wait
				case <-ctx.Done():
					t.Fatal("native retry did not settle")
				}
			}
			text, finalErr := client.FinalResult(ctx)
			if tc.wantSuccess && (finalErr != nil || text != "recovered fixture answer") {
				t.Fatalf("result=%q err=%v", text, finalErr)
			}
			if !tc.wantSuccess && (finalErr == nil || text != "") {
				t.Fatalf("failure became success: %q %v", text, finalErr)
			}
			if tc.mode == "exhausted" && !strings.Contains(finalErr.Error(), "rate limit (HTTP 429)") {
				t.Fatalf("lost rate limit cause: %v", finalErr)
			}
			if tc.mode == "pool-long" && !strings.Contains(finalErr.Error(), "cooling down beyond the retry window") {
				t.Fatalf("lost credential pool cooldown cause: %v", finalErr)
			}
			if tc.mode == "quota" && !strings.Contains(finalErr.Error(), "quota or billing limit") {
				t.Fatalf("lost quota cause: %v", finalErr)
			}
			if tc.mode == "cooldown" {
				if retries < 1 || retries > 10 {
					t.Fatalf("unexpected cooldown retry count: %d", retries)
				}
				tc.wantRetries, tc.wantRequests = retries, 2+retries // One tool response, one failed generation, then native retries.
			}
			if got := int(requests.Load()); got != tc.wantRequests || retries != tc.wantRetries || toolCalls.Load() != 1 {
				t.Fatalf("requests=%d retries=%d tools=%d; want %d/%d/1", got, retries, toolCalls.Load(), tc.wantRequests, tc.wantRetries)
			}
			if raw, err := os.ReadFile(filepath.Join(agent, "settings.json")); err != nil || string(raw) != settings {
				t.Fatal("global/source settings changed")
			}
			t.Logf("model requests=%d, native retries=%d, SSH bridge tool calls=%d, recovered=%t", requests.Load(), retries, toolCalls.Load(), tc.wantSuccess)
		})
	}
}
