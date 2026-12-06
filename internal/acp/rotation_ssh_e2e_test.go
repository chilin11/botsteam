package acp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/acp"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/sshmcp"
)

// No SSH daemon, encrypted volumes, keychain, npm or vendor binary. Only the
// workspace service and sign-in evidence are synthetic; the account registry,
// launch arguments, lifecycle, ACP RPC and run-bound MCP sockets are real.
func seedRotationSignIn(t *testing.T, accountDir, email string) {
	t.Helper()
	dir := filepath.Join(accountDir, "test-home", "profile", "antigravity-acp")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture-account"), []byte(email), 0600); err != nil {
		t.Fatal(err)
	}
}

type rotationWorkspace struct {
	remotessh.WorkspaceIO // unexpected operations must not silently succeed
	ref                   remotessh.WorkspaceRef
}

func (w rotationWorkspace) Ref() remotessh.WorkspaceRef                           { return w.ref }
func (rotationWorkspace) Close() error                                            { return nil }
func (rotationWorkspace) Rules(context.Context) ([]remotessh.RuleSnapshot, error) { return nil, nil }

func rotationRuntime(t *testing.T, dir string) func(string) {
	t.Helper()
	bin := filepath.Join(dir, "antigravity", "versions", "1.5.18", "agy")
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	// Both launch paths must read the marker at the same --gemini-dir /
	// --app-data-dir under the selected HOME. Only SSH gets private policy.
	const script = `#!/bin/sh
set -eu
if [ "$1" = --settings ]; then
  settings=$2
  shift 2
  [ "$6" = --disable-telemetry ] && [ "$7" = --cli_dir_name ] && [ "$8" = botsteam-ssh ] && [ "$settings" = "$TMPDIR/ssh-settings.json" ] || exit 1
  [ -s "$settings" ] && [ ! -e "$3/config/hooks.json" ] && [ -s .agents/hooks.json ] || exit 1
  [ "$BOTSTEAM_ACP_SSH_BINDING" = "$TMPDIR/ssh-session.json" ] || exit 1
  export ACPTEST_FILE_ONLY_MCP=1
else
  [ "$#" = 6 ] && [ "$6" = --disable-telemetry ] && [ ! -e "$3/config/hooks.json" ] || exit 1
fi
[ "$1" = acp ] && [ "$2" = --gemini-dir ] && [ "$3" = "$HOME/profile" ] || exit 1
[ "$4" = --app-data-dir ] && [ "$5" = antigravity-acp ] || exit 1
[ -z "${GOOGLE_API_KEY:-}" ] && [ -z "${BOTSTEAM_RUN_TOKEN:-}" ] || exit 1
export ACPTEST_FAKE_AGENT=1
identity=$(/bin/cat "$3/$5/fixture-account")
export ACPTEST_FAKE_LOG="$ACPTEST_ROOT/$identity"
export ACPTEST_QUOTA_HOME="$(/bin/cat "$ACPTEST_ROOT/limit")"
exec "$ACPTEST_BIN" '-test.run=^TestFakeAgent$'
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	record, _ := json.Marshal(map[string]any{"version": "1.5.18", "path": "agy", "bytes": len(script)})
	if err := os.WriteFile(filepath.Join(dir, "antigravity", "active.json"), record, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ACPTEST_ROOT", dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ACPTEST_BIN", exe)
	t.Setenv("GOOGLE_API_KEY", "fixture-only")
	t.Setenv("BOTSTEAM_RUN_TOKEN", "fixture-only")
	t.Setenv("PATH", t.TempDir()) // never discover a real node/npm in the local path
	return func(id string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "limit"), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func configureRotationSSH(project *core.Project, opts *engine.Options, m *acp.Manager) {
	cwd := project.RootPath
	project.RootPath = ""
	project.Workspace = &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture-host", OS: "linux", Arch: "amd64", PathFlavor: "posix", CanonicalRoot: "/fixture/project", RootIdentity: "fixture-root"}
	opts.RemoteWorkspace = func(_ context.Context, ref *core.WorkspaceRef) (remotessh.WorkspaceIO, error) {
		return rotationWorkspace{ref: remotessh.WorkspaceRef{AuthorityID: ref.AuthorityID, CanonicalRoot: ref.CanonicalRoot, RootIdentity: ref.RootIdentity}}, nil
	}
	opts.SSHMCPAvailable = m.SSHMCPAvailable
	var lastSocket string // sequential runs on this fixture's engine
	opts.PrepareRun = func(ctx context.Context, _ *core.Task, _ *core.Project, emp *core.Employee, run string) (engine.RunSetup, error) {
		if lastSocket != "" {
			if _, err := os.Stat(lastSocket); !errors.Is(err, os.ErrNotExist) {
				return engine.RunSetup{}, errors.New("previous run's socket still present")
			}
		}
		allow := sshmcp.Allow{Files: core.AllowsToolCapability(emp.ToolCapabilities, "files"), Shell: core.AllowsToolCapability(emp.ToolCapabilities, "shell")}
		socket, close, err := sshmcp.Host(ctx, allow, func(context.Context, string, json.RawMessage) (any, error) {
			return nil, errors.New("unexpected fixture tool call")
		})
		if err != nil {
			return engine.RunSetup{}, err
		}
		lastSocket = socket
		return engine.RunSetup{WorkDir: cwd, RemoteEpoch: run, Cleanup: close, CleanupProof: func(context.Context) (json.RawMessage, error) {
			close()
			return json.RawMessage(`{"cleanup":"confirmed"}`), nil
		}, ClientFactory: func(cfg piruntime.Config) (*piruntime.Client, error) {
			cfg.ACPRemoteSocket = socket
			cfg.Env = nil
			return piruntime.NewClient(cfg)
		}}, nil
	}
}

func assertSSHRotationSession(t *testing.T, dir, email, method string) string {
	t.Helper()
	prefix := filepath.Join(dir, email)
	raw, err := os.ReadFile(prefix + "." + method)
	if err != nil {
		t.Fatal(err)
	}
	_, params, ok := bytes.Cut(raw, []byte{'\n'})
	var session struct {
		Servers []struct {
			Name string
			Args []string
		} `json:"mcpServers"`
		SessionID string `json:"sessionId"`
	}
	if !ok || json.Unmarshal(params, &session) != nil || len(session.Servers) != 1 || session.Servers[0].Name != "botsteam-ssh" || len(session.Servers[0].Args) != 2 || session.Servers[0].Args[0] != "ssh-mcp-stdio" || !bytes.Contains(params, []byte("ssh_read")) || bytes.Contains(params, []byte("ssh_command")) {
		t.Fatalf("unexpected %s tools or policy: %s", method, params)
	}
	if (method == "session_resume") != (session.SessionID == "sess-1") {
		t.Fatalf("%s session ID: %q", method, session.SessionID)
	}
	socket := session.Servers[0].Args[1]
	if _, err = os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale MCP socket: %s (%v)", socket, err)
	}
	closed, err := os.ReadFile(prefix + ".session_close")
	if err != nil || !strings.Contains(string(closed), `"sess-1"`) {
		t.Fatalf("missing session close: %s (%v)", closed, err)
	}
	return socket
}
