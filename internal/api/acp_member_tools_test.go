package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/mcpconfig"
	"botsteam/internal/sshmcp"
)

// Every local ACP Run gets BotsTeam's member tools and the project's MCP
// servers; a read-only Run keeps the tools but no project MCP (as for Pi).
func TestLocalACPRunGetsMemberToolsAndProjectMCP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix socket")
	}
	srv, db, _ := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	root, dir := t.TempDir(), t.TempDir()
	manager, err := mcpconfig.New(filepath.Join(dir, "private", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	project := "proj_botsteam"
	if _, err := manager.Save(project, 0, []mcpconfig.Server{{ID: "notes", Type: "stdio", Enabled: true, Command: "notes-mcp", Args: []string{"--root", "${workspaceFolder}"}}}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{DataDir: dir, MCP: manager})
	p := &core.Project{ID: project, RootPath: root, Mode: core.ModeLeader}
	emp := &core.Employee{ID: "bot_frontend", ProviderID: core.ACPProviderID}
	for _, readOnly := range []bool{false, true} {
		task := &core.Task{ID: "solo", ProjectID: project, Title: "Chat", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, ReadOnly: readOnly}
		setup, err := srv.PrepareLocalACPRun(ctx, task, p, emp, "run-1")
		if err != nil || setup.ACPDeliverySocket == "" {
			t.Fatal("member tools missing for a direct ACP chat", err)
		}
		if readOnly != (len(setup.MCPSnapshot) == 0) {
			t.Fatalf("read-only=%v project MCP=%s", readOnly, setup.MCPSnapshot)
		}
		if !readOnly && !strings.Contains(string(setup.MCPSnapshot), `"notes"`) {
			t.Fatalf("project MCP snapshot=%s", setup.MCPSnapshot)
		}
		for _, tool := range []string{"memory_search", "memory_list"} {
			args := map[string]any{"query": "deploy"}
			if tool == "memory_list" {
				args = map[string]any{"limit": 1}
			}
			var req, resp bytes.Buffer
			json.NewEncoder(&req).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
			if err := sshmcp.Relay(setup.ACPDeliverySocket, &req, &resp); err != nil {
				t.Fatal(err)
			}
			// No live engine Run here: the fence refuses rather than reading memory.
			if !strings.Contains(resp.String(), `"isError":true`) || !strings.Contains(resp.String(), "no longer active") {
				t.Fatalf("inactive Run must not reach memory: %s", resp.String())
			}
		}
		setup.Cleanup()
	}
}
