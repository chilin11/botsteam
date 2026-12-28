package acp

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// TestFakeAgent is not a test: it is the fake `antigravity acp` process.
func TestFakeAgent(t *testing.T) {
	if os.Getenv("ACPTEST_FAKE_AGENT") != "1" {
		t.Skip("helper process")
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 16<<20)
	var mu sync.Mutex
	write := func(v any) {
		raw, _ := json.Marshal(v)
		mu.Lock()
		os.Stdout.Write(append(raw, '\n'))
		mu.Unlock()
	}
	update := func(u map[string]any) {
		write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "sess-1", "update": u}})
	}
	pending := map[string]chan json.RawMessage{}
	var initParams json.RawMessage
	resumeFault := os.Getenv("ACPTEST_RESUME_FAULT")
	var resumed bool
	var openSteer json.RawMessage // ACPTEST_STEER: the prompt a steer will take over
	for in.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		json.Unmarshal(in.Bytes(), &m)
		reply := func(result any) { write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result}) }
		if m.Method == "" {
			mu.Lock()
			ch := pending[string(m.ID)]
			mu.Unlock()
			if ch != nil {
				ch <- m.Result
			}
			continue
		}
		if target := os.Getenv("ACPTEST_SUSPEND_AT"); target != "" {
			f, err := os.OpenFile(os.Getenv("ACPTEST_FAKE_LOG")+".methods", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(f, m.Method)
			f.Close()
			if m.Method == target {
				// Auth-looking envelope; only the nested upstream reason identifies suspension.
				write(wireMessage{ID: m.ID, JSONRPC: "2.0", Error: &RPCError{Code: -32000, Message: "authentication failed", Data: json.RawMessage(`{"error":{"details":[{"reason":"TOS_VIOLATION"}]}}`)}})
				continue
			}
		}
		switch m.Method {
		case "initialize":
			initParams = m.Params
			version := "1.5.18"
			if mode := os.Getenv("ACPTEST_QUOTA_MODE"); mode != "" && mode != "old" {
				version = "1.6.3"
			}
			reply(map[string]any{"protocolVersion": 1, "agentInfo": map[string]string{"name": "Antigravity ACP Server", "version": version},
				"agentCapabilities": map[string]any{"sessionCapabilities": map[string]any{"resume": map[string]any{}, "close": map[string]any{}},
					"_meta": map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]bool{"append": os.Getenv("ACPTEST_NO_APPEND") != "1"}}}}})
		case "session/new", "session/resume":
			if os.Getenv("ACPTEST_CREDIT_ERROR") == "1" {
				write(wireMessage{ID: m.ID, JSONRPC: "2.0", Error: &RPCError{Code: -32000, Message: "Your AI credits balance is too low to continue. Resets in 1m. Bearer PRIVATEFIXTURE"}})
				continue
			}
			if os.Getenv("ACPTEST_FILE_ONLY_MCP") == "1" {
				if err := checkFixtureSSHTools(m.Params); err != nil {
					write(wireMessage{ID: m.ID, JSONRPC: "2.0", Error: &RPCError{Code: -32603, Message: err.Error()}})
					continue
				}
			}
			// Record what BotsTeam sent so the test can check identity and prompt.
			os.WriteFile(os.Getenv("ACPTEST_FAKE_LOG")+"."+strings.ReplaceAll(m.Method, "/", "_"), append(append(initParams, '\n'), m.Params...), 0o600)
			if m.Method == "session/resume" {
				resumed = true
				switch resumeFault {
				case "timeout":
					continue
				case "catalog":
					reply(map[string]any{"models": map[string]any{"currentModelId": "gemini-a"}})
					continue
				case "auth":
					write(wireMessage{ID: m.ID, JSONRPC: "2.0", Error: &RPCError{Code: -32000, Message: "authentication failed"}})
					continue
				}
			} else if resumeFault == "new-timeout" {
				continue
			} else if resumed && resumeFault != "" {
				t.Fatal("new session on broken resume process")
			}
			if mode := os.Getenv("ACPTEST_QUOTA_MODE"); mode != "" {
				update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]string{{"name": "usage"}}})
				if mode == "withdrawn" {
					update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}})
				}
			}
			if mode := os.Getenv("ACPTEST_MODEL_OPTION"); mode != "" {
				current := "gemini-b"
				if mode == "stale" {
					current = "gemini-a"
				}
				reply(map[string]any{"sessionId": "sess-1", "configOptions": []any{map[string]any{"id": "model", "type": "select", "currentValue": current, "options": []any{map[string]string{"value": current}}}}})
				continue
			}
			reply(map[string]any{"sessionId": "sess-1", "models": map[string]any{"currentModelId": "gemini-a",
				"availableModels": []map[string]string{{"modelId": "gemini-a", "name": "Gemini A"}, {"modelId": "gemini-b", "name": "Gemini B"}}},
				"modes": map[string]any{"currentModeId": "default", "availableModes": []map[string]string{{"id": "default"}}}})
			if os.Getenv("ACPTEST_NATIVE_BROWSER") == "1" {
				update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]string{{"name": "browser", "description": "Native browser subagent"}}})
			}
		case "session/set_config_option":
			var args struct{ ConfigID, Value string }
			if json.Unmarshal(m.Params, &args) != nil || args.ConfigID != "model" || args.Value != "gemini-b" {
				t.Fatal("wrong model selection")
			}
			if os.Getenv("ACPTEST_MODEL_OPTION") == "mismatch" {
				args.Value = "gemini-a"
			}
			reply(map[string]any{"configOptions": []any{map[string]string{"id": "model", "type": "select", "currentValue": args.Value}}})
		case "session/set_mode", "session/set_model", "session/close":
			if m.Method == "session/set_model" && (resumeFault == "always-reject" || resumed && resumeFault == "reject") {
				write(wireMessage{ID: m.ID, JSONRPC: "2.0", Error: &RPCError{Code: -32603, Message: "sensitive provider detail"}})
				continue
			}
			if m.Method == "session/close" {
				os.WriteFile(os.Getenv("ACPTEST_FAKE_LOG")+".session_close", m.Params, 0o600)
				if os.Getenv("ACPTEST_HANG_EXIT") == "1" {
					continue // a wedged agy: BotsTeam waits out its close timeout
				}
			}
			reply(map[string]any{})
		case "session/prompt":
			var p struct {
				Prompt []struct{ Text string } `json:"prompt"`
			}
			json.Unmarshal(m.Params, &p)
			text := p.Prompt[0].Text
			id := m.ID
			if trace := os.Getenv("ACPTEST_PROMPT_TRACE"); trace != "" {
				f, err := os.OpenFile(trace, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				fmt.Fprintln(f, string(m.Params))
				f.Close()
			}
			if mode := os.Getenv("ACPTEST_QUOTA_MODE"); mode != "" {
				if text != "/usage" || len(p.Prompt) != 1 {
					t.Fatal("unexpected prompt on quota session")
				}
				for _, part := range []string{"### Session\n- Context: 91%\n### Qu", "ota\n- **Gemini Models**\n  - Weekly Limit Remaining: 12.5%\n  - Five Hour Limit Remaining: 67% (resets 2027-02-01 12:00 UTC)\n"} {
					update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": part}})
				}
				stop := "end_turn"
				if mode == "cancel" {
					stop = "cancelled"
				}
				reply(map[string]string{"stopReason": stop})
				continue
			}
			if text == "ACP_TEST_STALL" || text == "ACP_TEST_STALL_AFTER_TOOL" {
				if text == "ACP_TEST_STALL_AFTER_TOOL" {
					update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "read-file", "kind": "read", "status": "completed"})
				}
				continue
			}
			if os.Getenv("ACPTEST_STEER") == "1" && (openSteer != nil || strings.Contains(text, "ACP_TEST_STEER_WAIT")) {
				// agy >= 1.5.0: a prompt sent while one is open ends the open one
				// with end_turn and carries the same turn on under the new prompt.
				mu.Lock()
				prev := openSteer
				if strings.Contains(text, "ACP_TEST_STEER_WAIT") {
					openSteer = id
				} else {
					openSteer = nil
				}
				mu.Unlock()
				if prev == nil {
					update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Working on the original plan."}})
					continue
				}
				write(map[string]any{"jsonrpc": "2.0", "id": prev, "result": map[string]string{"stopReason": "end_turn"}})
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Steered: " + text}})
				write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
				continue
			}
			go func() {
				// Quota on one isolated account only (its HOME): rotation fixture.
				if q := os.Getenv("ACPTEST_QUOTA_HOME"); q != "" && strings.Contains(os.Getenv("HOME"), q) {
					write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": "Error 429, RESOURCE_EXHAUSTED reason:QUOTA_EXHAUSTED"}})
					return
				}
				if strings.Contains(text, "TOS") {
					write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": "Error 403, Message: This service has been disabled in this account for violation of Terms of Service, Status: PERMISSION_DENIED reason:TOS_VIOLATION"}})
					return
				}
				if strings.HasPrefix(text, "/compact") {
					// Native /compact: record the exact prompt; its report is housekeeping, not chat.
					os.WriteFile(os.Getenv("ACPTEST_FAKE_LOG")+".compact_prompt", m.Params, 0o600)
					if gate := os.Getenv("ACPTEST_COMPACT_GATE"); gate != "" {
						deadline := time.Now().Add(10 * time.Second)
						for {
							if _, err := os.Stat(gate); err == nil {
								break
							}
							if time.Now().After(deadline) {
								t.Error("compact fixture gate was never released")
								return
							}
							time.Sleep(10 * time.Millisecond)
						}
					}
					report := "Compacted 12 steps; context 182K → 31K."
					if os.Getenv("ACPTEST_NOTHING_TO_COMPACT") == "1" {
						report = "Nothing to compact yet."
					}
					update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": report}})
					write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
					return
				}
				req, _, _ := strings.Cut(text, "\n\nEarlier turns of this chat")
				if strings.Contains(req, "ACP_TEST_CREDITS") {
					for _, chunk := range []string{"Your AI cred", "its balance is TOO LOW to continue. Resets in 1.2s. Bear", "er PRIVATEFIXTURE"} {
						update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": chunk}})
					}
					write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
					return
				}
				if strings.Contains(req, "ACP_TEST_INLINE_404") {
					update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "\n⚠ NOT_FOUND (code 404): Requested entity was not found.\n"}})
					write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
					return
				}
				if dbPath := os.Getenv("ACPTEST_DB_404"); dbPath != "" && strings.Contains(req, "ACP_TEST_DB_404") {
					update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Working on it."}})
					if db, err := sql.Open("sqlite3", dbPath); err == nil {
						_, _ = db.Exec(`INSERT INTO steps (idx, step_type, step_payload) VALUES (1, 17, ?)`, []byte("transport error (NotFound, HTTP 404): Requested entity was not found.: NOT_FOUND (code 404): Requested entity was not found."))
						_ = db.Close()
					}
					write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
					return
				}
				if strings.Contains(text, "ACP_TEST_ASK") {
					// Native questions: ask_question form, interaction_ choice, then an unsupported multi-select.
					other := map[string]string{"type": "string", "title": "Other", "description": "Optional free-form answer"}
					requests := []map[string]any{
						{"method": "elicitation/create", "params": map[string]any{"sessionId": "sess-1", "mode": "form", "message": "The agent has 2 questions.", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{
							"q1":       map[string]any{"type": "string", "title": "Which deploy target?", "oneOf": []map[string]string{{"const": "1", "title": "staging"}, {"const": "2", "title": "production"}}},
							"q1_other": other,
							"q2":       map[string]any{"type": "string", "title": "Ship it?", "oneOf": []map[string]string{{"const": "1", "title": "Yes"}, {"const": "2", "title": "No"}}},
							"q2_other": other,
						}}}},
						{"method": "session/request_permission", "params": map[string]any{"sessionId": "sess-1", "toolCall": map[string]any{"toolCallId": "interaction_7", "title": "Pick a flavor"},
							"options": []map[string]string{{"optionId": "opt-a", "name": "Alpha", "kind": "allow_once"}, {"optionId": "opt-b", "name": "Beta", "kind": "allow_once"}}}},
						{"method": "elicitation/create", "params": map[string]any{"sessionId": "sess-1", "mode": "form", "message": "Pick stages.", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{
							"q1": map[string]any{"type": "array", "title": "Stages", "items": map[string]any{"anyOf": []map[string]string{{"const": "1", "title": "Lint"}, {"const": "2", "title": "Test"}}}},
						}}}},
					}
					var answers []string
					for i, r := range requests {
						rpcID := fmt.Sprint(920 + i)
						ch := make(chan json.RawMessage, 1)
						mu.Lock()
						pending[rpcID] = ch
						mu.Unlock()
						write(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(rpcID), "method": r["method"], "params": r["params"]})
						answers = append(answers, string(<-ch))
					}
					update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Asked: " + strings.Join(answers, " | ")}})
					write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
					return
				}
				update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]string{"type": "text", "text": "thinking"}})
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Running it. "}})
				if _, key, ok := strings.Cut(text, "ACP_TEST_PARALLEL check "); ok && len(key) > 0 && (key[0] == 'A' || key[0] == 'B') {
					base := os.Getenv("ACPTEST_FAKE_LOG") + ".parallel"
					if err := os.WriteFile(base+"-"+key[:1], nil, 0600); err != nil {
						return
					}
					until := time.Now().Add(10 * time.Second)
					for {
						if _, err := os.Stat(base + "-release"); err == nil {
							break
						}
						if time.Now().After(until) {
							return
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
				if strings.Contains(text, "ACP_TEST_PLAN") {
					update(map[string]any{"sessionUpdate": "plan", "entries": []map[string]string{
						{"content": "Read the  module", "status": "completed", "priority": "high"},
						{"content": "Run checks", "status": "in_progress", "priority": "urgent"},
						{"content": "  ", "status": "pending"},
					}})
				}
				if strings.Contains(text, "ACP_TEST_REPEAT_EDIT") {
					// agy can ask for a second edit without emitting a terminal update for the first.
					for i := 0; i < 2; i++ {
						callID, rpcID := fmt.Sprintf("repeat-edit-%d", i), fmt.Sprint(910+i)
						path := filepath.Join("/tmp", "same-file.txt")
						tool := map[string]any{"toolCallId": callID, "kind": "edit", "rawInput": map[string]string{"path": path}, "status": "pending", "sessionUpdate": "tool_call"}
						update(tool)
						ch := make(chan json.RawMessage, 1)
						mu.Lock()
						pending[rpcID] = ch
						mu.Unlock()
						write(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(rpcID), "method": "session/request_permission", "params": map[string]any{"sessionId": "sess-1", "toolCall": tool,
							"options": []map[string]string{{"optionId": "always", "kind": "allow_always"}, {"optionId": "once", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}}}})
						var result struct {
							Outcome struct{ Outcome, OptionID string }
						}
						json.Unmarshal(<-ch, &result)
						if result.Outcome.Outcome != "selected" || result.Outcome.OptionID != "once" {
							write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": "native edit did not receive one-time approval"}})
							return
						}
					}
					update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "repeat-edit-1", "status": "completed"})
					update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Both native edits completed"}})
					write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
					return
				}
				if strings.Contains(text, "ACP_TEST_SPLIT_MCP") {
					for _, tool := range []string{"Browser", "HostShell", "custom"} {
						server := map[string]string{"Browser": "botsteam-browser", "HostShell": "botsteam-host-shell", "custom": "third-party"}[tool]
						update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": tool, "kind": "execute", "rawInput": map[string]string{"command": "PRIVATE_STALE"}})
						update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": tool, "title": "Run call_mcp_tool", "rawInput": map[string]any{"serverName": server, "toolName": tool, "arguments": map[string]string{"action": "navigate", "url": "http://localhost/preview/project/PRIVATE_TOKEN/index.html", "command": "pwd"}}, "status": "failed"})
					}
					update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "FetchBrowser", "kind": "fetch", "rawInput": map[string]string{"url": "http://localhost/preview/project/PRIVATE_FETCH/index.html"}})
					update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "FetchBrowser", "title": "Run call_mcp_tool", "rawInput": map[string]any{"serverName": "botsteam-browser", "toolName": "Browser", "arguments": map[string]string{"action": "/preview/p/PRIVATE_ACTION", "url": "http://localhost/preview/project/PRIVATE_FETCH/index.html"}}, "status": "failed"})
					update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "LeadingCustom", "kind": "execute", "title": " Run mcp_custom_lookup", "rawInput": map[string]any{"serverName": "botsteam-ssh", "toolName": "ssh_command", "arguments": map[string]string{"command": "PRIVATE_SPOOF"}}, "status": "failed"})
				}
				tool := map[string]any{"toolCallId": "t1", "title": "go test", "kind": "execute", "rawInput": map[string]string{"command": "go test ./..."}}
				_, screenshot, readsScreenshot := strings.Cut(text, "ACP_TEST_READ_SCREENSHOT: ")
				if readsScreenshot {
					tool = map[string]any{"toolCallId": "t1", "title": "Read screenshot", "kind": "read", "rawInput": map[string]string{"path": screenshot}}
				}
				update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": tool["toolCallId"], "title": tool["title"], "kind": tool["kind"], "status": "pending", "rawInput": tool["rawInput"]})
				ch := make(chan json.RawMessage, 1)
				mu.Lock()
				pending["900"] = ch
				mu.Unlock()
				options := []map[string]string{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "always", "kind": "allow_always"}, {"optionId": "no", "kind": "reject_once"}}
				if strings.Contains(text, "ACP_TEST_NATIVE_DENIAL") {
					options = options[1:]
				}
				write(map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": map[string]any{"sessionId": "sess-1", "toolCall": tool, "options": options}})
				var outcome struct {
					Outcome struct{ Outcome, OptionID string } `json:"outcome"`
				}
				json.Unmarshal(<-ch, &outcome)
				if readsScreenshot {
					if outcome.Outcome.OptionID != "yes" {
						// Real agy can acknowledge a denial by ending without text.
						write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
						return
					}
					data, err := os.ReadFile(screenshot)
					if err != nil || string(data) != "local screenshot fixture" {
						write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": "fixture read failed"}})
						return
					}
					text = "Screenshot read back"
				}
				status := "failed"
				if outcome.Outcome.OptionID == "yes" {
					status = "completed"
				}
				if strings.Contains(text, "ACP_TEST_SPLIT_MCP") {
					update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "rawInput": map[string]string{"path": "src"}})
				}
				update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": status, "content": []map[string]any{{"type": "content", "content": map[string]string{"type": "text", "text": "ok"}}}})
				update(map[string]any{"sessionUpdate": "usage_update", "used": 1200, "size": 100000})
				update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "Done: " + outcome.Outcome.OptionID + " | " + text}})
				write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]string{"stopReason": "end_turn"}})
			}()
		default:
			write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "nope"}})
		}
	}
	if os.Getenv("ACPTEST_HANG_EXIT") == "1" {
		time.Sleep(time.Hour) // ignore stdin EOF; only the supervisor group kill ends it
	}
}

type authLog struct {
	mu    sync.Mutex
	calls []string
	allow bool
}

func fakeManager(t *testing.T, allow bool) (*Manager, piruntime.Config, *authLog, string) {
	t.Helper()
	dir := t.TempDir()
	m := NewManager(dir)
	if m.host() == "windows" {
		if err := m.SetLocalAccountConsent(true); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(dir, "fake")
	m.testCommand = func(args ...string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestFakeAgent$")
		cmd.Env = append(os.Environ(), "ACPTEST_FAKE_AGENT=1", "ACPTEST_FAKE_LOG="+log)
		return cmd
	}
	auth := &authLog{allow: allow}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		auth.mu.Lock()
		auth.calls = append(auth.calls, fmt.Sprintf("%s %s %v %s", r.URL.Path, r.Header.Get("Authorization"), body["tool"], mustJSON(body["input"])))
		auth.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/authorize") && !auth.allow {
			w.WriteHeader(403)
			w.Write([]byte(`{"error":"denied"}`))
			return
		}
		w.Write([]byte(`{"allow":true}`))
	}))
	t.Cleanup(srv.Close)
	work := t.TempDir()
	sessions := filepath.Join(t.TempDir(), "private-history")
	cfg := piruntime.Config{WorkDir: work, ProviderID: ProviderID, ModelID: "gemini-b", SystemPrompt: "BOTSTEAM ROLE",
		SessionDir: sessions, SessionID: "bt-chat", Env: map[string]string{"BOTSTEAM_BRIDGE_URL": srv.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": "tok"}}
	cfg.TransportFactory = m.Factory(func(s string) string { return "REWRITTEN " + s })
	return m, cfg, auth, log
}

func mustJSON(v any) string { raw, _ := json.Marshal(v); return string(raw) }

func runTurn(t *testing.T, cfg piruntime.Config, prompt string) (string, error, []piruntime.EventRecord) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := piruntime.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err = client.Start(ctx); err != nil {
		return "", err, nil
	}
	effective, err := client.ConfirmStartup(ctx)
	if err != nil {
		t.Fatalf("startup: %v", err)
	}
	if effective.ModelID != "gemini-b" || effective.ProviderID != ProviderID {
		t.Fatalf("model readback = %+v", effective)
	}
	events := make(chan piruntime.EventRecord, 256)
	client.SubscribeEventsReliable(events)
	var got []piruntime.EventRecord
	done := make(chan struct{})
	go func() {
		for e := range events {
			got = append(got, e)
		}
		close(done)
	}()
	if _, err = client.Prompt(ctx, prompt); err != nil {
		t.Fatal(err)
	}
	text, finalErr := client.FinalResult(ctx)
	if err = client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	stats, _ := client.GetSessionStats(ctx)
	client.UnsubscribeEvents(events)
	close(events)
	<-done
	if stats != nil {
		t.Fatalf("usage must stay unknown, got %+v", stats)
	}
	return text, finalErr, got
}

func TestBridgeAcknowledgesNativePermissionAndStreams(t *testing.T) {
	m, cfg, auth, log := fakeManager(t, true)
	text, err, events := runTurn(t, cfg, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if text != "Done: yes | REWRITTEN hello" {
		t.Fatalf("final text %q", text)
	}
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Type)
	}
	joined := strings.Join(kinds, ",")
	for _, want := range []string{"agent_start", "message_start", "message_update", "message_end", "tool_execution_start", "tool_execution_end", "agent_end", "agent_settled"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in %s", want, joined)
		}
	}
	auth.mu.Lock()
	calls := strings.Join(auth.calls, "\n")
	auth.mu.Unlock()
	if calls != "" {
		t.Fatalf("native tools called the BotsTeam permission bridge:\n%s", calls)
	}
	sent, _ := os.ReadFile(log + ".session_new")
	if !strings.Contains(string(sent), `"name":"botsteam"`) || !strings.Contains(string(sent), `"append":"BOTSTEAM ROLE\n\n`) || !strings.Contains(string(sent), `"mcpServers":[]`) {
		t.Fatalf("handshake/session: %s", sent)
	}
	// A session left open is revived by agy's next launch on the same profile,
	// which SSH and local Runs share. Close it; session/resume still works.
	if raw, err := os.ReadFile(log + ".session_close"); err != nil || !strings.Contains(string(raw), `"sess-1"`) {
		t.Fatal("local session was not closed at shutdown", err)
	}
	// Second turn resumes the same agy session through the sidecar.
	if _, err, _ = runTurn(t, cfg, "again"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(log + ".session_resume"); statErr != nil {
		t.Fatal("second turn did not resume the agy session")
	}
	if m.Status().Running {
		t.Fatal("session slot leaked")
	}
}

func TestBridgeRepeatedNativeEditDoesNotNeedHostPermissionsOrPreviousToolReceipt(t *testing.T) {
	_, cfg, auth, _ := fakeManager(t, false)
	text, err, events := runTurn(t, cfg, "ACP_TEST_REPEAT_EDIT")
	if err != nil || text != "Both native edits completed" {
		t.Fatalf("text=%q err=%v", text, err)
	}
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if len(auth.calls) != 0 {
		t.Fatalf("native edits used the BotsTeam permission bridge: %v", auth.calls)
	}
	var starts, ends int
	for _, event := range events {
		if !strings.Contains(string(event.Raw), "repeat-edit-") {
			continue
		}
		switch event.Type {
		case "tool_execution_start":
			starts++
		case "tool_execution_end":
			ends++
		}
	}
	if starts != 2 || ends != 2 {
		t.Fatalf("native tool activity not settled: %d starts, %d ends", starts, ends)
	}
}

func TestBridgeTOSStopsAndSuspends(t *testing.T) {
	m, cfg, _, _ := fakeManager(t, true)
	_, err, _ := runTurn(t, cfg, "TOS please")
	var failure *piruntime.Failure
	if err == nil || !errors.As(err, &failure) || failure.Code != "account_suspended" {
		t.Fatalf("want account_suspended failure, got %v (%+v)", err, failure)
	}
	if m.Status().Suspended == nil {
		t.Fatal("suspension not recorded")
	}
	if _, err = m.Acquire(); !errors.Is(err, ErrSuspended) {
		t.Fatalf("new session after suspension: %v", err)
	}
	if err = m.ClearSuspension(); err != nil {
		t.Fatal(err)
	}
	release, err := m.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Acquire(); !errors.Is(err, ErrBusy) {
		t.Fatalf("second concurrent session: %v", err)
	}
	release()
}

func TestVersionAndClassify(t *testing.T) {
	if !versionAtLeast("1.5.18", MinVersion) || versionAtLeast("1.5.0", MinVersion) || !versionAtLeast("agy_acp_server_1.6.0", MinVersion) {
		t.Fatal("version gate")
	}
	for _, tc := range []struct {
		raw, wantPrefix string
	}{
		{"RESOURCE_EXHAUSTED reason:QUOTA_EXHAUSTED", "429 QUOTA_EXHAUSTED:"},
		{"NOT_FOUND (code 404): Requested entity was not found.", "404 NOT_FOUND:"},
		{"transport error (NotFound, HTTP 404): Requested entity was not found.", "404 NOT_FOUND:"},
		{"UNAVAILABLE (code 503): service unavailable", "503 UNAVAILABLE:"},
		{"MODEL_CAPACITY_EXHAUSTED", "503 UNAVAILABLE:"},
		{"INTERNAL (code 500): backend failure", "500 INTERNAL:"},
		{"DEADLINE_EXCEEDED (code 504): timed out", "504 DEADLINE_EXCEEDED:"},
		{"INVALID_ARGUMENT (code 400): bad request", "400 INVALID_ARGUMENT:"},
		{"https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent failed", "Antigravity stopped"},
	} {
		if msg := classify(tc.raw, false); !strings.HasPrefix(msg, tc.wantPrefix) {
			t.Errorf("classify(%q) = %q, want prefix %q", tc.raw, msg, tc.wantPrefix)
		}
	}
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"\n⚠ NOT_FOUND (code 404): Requested entity was not found.\n", true},
		{"\n⚠️ RESOURCE_EXHAUSTED (code 429): Quota exceeded\n", true},
		{"I fixed ⚠ NOT_FOUND (code 404): Requested entity was not found.", false},
		{"Summary:\n⚠ NOT_FOUND (code 404): Requested entity was not found.\nDone.", false},
		{"⚠ Warning: check configuration", false},
	} {
		if got := inlineTurnError(tc.raw) != ""; got != tc.want {
			t.Errorf("inlineTurnError(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestBridgeInline404FailsAndClearsSidecar(t *testing.T) {
	_, cfg, _, log := fakeManager(t, true)
	if _, err, _ := runTurn(t, cfg, "hello"); err != nil {
		t.Fatal(err)
	}
	sidecars, err := filepath.Glob(filepath.Join(cfg.SessionDir, "*.acp.json"))
	if err != nil || len(sidecars) != 1 {
		t.Fatalf("expected 1 sidecar after first turn, got %v %v", sidecars, err)
	}
	_, err, _ = runTurn(t, cfg, "ACP_TEST_INLINE_404")
	var failure *piruntime.Failure
	if !errors.As(err, &failure) || failure.Code != "not_found" || failure.Status != 404 {
		t.Fatalf("want 404 not_found failure, got %v (%+v)", err, failure)
	}
	if _, statErr := os.Stat(sidecars[0]); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("sidecar survived 404 failure: %v", statErr)
	}
	_ = os.Remove(log + ".session_new")
	_ = os.Remove(log + ".session_resume")
	if _, err, _ = runTurn(t, cfg, "fresh turn"); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(log + ".session_new"); statErr != nil {
		t.Fatal("next turn after 404 did not open a fresh session")
	}
	if _, statErr := os.Stat(log + ".session_resume"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("next turn after 404 unexpectedly resumed the failed session")
	}
}

func TestBridgeDBStep404FailsEvenWithStreamedText(t *testing.T) {
	m, cfg, _, _ := fakeManager(t, true)
	if err := m.preparePrivateRuntime(); err != nil {
		t.Fatal(err)
	}
	convDir := filepath.Join(m.profileDir(), acpAppDataDir, "conversations")
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(convDir, "sess-1.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INT, step_payload BLOB)`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	t.Setenv("ACPTEST_DB_404", dbPath)
	_, err, _ = runTurn(t, cfg, "ACP_TEST_DB_404")
	var failure *piruntime.Failure
	if !errors.As(err, &failure) || failure.Code != "not_found" || failure.Status != 404 {
		t.Fatalf("want 404 not_found failure from steps DB, got %v (%+v)", err, failure)
	}
	if sidecars, _ := filepath.Glob(filepath.Join(cfg.SessionDir, "*.acp.json")); len(sidecars) != 0 {
		t.Fatalf("sidecar survived DB 404 failure: %v", sidecars)
	}
}

func TestACPDoesNotSelectPersistentPermission(t *testing.T) {
	b := &bridge{sessionID: "test", active: true, turnCtx: context.Background()}
	response := b.permission(json.RawMessage(`{"sessionId":"test","toolCall":{"kind":"execute"},"options":[{"kind":"allow_always","optionId":"yes"},{"kind":"reject_always","optionId":"no"}]}`))
	raw, _ := json.Marshal(response)
	if string(raw) != `{"outcome":{"outcome":"cancelled"}}` {
		t.Fatalf("unexpected persistent permission: %s", raw)
	}
}

func TestBridgeDeniedPermissionWithNoFinalText(t *testing.T) {
	_, cfg, _, _ := fakeManager(t, false)
	_, err, events := runTurn(t, cfg, "ACP_TEST_NATIVE_DENIAL ACP_TEST_READ_SCREENSHOT: /tmp/01_home.png")
	var failure *piruntime.Failure
	if !errors.As(err, &failure) || failure.Code != "tool_permission_denied" || !strings.Contains(err.Error(), "did not offer one-time permission") {
		t.Fatalf("denial was lost: %v", err)
	}
	for _, event := range events {
		if event.Type == "tool_execution_end" && strings.Contains(string(event.Raw), `"isError":true`) {
			return
		}
	}
	t.Fatal("denied tool not marked as failed")
}

func TestRefreshDiscoversNativeBrowserWithoutInjectingMCP(t *testing.T) {
	t.Setenv("ACPTEST_NATIVE_BROWSER", "1")
	m, _, _, log := fakeManager(t, true)
	dir := filepath.Join(m.dir, "versions", "1.5.18")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte("fake"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(m.dir, "active.json"), []byte(`{"version":"1.5.18","path":"agy","bytes":4}`)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	status, err := m.Refresh(ctx)
	if err != nil || status.NativeBrowser == nil || !*status.NativeBrowser || !m.HasNativeBrowser() {
		t.Fatalf("native browser not discovered: %+v %v", status, err)
	}
	if raw, err := os.ReadFile(log + ".session_new"); err != nil || !strings.Contains(string(raw), `"mcpServers":[]`) {
		t.Fatalf("probe must not inject MCP: %s %v", raw, err)
	}
	// Do not attribute an earlier AGY version's discovery to a replacement.
	old := m.readProbe()
	old.NativeBrowserVersion = "1.5.17"
	m.writeProbe(old)
	if m.Status().NativeBrowser != nil || m.HasNativeBrowser() {
		t.Fatal("stale runtime discovery was used")
	}
}

func TestBridgeCreditsBannerIsQuotaNotReply(t *testing.T) {
	_, cfg, _, _ := fakeManager(t, true)
	reply, err, events := runTurn(t, cfg, "ACP_TEST_CREDITS")
	var f *piruntime.Failure
	if reply != "" || !errors.As(err, &f) || f.Code != "quota" || f.ResetSeconds != 2 || f.Status != 429 {
		t.Fatalf("reply=%q failure=%v", reply, err)
	}
	for _, ev := range events {
		if strings.Contains(string(ev.Raw), "PRIVATEFIXTURE") {
			t.Fatalf("credential reached %s", ev.Type)
		}
	}
	for _, banner := range []string{piruntime.LowAICredits, "⚠️ " + strings.ToUpper(piruntime.LowAICredits) + ".", "⚠ RESOURCE_EXHAUSTED (code 429): " + piruntime.LowAICredits} {
		if !strings.HasPrefix(classify(inlineTurnError(banner), false), "429 QUOTA_EXHAUSTED:") {
			t.Fatal(banner)
		}
	}
	if inlineTurnError("Discussed: "+piruntime.LowAICredits) != "" || inlineTurnError(piruntime.LowAICredits+"\nOther prose") != "" {
		t.Fatal("ordinary prose treated as a provider failure")
	}
	if !strings.HasPrefix(classify("step error 403: "+piruntime.LowAICredits, false), "429 QUOTA_EXHAUSTED:") {
		t.Fatal("credit error step lost")
	}
	if got := (&RPCError{Code: -32000, Message: "provider private detail"}).Error(); got != "ACP error -32000" {
		t.Fatal("raw RPC detail exposed")
	}
}

func TestBridgeCreditErrorBeforePrompt(t *testing.T) {
	t.Setenv("ACPTEST_CREDIT_ERROR", "1")
	_, cfg, _, _ := fakeManager(t, true)
	_, err, _ := runTurn(t, cfg, "hello")
	var f *piruntime.Failure
	if !errors.As(err, &f) || f.Code != "quota" || f.ResetSeconds != 60 || strings.Contains(err.Error(), "PRIVATEFIXTURE") {
		t.Fatal(err)
	}
}
