package piruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Inspect the REAL bundled Pi's request schemas, not a JS mock of the SDK.
func TestBundledPiRoleCapabilitiesFilterNativeAndExtensionToolSchemas(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled platform Pi unavailable")
	}
	for _, tc := range []struct {
		name, caps                                string
		files, shell, browser, computer, planning bool
	}{
		{"legacy", "null", true, true, true, runtime.GOOS == "darwin", true},
		{"none", "[]", false, false, false, false, false},
		{"files", `["files"]`, true, false, false, false, false},
		{"browser", `["browser"]`, false, false, true, false, false},
		{"member", `["files"]`, true, false, false, false, false},
		{"deferred", `["browser"]`, false, false, true, false, false},
		{"disabled", `[]`, false, false, false, false, false},
		{"read-only", `["browser"]`, false, false, true, false, false},
		{"review", "null", false, false, false, false, false},
		{"ssh", `["browser"]`, false, false, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan map[string]bool, 4)
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Tools []struct{ Function struct{ Name string } }
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, "invalid fixture request", 400)
					return
				}
				names := map[string]bool{}
				for _, tool := range body.Tools {
					names[tool.Function.Name] = true
				}
				received <- names
				w.Header().Set("Content-Type", "text/event-stream")
				for _, delta := range []map[string]any{{"role": "assistant", "content": "fixture complete"}, {}} {
					reason := any(nil)
					if len(delta) == 0 {
						reason = "stop"
					}
					raw, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
					fmt.Fprintf(w, "data: %s\n\n", raw)
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer model.Close()
			dir := t.TempDir()
			agent := filepath.Join(dir, "agent")
			if err := os.MkdirAll(agent, 0700); err != nil {
				t.Fatal(err)
			}
			models, _ := json.Marshal(map[string]any{"providers": map[string]any{"p": map[string]any{"api": "openai-completions", "baseUrl": model.URL + "/v1", "apiKey": "fixture", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 1024}}}}})
			if err := os.WriteFile(filepath.Join(agent, "models.json"), models, 0600); err != nil {
				t.Fatal(err)
			}
			toolset := "leader"
			if tc.name == "member" {
				toolset = "member"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			env := map[string]string{"PI_OFFLINE": "1", "BOTSTEAM_BRIDGE_URL": "http://127.0.0.1:1/api/runtime", "BOTSTEAM_RUN_TOKEN": "fixture", "BOTSTEAM_TOOLSET": toolset, "BOTSTEAM_TOOL_CAPABILITIES": tc.caps, "BOTSTEAM_CODE_QUERY": "1"}
			switch tc.name {
			case "deferred", "disabled", "read-only", "review", "ssh":
				env["BOTSTEAM_DEFER_TOOLS"] = "1"
			}
			if tc.name == "read-only" {
				env["BOTSTEAM_READ_ONLY"] = "1"
			}
			if tc.name == "review" {
				env["BOTSTEAM_REVIEW_ONLY"] = "1"
			}
			if tc.name == "ssh" {
				env["BOTSTEAM_SSH_TOOLS"] = `["Browser","BrowserPreview","web_search","web_fetch"]`
			}
			client, err := piruntime.NewClient(piruntime.Config{PiPath: pi, WorkDir: dir, AgentDir: agent, SystemPrompt: "fixed local fixture", ExtensionPath: extension, ProviderID: "p", ModelID: "m", ThinkingLevel: "off", Env: env})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err = client.Start(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err = client.Prompt(ctx, "Answer without tools."); err != nil {
				t.Fatal(err)
			}
			if err = client.WaitSettled(ctx); err != nil {
				t.Fatal(err)
			}
			var names map[string]bool
			select {
			case names = <-received:
			case <-ctx.Done():
				t.Fatal("no model request observed")
			}
			if env["BOTSTEAM_DEFER_TOOLS"] == "1" {
				for name, want := range map[string]bool{"Browser": tc.browser, "BrowserPreview": tc.browser && tc.name != "ssh", "web_search": tc.name != "review", "web_fetch": tc.name != "review", "GenerateImages": tc.name == "read-only", "tool_search": tc.name == "deferred" || tc.name == "disabled"} {
					if names[name] != want {
						t.Errorf("first request tool %s available=%t, want %t: %v", name, names[name], want, names)
					}
				}
				return
			}
			if names["code_query"] != tc.files {
				t.Errorf("code_query available=%t, want %t", names["code_query"], tc.files)
			}
			for name, want := range map[string]bool{"read": tc.files, "edit": tc.files, "write": tc.files, "grep": tc.files, "find": tc.files, "ls": tc.files, "bash": tc.shell, "Browser": tc.browser, "BrowserPreview": tc.browser, "web_search": true, "web_fetch": true, "computer_screenshot": tc.computer, "computer_action": tc.computer, "delegate_tasks": tc.planning, "team_list": tc.planning, "task_result": true, "memory_search": true, "skill_read": true, "todo_write": true} {
				if names[name] != want {
					t.Errorf("tool %s available=%t, want %t", name, names[name], want)
				}
			}
		})
	}
}
