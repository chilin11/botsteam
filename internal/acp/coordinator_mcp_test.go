package acp

import (
	"botsteam/internal/piruntime"
	"botsteam/internal/sshmcp"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func boundCoordinatorSocket(t *testing.T) string {
	t.Helper()
	p, stop, err := sshmcp.CoordinatorHost(t.Context(), func(context.Context, string, json.RawMessage) (any, error) { return nil, errors.New("unexpected call") })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return p
}

func TestCoordinatorMCPNewResumeCoexistsAndRebinds(t *testing.T) {
	m, cfg, _, log := fakeManager(t, true)
	for i, method := range []string{"new", "resume", "resume"} {
		p, err := m.start(t.Context(), cfg.WorkDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		browser := headlessMCP("/trusted/node", "/trusted/browser/cli.js", p.tmp)
		b := bridge{m: m, cfg: cfg, proc: p, browser: &browser}
		want := []stdioMCPServer{browser}
		if i < 2 {
			socket := boundCoordinatorSocket(t)
			b.cfg.ACPCoordinatorSocket = socket
			server, err := coordinatorServer(socket)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{coordinatorRelayCommand, socket}
			if runtime.GOOS == "windows" {
				args = append(args, sshmcp.CoordinatorServerName)
			}
			if server.Name != sshmcp.CoordinatorServerName || len(server.Env) != 0 || !slices.Equal(server.Args, args) {
				t.Fatal(server)
			}
			want = append(want, server)
		}
		if i == 1 {
			path, closeWorkspace, e := sshmcp.Host(t.Context(), sshmcp.Allow{}, func(context.Context, string, json.RawMessage) (any, error) {
				return nil, errors.New("unexpected SSH call")
			})
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(closeWorkspace)
			b.cfg.ACPRemoteSocket = path
			workspace, err := sshServer(b.cfg.ACPRemoteSocket)
			if err != nil {
				t.Fatal(err)
			}
			want[0] = workspace
		}
		err = b.openSession(t.Context())
		stopErr := p.stop()
		if err != nil || stopErr != nil {
			t.Fatal(err, stopErr)
		}
		raw, err := os.ReadFile(log + ".session_" + method)
		if err != nil {
			t.Fatal(err)
		}
		_, body, ok := bytes.Cut(raw, []byte("\n"))
		var req struct {
			Servers []stdioMCPServer `json:"mcpServers"`
			Meta    struct {
				Antigravity struct {
					SystemPrompt struct{ Append string } `json:"systemPrompt"`
					EagerServers []string                `json:"eagerMcpServers"`
				} `json:"antigravity"`
			} `json:"_meta"`
		}
		if !ok || json.Unmarshal(body, &req) != nil || mustJSON(want) != mustJSON(req.Servers) || strings.Contains(string(body), "BOTSTEAM_RUN_TOKEN") {
			t.Fatalf("%s: %s", method, body)
		}
		eager := []string{headlessName}
		if i == 1 {
			eager = []string{sshServerName, sshmcp.CoordinatorServerName}
		}
		if got := req.Meta.Antigravity.EagerServers; !slices.Equal(got, eager) {
			t.Fatalf("%s: eager servers %v, want %v", method, got, eager)
		}
		appendPrompt := req.Meta.Antigravity.SystemPrompt.Append
		for _, hint := range []string{
			"botsteam-coordinator MCP", "dispatch the next batch in one call now", "separate from the plan's summary",
			`"depends_on":["ux_design"]`, "completed children of this coordinator root",
			"completed deliverables from an earlier settled turn in this exact conversation", "never pending, failed, or other-conversation tasks",
			"shared_context", "owned_paths", "Only say work was dispatched after an acceptance receipt",
		} {
			if (i < 2) != strings.Contains(appendPrompt, hint) {
				t.Fatalf("%s: missing or leaked coordinator hint %q", method, hint)
			}
		}
	}
}

func TestCoordinatorRequiresAppendBeforeOpeningSession(t *testing.T) {
	t.Setenv("ACPTEST_NO_APPEND", "1")
	m, cfg, _, log := fakeManager(t, true)
	cfg.ACPCoordinatorSocket = boundCoordinatorSocket(t)
	if _, err := m.open(t.Context(), cfg, nil); err == nil || !strings.Contains(err.Error(), "systemPrompt.append") {
		t.Fatal(err)
	}
	if _, err := os.Stat(log + ".session_new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("opened unauthorized session", err)
	}
	if m.Status().Running {
		t.Fatal("leaked account lane")
	}
}

func TestCoordinatorBoundaryOnlyAfterConfirmedPrompt(t *testing.T) {
	_, cfg, _, _ := fakeManager(t, true)
	cfg.ACPCoordinatorSocket = boundCoordinatorSocket(t)
	for _, text := range []string{"received", "TOS"} {
		_, err, events := runTurn(t, cfg, text)
		confirmed := text == "received"
		if (err == nil) != confirmed {
			t.Fatal(err)
		}
		var users []string
		for _, e := range events {
			if e.Type != "message_end" {
				continue
			}
			var ev struct {
				Message struct {
					Role    string
					Content []struct{ Type, Text string }
				}
			}
			if json.Unmarshal(e.Raw, &ev) == nil && ev.Message.Role == "user" && len(ev.Message.Content) == 1 {
				users = append(users, ev.Message.Content[0].Text)
			}
		}
		var want []string
		if confirmed {
			want = []string{"REWRITTEN " + text}
		}
		if !slices.Equal(users, want) {
			t.Fatal(users)
		}
	}
}

func TestCoordinatorSSHGuardIsModeAndNameExact(t *testing.T) {
	for _, name := range append(sshmcp.CoordinatorToolNames(), "delegate_task_more", "ssh_command", "read_file", "ask_user", "team_list ") {
		wire := "mcp_botsteam-coordinator_" + name
		for _, mode := range []bool{false, true} {
			want := mode && sshmcp.CoordinatorTool(name)
			var out bytes.Buffer
			if err := sshGuard(strings.NewReader(fmt.Sprintf(`{"toolCall":{"name":%q},"metadata":1}`, wire)), &out, mode); err != nil || strings.Contains(out.String(), `"allow"`) != want || sshPermissionTitleMode("Run "+wire, mode) != want || sshPermissionTitleMode(wire, mode) {
				t.Fatal(name, mode, out.String())
			}
		}
	}
	for _, bad := range []string{`{"toolCall":{"name":"write_file","name":"mcp_botsteam-coordinator_team_list"}}`, `{"toolCall":{"Name":"mcp_botsteam-coordinator_team_list"}}`, `{"ToolCall":{"name":"mcp_botsteam-coordinator_team_list"}}`} {
		var out bytes.Buffer
		_ = sshGuard(strings.NewReader(bad), &out, true)
		if !strings.Contains(out.String(), `"deny"`) {
			t.Fatal(bad)
		}
	}
}

func TestCoordinatorSSHPoliciesDoNotOverwriteEachOther(t *testing.T) {
	m, _ := sshRuntime(t)
	h := &Manager{owner: m, accountID: "A", mounted: t.TempDir()}
	cwd := privatePolicyFixture(t)
	var priorHook, leaderSettings string
	for _, mode := range []bool{true, false} {
		cmd, err := h.sshCommandMode(cwd, privatePolicyFixture(t), mode)
		if err != nil {
			t.Fatal(err)
		}
		policy, err := os.ReadFile(cmd.Args[2])
		if err != nil || !json.Valid(policy) || strings.Contains(string(policy), "mcp(botsteam-coordinator/*)") || strings.Contains(string(policy), "mcp(botsteam-coordinator/team_list)") != mode || !strings.Contains(string(policy), "mcp(botsteam-ssh/*)") {
			t.Fatal(string(policy), err)
		}
		raw, err := os.ReadFile(filepath.Join(cwd, ".agents", "hooks.json"))
		if err != nil || !strings.Contains(string(raw), "ssh-run-mcp-guard") || (priorHook != "" && priorHook != string(raw)) {
			t.Fatalf("workspace hook changed by simultaneous Run: %s, %v", raw, err)
		}
		priorHook = string(raw)
		if mode {
			leaderSettings = cmd.Args[2]
		} else if old, err := os.ReadFile(leaderSettings); err != nil || cmd.Args[2] == leaderSettings || !strings.Contains(string(old), "mcp(botsteam-coordinator/team_list)") {
			t.Fatal("worker rewrote Leader's rules", err)
		}
	}
}

func TestCoordinatorSocketNeverComesFromJSON(t *testing.T) {
	var cfg piruntime.Config
	if json.Unmarshal([]byte(`{"ACPCoordinatorSocket":"attacker"}`), &cfg) != nil || cfg.ACPCoordinatorSocket != "" {
		t.Fatal("JSON granted a binding")
	}
}

func TestCoordinatorSocketCannotBeSentToPi(t *testing.T) {
	for _, cfg := range []piruntime.Config{{ProviderID: "pi", TransportFactory: (&Manager{}).Factory(nil)}, {ProviderID: ProviderID}} {
		cfg.ACPCoordinatorSocket = "/private/unused"
		if _, err := piruntime.NewClient(cfg); err == nil {
			t.Fatal("accepted coordinator socket without ACP provider and transport")
		}
	}
}
