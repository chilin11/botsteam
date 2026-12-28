package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSideChatProofClosedSet(t *testing.T) {
	for _, tc := range []struct {
		name, id, challenge string
		tools               []string
		read, want          bool
	}{
		{"no tools", "run", "c", []string{}, false, true},
		{"read", "run", "c", []string{"read"}, true, true},
		{"missing list", "run", "c", nil, false, false},
		{"other Run", "wrong", "c", []string{}, false, false},
		{"wrong challenge", "run", "wrong", []string{}, false, false},
		{"extra", "run", "c", []string{"read", "bash"}, true, false},
		{"duplicate", "run", "c", []string{"read", "read"}, true, false},
		{"missing read", "run", "c", []string{}, true, false},
		{"unexpected read", "run", "c", []string{"read"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithSideChatProof(context.Background())
			p := ctx.Value(sideChatKey{}).(*sideChatProof)
			p.runID, p.challenge, p.deadline, p.read = "run", "c", time.Now().Add(time.Minute), tc.read
			c := &Client{sideChat: p}
			if _, err := c.Call(ctx, "prompt", map[string]any{"message": "premature"}); !errors.Is(err, ErrSideChatProof) {
				t.Fatal(err)
			}
			receipt := SideChatReceipt{RunID: tc.id, Challenge: tc.challenge, Tools: tc.tools}
			if ConfirmSideChatReady(ctx, "run", receipt) != tc.want || SideChatReady(ctx, "run") != tc.want || ConfirmSideChatReady(ctx, "run", receipt) {
				t.Fatal("unexpected proof state")
			}
			for _, cmd := range []string{"steer", "follow_up", "bash", "compact", "new_session", "fork", "unknown"} {
				if _, err := c.Call(ctx, cmd, nil); !errors.Is(err, ErrSideChatProof) {
					t.Fatal(cmd, err)
				}
			}
			if err := c.SendRaw(map[string]string{"type": "prompt"}); !errors.Is(err, ErrSideChatProof) {
				t.Fatal(err)
			}
			if (p.checkCommand("prompt", map[string]any{"message": "ok"}) == nil) != tc.want || p.checkCommand("prompt", map[string]any{"message": "again"}) == nil {
				t.Fatal("wrong prompt count")
			}
		})
	}
	ctx := WithSideChatProof(context.Background())
	p := ctx.Value(sideChatKey{}).(*sideChatProof)
	p.runID = "run"
	p.deadline = time.Now().Add(-time.Second)
	if ConfirmSideChatReady(ctx, "run", SideChatReceipt{"run", p.challenge, []string{}}) {
		t.Fatal("expired proof accepted")
	}
}

func TestSideChatBundledPiStartup(t *testing.T) {
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		pi, _ = filepath.Abs("../../resources/pi-engine/pi")
	}
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi not available")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	for _, mode := range []string{"read", "empty", "missing"} {
		t.Run(mode, func(t *testing.T) {
			parent, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			ctx := WithSideChatProof(parent)
			read := mode == "read"
			var expected []string
			if read {
				expected = []string{"read"}
			}
			seen := make(chan []string, 1)
			var requested, bridged atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/runtime/side-chat-ready":
					var receipt SideChatReceipt
					if r.Header.Get("Authorization") != "Bearer fixture" || json.NewDecoder(r.Body).Decode(&receipt) != nil || !ConfirmSideChatReady(ctx, "run", receipt) {
						t.Errorf("invalid startup: %v", receipt.Tools)
						http.Error(w, "denied", 403)
						return
					}
					fmt.Fprint(w, `{"ready":true}`)
				case "/api/runtime/side-chat-read":
					var args struct{ Path string }
					if !read || !SideChatReady(ctx, "run") || json.NewDecoder(r.Body).Decode(&args) != nil || args.Path != "src/a.go" || !bridged.CompareAndSwap(false, true) {
						t.Error("invalid bridge read")
						http.Error(w, "bad", 403)
						return
					}
					fmt.Fprint(w, `{"text":"host-only-sentinel"}`)
				case "/v1/chat/completions":
					var body struct {
						Tools    []struct{ Function struct{ Name string } }
						Messages json.RawMessage
					}
					if !SideChatReady(ctx, "run") || json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Error("provider reached before proof")
						http.Error(w, "bad", 400)
						return
					}
					var names []string
					for _, tool := range body.Tools {
						names = append(names, tool.Function.Name)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					if read && requested.CompareAndSwap(false, true) {
						if !slices.Equal(names, expected) {
							t.Error(names)
						}
						fmt.Fprintln(w, `data: {"id":"fixture","model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"path\":\"src/a.go\"}"}}]},"finish_reason":"tool_calls"}]}`)
						fmt.Fprint(w, "\ndata: [DONE]\n\n")
						return
					}
					if read && (!bridged.Load() || !strings.Contains(string(body.Messages), "host-only-sentinel")) {
						t.Error("read did not go through the host bridge")
					}
					select {
					case seen <- names:
					default:
						t.Error("extra provider call")
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"id\":\"fixture\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				default:
					t.Error(r.URL.Path)
					http.Error(w, "bad", 400)
				}
			}))
			defer server.Close()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(fmt.Sprintf(`{"providers":{"p":{"api":"openai-completions","baseUrl":%q,"apiKey":"fixture","models":[{"id":"m","contextWindow":32768,"maxTokens":1024}]}}}`, server.URL+"/v1")), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := Config{PiPath: pi, WorkDir: dir, AgentDir: dir, ExtensionPath: extension, SystemPrompt: "Only explain.", ProviderID: "p", ModelID: "m", ThinkingLevel: "off", SessionDir: dir, SessionID: "main", Codemode: true, MCPSnapshot: json.RawMessage(`{}`), Env: map[string]string{"BOTSTEAM_BRIDGE_URL": server.URL + "/api/runtime", "BOTSTEAM_RUN_TOKEN": "fixture", "BOTSTEAM_TOOLSET": "leader"}}
			if mode == "missing" {
				cfg.ExtensionPath = filepath.Join(dir, "empty.ts")
				if err := os.WriteFile(cfg.ExtensionPath, []byte("export default function () {}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			c, err := NewSideChatClient(ctx, cfg, "run", read)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.cfg.WorkDir == dir || c.cfg.SessionID != "" || c.cfg.SessionDir != "" || c.cfg.SessionFile != "" || c.cfg.Codemode || c.cfg.MCPSnapshot != nil {
				t.Fatal("main run settings leaked")
			}
			t.Setenv("BOTSTEAM_CACHE_KEY", "main")
			t.Setenv("BOTSTEAM_SESSION_AFFINITY", "main")
			t.Setenv("BOTSTEAM_MCP_CONFIG", "main")
			if err = c.Start(ctx); err != nil {
				t.Fatal(err)
			}
			for _, v := range c.cmd.Env {
				if v == "BOTSTEAM_CACHE_KEY=main" || v == "BOTSTEAM_SESSION_AFFINITY=main" || v == "BOTSTEAM_MCP_CONFIG=main" || v == "BOTSTEAM_TOOLSET=leader" {
					t.Fatal("inherited main environment")
				}
			}
			if !slices.Contains(c.cmd.Args, "--no-session") || !read && !slices.Contains(c.cmd.Args, "--no-tools") ||
				read && (!slices.Contains(c.cmd.Args, "--tools") || !slices.Contains(c.cmd.Args, "read")) {
				t.Fatal("native isolation missing")
			}
			_, err = c.ConfirmStartup(ctx)
			if mode == "missing" {
				if !errors.Is(err, ErrSideChatProof) {
					t.Fatal(err)
				}
				if _, err = c.Prompt(ctx, "denied"); !errors.Is(err, ErrSideChatProof) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.Prompt(ctx, "Explain."); err != nil {
				t.Fatal(err)
			}
			if text, err := c.FinalResult(ctx); err != nil || text != "ok" {
				t.Fatal("final", text, err)
			}
			if err = c.WaitSettled(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-seen:
				if !slices.Equal(got, expected) {
					t.Fatal(got)
				}
			default:
				t.Fatal("model not reached")
			}
		})
	}
}
