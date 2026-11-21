//go:build linux || darwin

// Real-server interoperability: official @modelcontextprotocol/server-everything
// over stdio, Streamable HTTP and legacy SSE through the bundled Pi probe.
// Needs npx and network/npm cache, so it only runs with BOTSTEAM_MCP_INTEROP=1.
package piruntime_test

import (
	"botsteam/internal/mcpconfig"
	"botsteam/internal/piruntime"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const everything = "@modelcontextprotocol/server-everything"

func interopSetup(t *testing.T) (pi, extension, npx string) {
	t.Helper()
	if os.Getenv("BOTSTEAM_MCP_INTEROP") != "1" {
		t.Skip("set BOTSTEAM_MCP_INTEROP=1 to run real MCP server interop (npx)")
	}
	pi = piruntime.ResolvePiPath()
	if _, err := os.Stat(pi); err != nil {
		t.Skip("standalone Pi unavailable")
	}
	extension, _ = filepath.Abs("../../resources/extensions/control.ts")
	npx, err := exec.LookPath("npx")
	if err != nil {
		npx = "/opt/homebrew/bin/npx"
	}
	return pi, extension, npx
}
func probeOne(t *testing.T, pi, extension, id string, entry map[string]any) piruntime.MCPProbeServer {
	t.Helper()
	entry["enabled"], entry["exposure"] = true, "direct"
	if entry["timeout"] == nil {
		entry["timeout"] = 20
	}
	snapshot, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{id: entry}, "autoEnableCodemode": false})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	result, err := piruntime.ProbeMCP(ctx, pi, extension, snapshot)
	if err != nil || len(result.Servers) != 1 {
		t.Fatalf("%s probe: %+v %v", id, result, err)
	}
	t.Logf("%s: %s tools=%d reason=%q", id, result.Servers[0].State, len(result.Servers[0].Tools), result.Servers[0].Reason)
	return result.Servers[0]
}
func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
func startEverything(t *testing.T, npx, mode string, port int) {
	t.Helper()
	cmd := exec.Command(npx, "-y", everything, mode)
	cmd.Env = append(os.Environ(), fmt.Sprintf("PORT=%d", port))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			c.Close()
			return
		}
	}
	t.Fatalf("%s server did not listen", mode)
}

func TestMCPInteropEverything(t *testing.T) {
	pi, extension, npx := interopSetup(t)
	home, _ := os.UserHomeDir()
	t.Run("stdio", func(t *testing.T) {
		s := probeOne(t, pi, extension, "everything", map[string]any{"type": "stdio", "command": npx, "args": []string{"-y", everything}, "cwd": t.TempDir(), "env": map[string]string{}})
		if s.State != "connected" || len(s.Tools) < 10 {
			t.Fatalf("stdio: %+v", s)
		}
	})
	t.Run("tilde_command_via_settings_snapshot", func(t *testing.T) {
		// Saved as "~/..." in settings; mcpconfig expands it for the shell-less transport.
		dir, err := os.MkdirTemp(home, ".botsteam-mcp-tilde-")
		if err != nil {
			t.Skip("home not writable")
		}
		defer os.RemoveAll(dir)
		_ = os.WriteFile(filepath.Join(dir, "everything.sh"), []byte("#!/bin/sh\nexec \""+npx+"\" -y "+everything+" \"$@\"\n"), 0700)
		manager, err := mcpconfig.New(filepath.Join(t.TempDir(), "mcp.json"))
		if err != nil {
			t.Fatal(err)
		}
		tilde := "~/" + filepath.Base(dir) + "/everything.sh"
		if _, err = manager.Save("P", 0, []mcpconfig.Server{{ID: "tilde", Type: "stdio", Command: tilde, Args: []string{"stdio"}, Cwd: "~/" + filepath.Base(dir), Timeout: 20}}); err != nil {
			t.Fatal(err)
		}
		snapshot, _, err := manager.Snapshot("P", t.TempDir(), "tilde", 1)
		if err != nil || strings.Contains(string(snapshot), "~/") {
			t.Fatalf("tilde snapshot %s %v", snapshot, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		result, err := piruntime.ProbeMCP(ctx, pi, extension, snapshot)
		if err != nil || result.Servers[0].State != "connected" {
			t.Fatalf("tilde: %+v %v", result, err)
		}
	})
	t.Run("missing_command", func(t *testing.T) {
		s := probeOne(t, pi, extension, "missing", map[string]any{"type": "stdio", "command": "botsteam-no-such-mcp-command", "cwd": t.TempDir(), "env": map[string]string{"TOKEN": "missing-secret-value"}})
		if s.State != "unavailable" || !strings.Contains(s.Reason, "Command not found") || strings.Contains(s.Reason, "missing-secret-value") {
			t.Fatalf("missing: %+v", s)
		}
	})
	t.Run("streamable_http", func(t *testing.T) {
		port := freePort(t)
		startEverything(t, npx, "streamableHttp", port)
		s := probeOne(t, pi, extension, "remote", map[string]any{"type": "http", "url": fmt.Sprintf("http://127.0.0.1:%d/mcp", port), "headers": map[string]string{"X-Api-Key": "header-secret-value"}})
		if s.State != "connected" || len(s.Tools) < 10 {
			t.Fatalf("http: %+v", s)
		}
	})
	t.Run("legacy_sse", func(t *testing.T) {
		port := freePort(t)
		startEverything(t, npx, "sse", port)
		s := probeOne(t, pi, extension, "legacy", map[string]any{"type": "http", "url": fmt.Sprintf("http://127.0.0.1:%d/sse", port), "timeout": 5})
		if s.State != "unavailable" || !strings.Contains(s.Reason, "Legacy SSE") {
			t.Fatalf("sse: %+v", s)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		port := freePort(t)
		s := probeOne(t, pi, extension, "down", map[string]any{"type": "http", "url": fmt.Sprintf("http://127.0.0.1:%d/mcp?apiKey=query-secret-value", port), "timeout": 3})
		if s.State != "unavailable" || s.Reason == "" || strings.Contains(s.Reason, "query-secret-value") {
			t.Fatalf("down: %+v", s)
		}
	})
}
