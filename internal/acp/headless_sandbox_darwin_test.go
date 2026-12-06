//go:build darwin

package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in: BOTSTEAM_ACP_BROWSER_ROOT=<dir holding chrome-devtools-mcp-<version>>
// (e.g. <data-dir>/antigravity). Runs the real MCP server and system Chrome
// inside the exact account Seatbelt AGY uses, which is how production launches
// it. Without --no-sandbox every page failed with "main frame too early".
func TestHeadlessBrowserWorksInsideAccountSandbox(t *testing.T) {
	root := os.Getenv("BOTSTEAM_ACP_BROWSER_ROOT")
	if root == "" {
		t.Skip("set BOTSTEAM_ACP_BROWSER_ROOT to run the real headless browser")
	}
	node, err := headlessPrerequisites()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := headlessEntry(filepath.Join(root, "chrome-devtools-mcp-"+headlessVersion))
	if err != nil {
		t.Fatal(err)
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "<title>botsteam-sandbox-ok</title><p>ok</p>")
	}))
	defer page.Close()

	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lease := &accountLease{dir: filepath.Join(base, "runtime", "accounts", "a1")}
	lease.mount = filepath.Join(lease.dir, "mnt")
	home := filepath.Join(lease.mount, "home")
	tmp := filepath.Join(home, "tmp")
	if err = os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	server := headlessMCP(node, entry, tmp)
	args, profile := accountSandboxArgs(lease, home, nil)
	args = append(append(args, "-p", profile, server.Command), server.Args...)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "HOME="+home, "CFFIXED_USER_HOME="+home)
	for _, e := range server.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		// EOF lets the MCP server close Chrome before the temp profile is removed.
		_ = stdin.Close()
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		select {
		case <-exited:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
		}
	}()

	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 1<<20), 8<<20)
	id := 0
	call := func(method string, params any) json.RawMessage {
		id++
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if _, err := stdin.Write(append(raw, '\n')); err != nil {
			t.Fatal(err)
		}
		for lines.Scan() {
			var msg struct {
				ID     int             `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal(lines.Bytes(), &msg) == nil && msg.ID == id {
				if msg.Error != nil {
					t.Fatalf("%s: %s", method, msg.Error)
				}
				return msg.Result
			}
		}
		t.Fatalf("%s: MCP server exited: %v", method, lines.Err())
		return nil
	}
	call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "botsteam-test", "version": "0"}})
	if _, err = stdin.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		tool string
		args map[string]any
	}{{"new_page", map[string]any{"url": page.URL}}, {"list_pages", map[string]any{}}} {
		res := call("tools/call", map[string]any{"name": step.tool, "arguments": step.args})
		var out struct {
			IsError bool `json:"isError"`
		}
		_ = json.Unmarshal(res, &out)
		if out.IsError || !strings.Contains(string(res), "botsteam-sandbox-ok") {
			t.Fatalf("%s inside account sandbox: %s", step.tool, res)
		}
	}
}
