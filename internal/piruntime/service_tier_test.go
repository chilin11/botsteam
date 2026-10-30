package piruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

func TestServiceTierCapabilityUsesGPTLeafAndProtocol(t *testing.T) {
	for _, tc := range []struct {
		id, api, meta, state string
		supported            bool
	}{
		{"gpt-5.4", "openai-responses", ``, "available", true},
		{"cpa/gpt-6.1-terra", "openai-responses", ``, "available", true},
		{"azure/openai/gpt-4o", "openai-completions", ``, "available", true},
		{"GPT-custom", "openai-responses", ``, "available", true},
		{"gpt-", "openai-responses", ``, "unsupported", false},
		{"gpt-4o/claude-sonnet", "openai-responses", ``, "unsupported", false},
		{"cpa/gpt-4o spaced", "openai-responses", ``, "unsupported", false},
		{"gpt-4o", "openai-codex-responses", ``, "unsupported", false},
		{"not-gpt-5.4", "openai-responses", `,"botsteam":{"serviceTier":{"mode":"fast","verification":"user-tested"}}`, "unsupported", false},
		{"gpt-5.4", "anthropic-messages", `,"botsteam":{"serviceTier":{"mode":"fast","verification":"user-tested"}}`, "unsupported", false},
		{"gpt-5.4", "openai-responses", `,"botsteam":{"serviceTier":{"mode":"fast"}}`, "available", true},
		{"gpt-5.4", "openai-responses", `,"botsteam":{"serviceTier":{"mode":"priority"}}`, "available", true},
		{"gpt-5.4", "openai-responses", `,"api":"anthropic-messages"`, "unsupported", false},
		{"gpt-5.4", "openai-responses", `,"botsteam":{"serviceTier":{"mode":"standard"}}`, "standard-only", false},
		{"gpt-5.4", "openai-completions", `,"botsteam":{"serviceTier":{"mode":"priority","verification":"user-tested"}}`, "user-tested", true},
	} {
		var model piruntime.ModelSpec
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"id":%q%s}`, tc.id, tc.meta)), &model); err != nil {
			t.Fatal(err)
		}
		cap := model.ServiceTierCapability(tc.api)
		if cap.State != tc.state || cap.Supported != tc.supported {
			t.Fatalf("%+v: %+v", tc, cap)
		}
	}
}

func TestServiceTierManualIDsRequireConfiguredTransport(t *testing.T) {
	dir := t.TempDir()
	models := `{"providers":{"p":{"api":"openai-responses","baseUrl":"http://127.0.0.1:9/v1","models":[]},"a":{"api":"anthropic-messages","models":[]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"p", "a", "missing"} {
		for _, preference := range []string{"fast", "default", "auto"} {
			s, err := piruntime.ResolveServiceTier(dir, provider, "cpa/gpt-custom", preference)
			wantErr := provider != "p" && preference != "auto"
			if (err != nil) != wantErr {
				t.Fatalf("%s %s: %+v %v", provider, preference, s, err)
			}
			if err == nil && provider == "p" {
				want := preference
				if preference == "auto" {
					want = ""
				}
				if s.Wire != want {
					t.Fatalf("%s: wire=%q want %q", preference, s.Wire, want)
				}
			}
		}
	}
}

// Runs only against loopback fixtures with a disposable HOME/agent directory.
// Verifies the ACTUAL bundled executable's request/stream hooks, not candidate source.
func TestServiceTierBundledPiLoopback(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	for _, tc := range []struct{ api, wire, actual, phase string }{
		{"openai-completions", "fast", "fast", "confirmed"},
		{"openai-completions", "priority", "default", "fallback"},
		{"openai-completions", "default", "", "unknown"},
		{"openai-completions", "", "", ""},
		{"openai-responses", "fast", "priority", "confirmed"},
		{"openai-completions", "fast", "http-error", "unknown"},
	} {
		t.Run(tc.api+"/"+tc.wire+"/"+tc.phase, func(t *testing.T) {
			requests := make(chan map[string]any, 16)
			observed := make(chan piruntime.ServiceTierObservation, 4)
			bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/service-tier" || r.Header.Get("Authorization") != "Bearer local-fixture" {
					http.Error(w, "bad identity/path", 403)
					return
				}
				var o piruntime.ServiceTierObservation
				if json.NewDecoder(r.Body).Decode(&o) != nil {
					http.Error(w, "bad observation", 400)
					return
				}
				observed <- o
				fmt.Fprint(w, `{"ok":true}`)
			}))
			defer bridge.Close()
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					http.Error(w, "bad fixture request", 400)
					return
				}
				requests <- body
				if tc.actual == "http-error" {
					http.Error(w, "fixture unavailable", 503)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.api == "openai-completions" {
					chunk := map[string]any{"id": "local", "object": "chat.completion.chunk", "created": 1, "model": "gpt-5.4", "choices": []any{map[string]any{"index": 0, "delta": map[string]string{"role": "assistant", "content": "local fixture"}, "finish_reason": nil}}}
					if tc.actual != "" {
						chunk["service_tier"] = tc.actual
					}
					b, _ := json.Marshal(chunk)
					fmt.Fprintf(w, "data: %s\n\n", b)
					fmt.Fprint(w, "data: {\"id\":\"local\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"gpt-5.4\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				} else {
					response := map[string]any{"id": "resp_local", "object": "response", "status": "completed", "model": "gpt-5.4", "output": []any{map[string]any{"type": "message", "id": "msg_local", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": "local fixture", "annotations": []any{}}}}}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}
					if tc.actual != "" {
						response["service_tier"] = tc.actual
					}
					for _, e := range []map[string]any{
						{"type": "response.created", "response": map[string]any{"id": "resp_local", "status": "in_progress", "output": []any{}}},
						{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "message", "id": "msg_local", "role": "assistant", "content": []any{}}},
						{"type": "response.content_part.added", "item_id": "msg_local", "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}}},
						{"type": "response.output_text.delta", "item_id": "msg_local", "output_index": 0, "content_index": 0, "delta": "local fixture"},
						{"type": "response.completed", "response": response},
					} {
						b, _ := json.Marshal(e)
						fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], b)
					}
				}
			}))
			defer model.Close()
			dir := t.TempDir()
			agent := filepath.Join(dir, "agent")
			os.MkdirAll(agent, 0700)
			b, _ := json.Marshal(map[string]any{"providers": map[string]any{"p": map[string]any{"api": tc.api, "baseUrl": model.URL + "/v1", "apiKey": "local-fixture", "models": []any{map[string]any{"id": "gpt-5.4", "reasoning": false, "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 1024}}}}})
			if err := os.WriteFile(filepath.Join(agent, "models.json"), b, 0600); err != nil {
				t.Fatal(err)
			}
			env := map[string]string{"HOME": dir, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": bridge.URL, "BOTSTEAM_RUN_TOKEN": "local-fixture", "BOTSTEAM_SERVICE_TIER": tc.wire, "BOTSTEAM_SERVICE_TIER_PROVIDER": "p", "BOTSTEAM_SERVICE_TIER_MODEL": "gpt-5.4", "BOTSTEAM_CACHE_KEY": "stable-fixture-cache", "BOTSTEAM_TOOL_CAPABILITIES": "[]"}
			client, err := piruntime.NewClient(piruntime.Config{PiPath: pi, WorkDir: dir, AgentDir: agent, ExtensionPath: extension, SystemPrompt: "fixed local system", ProviderID: "p", ModelID: "gpt-5.4", ThinkingLevel: "off", Env: env})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err = client.Start(ctx); err != nil {
				t.Fatal(err)
			}
			if tc.wire == "fast" || tc.wire == "priority" {
				if err = client.ConfigureServiceTierRetry(ctx, piruntime.ServiceTierSnapshot{Preference: "fast"}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = client.Prompt(ctx, "Return local fixture without tools."); err != nil {
				t.Fatal(err)
			}
			if err = client.WaitSettled(ctx); err != nil && tc.actual != "http-error" {
				t.Fatal(err)
			}
			select {
			case body := <-requests:
				tier, present := body["service_tier"]
				if tc.wire == "" {
					if present {
						t.Fatalf("auto injected tier: %v", tier)
					}
				} else if tier != tc.wire {
					t.Fatalf("request tier=%v, want %s", tier, tc.wire)
				}
				if tc.api == "openai-responses" && body["prompt_cache_key"] != "stable-fixture-cache" {
					t.Fatalf("cache key lost: %v", body["prompt_cache_key"])
				}
				if body["model"] != "gpt-5.4" {
					t.Fatal("model changed")
				}
			case <-ctx.Done():
				t.Fatal("no local request; bundled hook failed")
			}
			if len(requests) != 0 {
				t.Fatal("automatic paid retry observed")
			}
			if tc.wire != "" {
				for _, phase := range []string{"requested", tc.phase} {
					select {
					case o := <-observed:
						if o.Phase != phase || o.Requested != tc.wire || o.Call != 1 {
							t.Fatalf("observation=%+v, want %s", o, phase)
						}
					case <-ctx.Done():
						t.Fatal("missing actual bundled stream observation: " + phase)
					}
				}
			} else if len(observed) != 0 {
				t.Fatal("legacy auto emitted paid routing observations")
			}
		})
	}
}
