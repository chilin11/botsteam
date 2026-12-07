package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/browserhost"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/sshmcp"
)

// A local ACP Run gets the Browser panel endpoint only while the desktop host
// is online, the app origin is known and the role allows Browser; otherwise
// agy keeps its headless browser. Calls are fenced to the live engine Run.
func TestLocalACPRunDrivesBrowserPanelOnlyWhenAvailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix socket")
	}
	srv, db, _ := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	root, dir := t.TempDir(), t.TempDir()
	broker := permissions.New(time.Second, nil)
	host := browserhost.New(strings.Repeat("h", 40))
	p := &core.Project{ID: "proj_botsteam", RootPath: root, Mode: core.ModeLeader}
	emp := &core.Employee{ID: "bot_frontend", ProviderID: core.ACPProviderID}
	task := &core.Task{ID: "solo", ProjectID: p.ID, Title: "Chat", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect}
	prepare := func(base string) string {
		t.Helper()
		srv.ConfigureServices(api.Services{DataDir: dir, Permissions: broker, Browser: host, AppBaseURL: base})
		setup, err := srv.PrepareLocalACPRun(ctx, task, p, emp, "run-1")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if setup.Cleanup != nil {
				setup.Cleanup()
			}
		})
		return setup.ACPBrowserSocket
	}
	if prepare("http://127.0.0.1:8080") != "" {
		t.Fatal("offline Browser host was bound")
	}
	pollCtx, stopPoll := context.WithCancel(ctx)
	defer stopPoll()
	go host.Poll(pollCtx)
	for deadline := time.Now().Add(5 * time.Second); !host.Available(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("test host never came online")
		}
	}
	if prepare("") != "" {
		t.Fatal("bound without a known app origin")
	}
	socket := prepare("http://127.0.0.1:8080")
	if socket == "" {
		t.Fatal("online Browser host was not bound")
	}
	var req, resp bytes.Buffer
	enc := json.NewEncoder(&req)
	enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "Browser", "arguments": map[string]any{"action": "navigate", "url": "https://example.org"}}})
	if err := sshmcp.Relay(socket, &req, &resp); err != nil {
		t.Fatal(err)
	}
	out := resp.String()
	if !strings.Contains(out, `"name":"Browser"`) || !strings.Contains(out, `"name":"BrowserPreview"`) {
		t.Fatalf("catalog: %s", out)
	}
	// No live engine Run here: the fence refuses before any host command.
	if !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "no longer active") {
		t.Fatalf("inactive Run reached the Browser: %s", out)
	}
	emp.ToolCapabilities = []string{"files", "shell"}
	if prepare("http://127.0.0.1:8080") != "" {
		t.Fatal("bound for a role without Browser")
	}
	emp.ToolCapabilities = nil
	if _, err := os.Stat(socket); err != nil {
		t.Fatal("socket closed before its Run cleanup", err)
	}
}
