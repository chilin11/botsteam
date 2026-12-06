package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/sshmcp"
)

// sshGuard checks only the tool-name half of SSHRunGuard (no session binding).
func sshGuard(input io.Reader, output io.Writer, coordinator bool) error {
	return runSSHGuard(input, output, func(_ []byte, name string) bool { return sshAllowedTool(name, coordinator) })
}

func TestSSHGuardGrantsOnlyExactRemoteTools(t *testing.T) {
	allowed := []string{"mcp_botsteam-ssh_ssh_list", "mcp_botsteam-ssh_ssh_read", "mcp_botsteam-ssh_ssh_write", "mcp_botsteam-ssh_ssh_edit", "mcp_botsteam-ssh_ssh_command", "mcp_botsteam-ssh_ssh_grep", "mcp_botsteam-ssh_ssh_find"}
	for _, set := range []struct {
		names []string
		allow bool
	}{{allowed, true}, {[]string{"read_file", "write_file", "run_command", "grep_search", "list_dir", "invoke_subagent", "browser", "mcp_other_ssh_read", "mcp_botsteam-ssh_ssh_read_all", ""}, false}} {
		for _, name := range set.names {
			raw, _ := json.Marshal(map[string]any{"toolCall": map[string]string{"name": name}})
			var out bytes.Buffer
			if err := sshGuard(bytes.NewReader(raw), &out, false); err != nil {
				t.Fatal(err)
			}
			var v struct{ Decision string }
			if json.Unmarshal(out.Bytes(), &v) != nil || (v.Decision == "allow") != set.allow || sshPermissionTitleMode("Run "+name, false) != set.allow || sshPermissionTitleMode(name, false) {
				t.Fatalf("%q => %s", name, &out)
			}
		}
	}
	for _, invalid := range []string{"{", `{"toolCall":{"name":"mcp_botsteam-ssh_ssh_list"}} {}`, strings.Repeat(" ", 8<<20) + `{"toolCall":{"name":"mcp_botsteam-ssh_ssh_list"}}`} {
		var out bytes.Buffer
		if err := sshGuard(strings.NewReader(invalid), &out, false); err != nil || !strings.Contains(out.String(), `"deny"`) {
			t.Fatal("invalid input did not fail closed", err)
		}
	}
}
func TestSSHBindingCannotSubstituteLocalFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "socket")
	if _, err := sshServer(p); err == nil {
		t.Fatal("missing socket accepted")
	}
	if err := os.WriteFile(p, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := sshServer(p); err == nil {
		t.Fatal("regular file accepted")
	}
	if NewManager(t.TempDir()).SSHMCPAvailable() {
		t.Fatal("missing runtime advertised SSH ACP")
	}
}

func TestSSHAgentVersionAllowlist(t *testing.T) {
	for version, allowed := range map[string]bool{"1.5.18": true, "1.5.20": true, "1.5.19": false, "1.5.21": false, "1.6.0": false, "": false} {
		if verifiedSSHAgentVersion(version) != allowed {
			t.Errorf("unexpected SSH ACP version eligibility: %q", version)
		}
	}
}

// sshRuntime installs an empty 1.5.20 fixture: it only lets commands be built.
func sshRuntime(t *testing.T) (*Manager, string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("SSH command construction is macOS-only")
	}
	m := NewManager(t.TempDir())
	bin := filepath.Join(m.dir, "versions", "1.5.20", "antigravity")
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.dir, "active.json"), []byte(`{"version":"1.5.20","path":"antigravity","bytes":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	return m, bin
}

func privatePolicyFixture(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp(t.TempDir(), "policy-")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestManagedSSHSharesAccountSignIn(t *testing.T) {
	m, bin := sshRuntime(t)
	var accounts []*Manager
	for _, id := range []string{"A", "B"} {
		h := &Manager{owner: m, accountID: id, mounted: t.TempDir()}
		accounts = append(accounts, h)
		p := filepath.Join(h.profileDir(), "antigravity-acp", "settings.json") // local default settings
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range accounts {
		cwd := privatePolicyFixture(t) // private SSH host workdir; never used by local runs
		tmp := privatePolicyFixture(t)
		ssh, err := h.sshCommandMode(cwd, tmp, false)
		if err != nil {
			t.Fatal(err)
		}
		local, err := h.command()
		if err != nil {
			t.Fatal(err)
		}
		// The SSH launch reads the same credential as Settings and local Runs.
		settings := filepath.Join(tmp, "ssh-settings.json")
		if !slices.Equal(ssh.Args, []string{bin, "--settings", settings, "acp", "--gemini-dir", h.profileDir(), "--app-data-dir", "antigravity-acp", "--disable-telemetry", "--cli_dir_name", sshCLIDir}) ||
			!slices.Equal(local.Args[1:7], ssh.Args[3:9]) {
			t.Fatalf("unexpected SSH launch: %v (local %v)", ssh.Args, local.Args)
		}
		if b, err := os.ReadFile(settings); err != nil || string(b) != sshSettings {
			t.Fatal("SSH settings missing or incorrect", err)
		}
		if b, err := os.ReadFile(filepath.Join(cwd, ".agents", "hooks.json")); err != nil || !onlySSHGate(b) || !bytes.Contains(b, []byte(`"PreToolUse"`)) || !bytes.Contains(b, []byte("ssh-run-mcp-guard")) {
			t.Fatal("SSH workdir guard missing", err)
		}
		for _, other := range accounts {
			if b, err := os.ReadFile(filepath.Join(other.profileDir(), "antigravity-acp", "settings.json")); err != nil || string(b) != other.accountID {
				t.Fatalf("local settings overwritten for account %s: %v", other.accountID, err)
			}
			if _, err := os.Stat(other.globalHooks()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("SSH gate leaked into account %s", other.accountID)
			}
		}
	}
}

func TestSSHGateNeverReplacesOtherHooks(t *testing.T) {
	m, _ := sshRuntime(t)
	h := &Manager{owner: m, accountID: "A", mounted: t.TempDir()}
	if _, err := h.sshCommandMode(privatePolicyFixture(t), privatePolicyFixture(t), false); err != nil {
		t.Fatal("fixture cannot build an SSH launch", err)
	}
	p := h.globalHooks()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	gate := `{"botsteam-ssh-policy":{"enabled":true}}`
	for _, tc := range []struct{ before, after string }{
		{`{"user":{"enabled":true}}`, `{"user":{"enabled":true}}`},
		{`{`, `{`},
		{`{"botsteam-ssh-policy":{"enabled":true},"user":{"enabled":true}}`, `{"user":{"enabled":true}}`},
	} {
		if err := os.WriteFile(p, []byte(tc.before), 0600); err != nil {
			t.Fatal(err)
		}
		if onlySSHGate([]byte(tc.before)) {
			t.Fatalf("%s treated as BotsTeam's gate", tc.before)
		}
		if _, err := h.sshCommandMode(privatePolicyFixture(t), privatePolicyFixture(t), false); err == nil {
			t.Fatalf("SSH replaced %s", tc.before)
		}
		if err := h.clearSSHGate(); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(p); err != nil || string(b) != tc.after {
			t.Fatalf("clear %s => %s %v", tc.before, b, err)
		}
	}
	if !onlySSHGate([]byte(gate)) {
		t.Fatal("gate not recognized")
	}
}

func TestLocalLaunchRemovesLeftoverSSHGate(t *testing.T) {
	m, _, _, _ := fakeManager(t, true)
	p := m.globalHooks()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"botsteam-ssh-policy":{"enabled":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := m.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("local launch kept the SSH gate", err)
	}
}

func TestSSHAuthenticationIsTheAccountSignIn(t *testing.T) {
	if !authRequired(&RPCError{Code: -32000, Message: "challenge"}) || !authRequired(&RPCError{Code: -32603, Message: "authentication required"}) || authRequired(&RPCError{Code: -32603, Message: "internal error"}) {
		t.Fatal("ACP auth error classification changed")
	}
	// agy's reply to resuming a session it does not have; must fall back to session/new.
	if authRequired(&RPCError{Code: -32603, Message: "Failed to read session 0f0e0d0c; retry, or load it with session/load"}) {
		t.Fatal("unknown session classified as sign-in")
	}
}

// Called inside the fake agy process during SSH rotation. Discover tools on
// the actual endpoint delivered by session/new or session/resume, not on the
// socket the parent test expects to be delivered. Listing executes no tool.
func checkFixtureSSHTools(params json.RawMessage) error {
	var p struct {
		Servers []stdioMCPServer `json:"mcpServers"`
	}
	if json.Unmarshal(params, &p) == nil {
		p.Servers = slices.DeleteFunc(p.Servers, func(s stdioMCPServer) bool { // BotsTeam's own member tools
			return s.Name == sshmcp.MemberServerName && len(s.Args) == 2 && s.Args[0] == coordinatorRelayCommand
		})
	}
	if len(p.Servers) != 1 || p.Servers[0].Name != sshServerName || len(p.Servers[0].Args) != 2 || p.Servers[0].Args[0] != "ssh-mcp-stdio" {
		return errors.New("expected exactly one bound SSH MCP server")
	}
	c, err := net.DialTimeout("unix", p.Servers[0].Args[1], time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(c, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); err != nil {
		return err
	}
	var response struct {
		Result struct{ Tools []struct{ Name string } }
	}
	if err := json.NewDecoder(c).Decode(&response); err != nil {
		return err
	}
	var names []string
	for _, tool := range response.Result.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if strings.Join(names, ",") != "ssh_edit,ssh_find,ssh_grep,ssh_list,ssh_read,ssh_write" {
		return fmt.Errorf("unexpected tools available to agy: %v", names)
	}
	return nil
}
