package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"botsteam/internal/safefile"
	"botsteam/internal/sshmcp"
)

const sshServerName = "botsteam-ssh"

// Keep the same profile and native data store as local Runs. Never copy or
// link account credentials. Use a new CLI settings namespace to ignore the
// previous shared ssh-mcp/settings.json, without removing that file.
const sshCLIDir = "botsteam-ssh"

// sshHookName marks the host-owned project hook and the obsolete global hook.
const sshHookName = "botsteam-ssh-policy"

// Official permission rules: deny native local tools, allow only this Run's
// SSH server. Remote write/shell/sudo consent is BotsTeam's native SSH prompt,
// so agy does not ask a second time for the same action.
const sshSettingsPrefix = `{"permissions":{"deny":["read_file(*)","write_file(*)","command(*)","unsandboxed(*)","read_url(*)","execute_url(*)"],"allow":["mcp(` + sshServerName + `/*)"`
const sshSettings = sshSettingsPrefix + `]}}`

var errSSHACPHost = errors.New("SSH ACP requires a macOS or Windows host")

func supportsSSHHost(host string) bool { return host == "darwin" || host == "windows" }

// SSH uses the same managed installation as local ACP. The bridge checks the
// required ACP capability at launch, independently of the installed version.
func (m *Manager) sshExecutable() (string, error) {
	if !supportsSSHHost(m.host()) {
		return "", errSSHACPHost
	}
	binary, _, err := m.Executable()
	if err != nil {
		return "", fmt.Errorf("SSH ACP requires a working Antigravity installation: %w", err)
	}
	return binary, nil
}

func (m *Manager) SSHMCPAvailable() bool {
	_, err := m.sshExecutable()
	return err == nil
}

func workspaceToolName(name string) string {
	tool, ok := strings.CutPrefix(name, "mcp_"+sshServerName+"_")
	if ok && sshmcp.WorkspaceTool(tool) {
		return tool
	}
	return ""
}

func coordinatorToolName(name string) string {
	tool, ok := strings.CutPrefix(name, "mcp_"+sshmcp.CoordinatorServerName+"_")
	if ok && sshmcp.CoordinatorTool(tool) {
		return tool
	}
	return ""
}

// memberToolName maps agy's "mcp_botsteam-tools_<tool>" to a member tool.
func memberToolName(name string) string {
	tool, ok := strings.CutPrefix(name, "mcp_"+sshmcp.MemberServerName+"_")
	if ok && sshmcp.MemberTool(tool) {
		return tool
	}
	return ""
}

// The delivery flag now means this Run has the member tool server.
func sshAllowedTool(name string, coordinator bool, delivery ...bool) bool {
	return workspaceToolName(name) != "" || (coordinator && coordinatorToolName(name) != "") || (slices.Contains(delivery, true) && memberToolName(name) != "")
}

func runSSHGuard(input io.Reader, output io.Writer, permits func([]byte, string) bool) error {
	var name string
	const limit = 8 << 20 // includes JSON escaping, file content and AGY hook metadata
	b, err := io.ReadAll(io.LimitReader(input, limit+1))
	allow := err == nil && len(b) <= limit && json.Valid(b) && json.Unmarshal(hookField(hookField(b, "toolCall"), "name"), &name) == nil && permits(b, name)
	if allow {
		_, err = io.WriteString(output, "{\"decision\":\"allow\"}\n")
	} else {
		_, err = io.WriteString(output, "{\"decision\":\"deny\",\"reason\":\"Only the bound BotsTeam SSH MCP tools are permitted.\"}\n")
	}
	return err
}

// AGY can add hook metadata. For authority-bearing fields, reject duplicate
// or case-folded aliases instead of taking encoding/json's last value.
func hookField(b []byte, want string) json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(b))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	var found json.RawMessage
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		var field json.RawMessage
		if err != nil || !ok || d.Decode(&field) != nil {
			return nil
		}
		if strings.EqualFold(key, want) {
			if key != want || found != nil {
				return nil
			}
			found = field
		}
	}
	return found
}

func (m *Manager) globalHooks() string { return filepath.Join(m.profileDir(), "config", "hooks.json") }

// onlySSHGate: the file holds BotsTeam's SSH gate and nothing else.
func onlySSHGate(raw []byte) bool {
	var hooks map[string]json.RawMessage
	if json.Unmarshal(raw, &hooks) != nil || len(hooks) != 1 {
		return false
	}
	_, ok := hooks[sshHookName]
	return ok
}

// clearSSHGate migrates the old account-wide hook before the first user of a
// shared vault starts any process. New SSH Runs never change the global file.
func (m *Manager) clearSSHGate() error {
	p := m.globalHooks()
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("could not reset the Antigravity SSH policy: %w", err)
	}
	var hooks map[string]json.RawMessage
	if json.Unmarshal(raw, &hooks) != nil {
		return nil // never written by BotsTeam (writes are atomic)
	}
	if _, ok := hooks[sshHookName]; !ok {
		return nil
	}
	delete(hooks, sshHookName)
	if len(hooks) == 0 {
		err = os.Remove(p)
	} else if raw, err = json.Marshal(hooks); err == nil {
		err = writeFileAtomic(p, raw)
	}
	if err != nil {
		return fmt.Errorf("could not reset the Antigravity SSH policy: %w", err)
	}
	return nil
}

// Only the application executable and fixed subcommand enter the shell.
// cmd expands percent variables even in quoted paths; reject ambiguous paths.
func sshHookCommand(host, helper string) (string, error) {
	if host == "windows" {
		if helper == "" || strings.ContainsAny(helper, "\x00\r\n\"%!") {
			return "", errors.New("unsafe Windows SSH hook executable path")
		}
		// Group the invocation so cmd /c cannot strip the executable's quotes.
		return `("` + helper + `" ` + runGuardCommand + `) || echo {"decision":"deny"}`, nil
	}
	return "'" + strings.ReplaceAll(helper, "'", "'\\''") + "' " + runGuardCommand + " || printf '%s\\n' '{\"decision\":\"deny\"}'", nil
}

func sshPolicyContents(coordinator bool, delivery ...bool) ([]byte, []byte, error) {
	helper, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	// A mode-neutral hook stays at the stable private SSH CWD across resumes.
	// The actual tool scope is bound to the native session in this Run's temp.
	policy := sshSettings
	if coordinator || slices.Contains(delivery, true) {
		var rules strings.Builder
		rules.WriteString(sshSettingsPrefix)
		if coordinator {
			for _, name := range sshmcp.CoordinatorToolNames() {
				fmt.Fprintf(&rules, `,"mcp(%s/%s)"`, sshmcp.CoordinatorServerName, name)
			}
		}
		if slices.Contains(delivery, true) {
			for _, name := range sshmcp.MemberToolNames() {
				fmt.Fprintf(&rules, `,"mcp(%s/%s)"`, sshmcp.MemberServerName, name)
			}
		}
		policy = rules.String() + `]}}`
	}
	command, err := sshHookCommand(runtime.GOOS, helper)
	if err != nil {
		return nil, nil, err
	}
	hook, err := json.Marshal(map[string]any{sshHookName: map[string]any{"enabled": true, "PreToolUse": []any{map[string]any{"matcher": ".*", "hooks": []any{map[string]string{"type": "command", "command": command}}}}}})
	if err != nil {
		return nil, nil, err
	}
	return hook, []byte(policy), nil
}

func (m *Manager) sshCommandMode(cwd, tmp string, coordinator bool, delivery ...bool) (*exec.Cmd, error) {
	binary, err := m.sshExecutable()
	if err != nil {
		return nil, err
	}
	hook, policy, err := sshPolicyContents(coordinator, delivery...)
	if err != nil {
		return nil, err
	}
	projectHooks := filepath.Join(cwd, ".agents")
	if !privateDir(cwd) || !privateDir(tmp) {
		return nil, errors.New("SSH ACP requires private Run and workspace policy directories")
	}
	if err = safefile.EnsurePrivateDir(projectHooks); err != nil {
		return nil, err
	}
	// Hooks that BotsTeam did not write would also run in SSH; never replace them.
	if _, err = os.Lstat(m.globalHooks()); err == nil {
		return nil, errors.New("the Antigravity account profile has other hooks; SSH ACP will not start")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err = ensureSSHWorkspaceHook(filepath.Join(projectHooks, "hooks.json"), hook); err != nil {
		return nil, err
	}
	settings := filepath.Join(tmp, "ssh-settings.json")
	if err = writeFileAtomic(settings, policy); err != nil {
		return nil, err
	}
	return exec.Command(binary, m.agyArgs([]string{"--settings", settings}, "--cli_dir_name", sshCLIDir)...), nil
}

func sshServer(socket string) (stdioMCPServer, error) {
	return socketServer(socket, sshServerName, sshRelayCommand)
}

func coordinatorServer(socket string) (stdioMCPServer, error) {
	if !privateDir(filepath.Dir(socket)) {
		return stdioMCPServer{}, errors.New("private coordinator socket directory required")
	}
	return socketServer(socket, sshmcp.CoordinatorServerName, coordinatorRelayCommand)
}

func memberServer(socket string) (stdioMCPServer, error) {
	if !privateDir(filepath.Dir(socket)) {
		return stdioMCPServer{}, errors.New("private BotsTeam tools socket directory required")
	}
	return socketServer(socket, sshmcp.MemberServerName, coordinatorRelayCommand)
}

func browserServer(socket string) (stdioMCPServer, error) {
	if !privateDir(filepath.Dir(socket)) {
		return stdioMCPServer{}, errors.New("private Browser socket directory required")
	}
	return socketServer(socket, sshmcp.BrowserServerName, coordinatorRelayCommand)
}

func socketServer(socket, name, relay string) (stdioMCPServer, error) {
	kind := name
	if name == sshServerName {
		kind = "botsteam-ssh-workspace"
	}
	if err := sshmcp.ValidateEndpoint(socket, kind); err != nil {
		return stdioMCPServer{}, err
	}
	helper, err := os.Executable()
	if err != nil {
		return stdioMCPServer{}, err
	}
	args := []string{relay, socket}
	if runtime.GOOS == "windows" {
		args = append(args, kind)
	}
	return stdioMCPServer{Name: name, Command: helper, Args: args, Env: []mcpEnv{}}, nil
}

func sshPermissionTitleMode(title string, coordinator bool, delivery ...bool) bool {
	name, ok := strings.CutPrefix(title, "Run ")
	return ok && sshAllowedTool(name, coordinator, delivery...)
}
