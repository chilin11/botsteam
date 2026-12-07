package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/api"
	"botsteam/internal/engine"
	"botsteam/internal/mcpconfig"
	"botsteam/internal/store"
)

// /api/mcp keeps the original project request/response fields and adds the
// global scope, per-project overrides, query secrets and sign-in actions.
func TestMCPAPIGlobalScopeOverridesAndActions(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	_ = os.MkdirAll(root, 0700)
	s, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	project, _ := s.GetProject(ctx, "proj_botsteam")
	project.RootPath = root
	if err = s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	eng := engine.NewEngine(s, engine.Options{AgentDir: filepath.Join(dir, "agent")})
	defer eng.Close(ctx)
	manager, err := mcpconfig.New(filepath.Join(dir, "private", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(s, eng, nil, dir)
	srv.ConfigureServices(api.Services{DataDir: dir, MCP: manager, PiPath: "/nonexistent/pi"})
	call := func(method, path string, body any) (int, map[string]any, string) {
		t.Helper()
		var reader *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
		}
		r := httptest.NewRequest(method, path, reader)
		r.RemoteAddr, r.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		r.Header.Set("Authorization", "Bearer "+srv.LoginToken())
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out, w.Body.String()
	}
	code, out, _ := call("GET", "/api/mcp?scope=global", nil)
	if code != 200 || out["revision"] != float64(0) {
		t.Fatalf("empty global %d %v", code, out)
	}
	global := []map[string]any{
		{"id": "search", "type": "http", "enabled": true, "url": "https://search.example.com/mcp", "query": map[string]string{"apiKey": "q-secret-123"}, "timeout": 90, "exposure": "deferred"},
		{"id": "shared", "type": "stdio", "enabled": false, "command": "~/bin/tool", "args": []string{"${workspaceFolder}"}},
	}
	code, out, body := call("POST", "/api/mcp", map[string]any{"scope": "global", "revision": 0, "servers": global})
	if code != 200 || strings.Contains(body, "q-secret-123") || out["revision"] != float64(1) {
		t.Fatalf("save global %d %s", code, body)
	}
	// Old project request shape still works and returns revision/servers plus inherited globals.
	code, out, body = call("POST", "/api/mcp", map[string]any{"project_id": project.ID, "revision": 0, "servers": []any{}})
	if code != 200 || out["revision"] != float64(1) || out["servers"] == nil || out["global"] == nil || strings.Contains(body, "q-secret-123") {
		t.Fatalf("legacy project save %d %s", code, body)
	}
	code, _, body = call("POST", "/api/mcp", map[string]any{"project_id": project.ID, "revision": 1, "servers": []any{}, "global_enabled": map[string]bool{"search": false, "shared": true}})
	if code != 200 || !strings.Contains(body, `"global_enabled":{"search":false,"shared":true}`) {
		t.Fatalf("overrides %d %s", code, body)
	}
	if _, ids, _ := manager.Snapshot(project.ID, root, "", 0); strings.Join(ids, ",") != "shared" {
		t.Fatalf("effective servers %v", ids)
	}
	// Blank query value on re-save keeps the stored secret.
	code, out, _ = call("GET", "/api/mcp?scope=global", nil)
	servers := out["servers"]
	if code != 200 {
		t.Fatal(code)
	}
	if code, _, body = call("POST", "/api/mcp", map[string]any{"scope": "global", "revision": 1, "servers": servers}); code != 200 {
		t.Fatalf("resave %d %s", code, body)
	}
	raw, _, _ := manager.Snapshot("other_project", root, "", 0)
	if !strings.Contains(string(raw), "apiKey=q-secret-123") {
		t.Fatalf("query secret lost: %s", raw)
	}
	if code, _, _ = call("POST", "/api/mcp", map[string]any{"scope": "global", "revision": 1, "servers": servers}); code != 409 {
		t.Fatalf("stale global save: %d", code)
	}
	// Actions: sign-out of an OAuth-capable server; sign-in refuses bearer servers.
	code, out, body = call("POST", "/api/mcp/test", map[string]any{"scope": "global", "server_id": "search", "revision": 2, "confirm": true, "action": "signout"})
	if code != 200 || out["signed_in"] != false || out["removed"] != false {
		t.Fatalf("signout %d %s", code, body)
	}
	if code, _, body = call("POST", "/api/mcp/test", map[string]any{"scope": "global", "server_id": "search", "revision": 2, "action": "signin"}); code != 400 {
		t.Fatalf("unconfirmed sign-in %d %s", code, body)
	}
	code, _, body = call("POST", "/api/mcp", map[string]any{"project_id": project.ID, "revision": 2, "servers": []map[string]any{{"id": "bearer", "type": "http", "url": "https://x.example.com/mcp", "headers": map[string]string{"Authorization": "Bearer tok-secret"}}}})
	if code != 200 || strings.Contains(body, "tok-secret") {
		t.Fatalf("bearer save %d %s", code, body)
	}
	if code, _, body = call("POST", "/api/mcp/test", map[string]any{"project_id": project.ID, "server_id": "bearer", "revision": 3, "confirm": true, "action": "signin"}); code != 400 || !strings.Contains(body, "Authorization") {
		t.Fatalf("bearer sign-in %d %s", code, body)
	}
	if code, _, _ = call("POST", "/api/mcp/test", map[string]any{"project_id": project.ID, "server_id": "bearer", "revision": 3, "confirm": true, "action": "explode"}); code != 400 {
		t.Fatalf("unknown action %d", code)
	}
	// Global test without a project cannot resolve ${workspaceFolder}.
	if code, _, body = call("POST", "/api/mcp/test", map[string]any{"scope": "global", "server_id": "shared", "revision": 2, "confirm": true}); code != 400 || !strings.Contains(body, "workspaceFolder") {
		t.Fatalf("global test without root %d %s", code, body)
	}
	if code, _, _ = call("GET", "/api/mcp", nil); code != 404 {
		t.Fatalf("project scope without id %d", code)
	}
	// An imported file can exceed the save limit. The project status remains
	// readable without building/dialling a Run and exposes the actual selection.
	var imported mcpconfig.Config
	for i := 32; i >= 0; i-- {
		imported.Servers = append(imported.Servers, mcpconfig.Server{ID: fmt.Sprintf("p%02d", i), Type: "stdio", Command: "tool", Enabled: true})
	}
	raw, _ = json.Marshal(map[string]mcpconfig.Config{project.ID: imported})
	if err := os.WriteFile(filepath.Join(dir, "private", "mcp.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	code, out, body = call("GET", "/api/mcp?project_id="+project.ID, nil)
	selected, ok := out["selected_ids"].([]any)
	if code != 200 || !ok || len(selected) != 32 || selected[0] != "p00" || selected[31] != "p31" || !strings.Contains(body, `"skipped":[{"id":"p32","reason":"run_server_limit"}]`) {
		t.Fatalf("project run limit status %d %s", code, body)
	}
}
