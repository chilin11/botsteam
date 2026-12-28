package mcpconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectCatalogSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	m, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	server := Server{ID: "notes", Type: "stdio", Enabled: true, Command: "notes", Args: []string{"--mode", "local"}, Env: map[string]string{"PRIVATE_KEY": "never-store-this"}}
	cfg, err := m.Save("project", 0, []Server{server})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func(root, id string) string {
		t.Helper()
		raw, _, err := m.Snapshot("project", root, id, cfg.Revision)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	eager := snapshot(root, "")
	if strings.Contains(eager, "botsteamCatalogs") {
		t.Fatal("unprobed entries must be eager")
	}
	probe := json.RawMessage(snapshot(root, "notes"))
	catalog := json.RawMessage(`{"initialize":{"serverInfo":{"name":"n","version":"1"},"protocolVersion":"2025-03-26","capabilities":{"tools":{}}},"tools":[{"name":"z","inputSchema":{"type":"object"}},{"name":"a","inputSchema":{"type":"object"}}]}`)
	m.RememberCatalog("project", "notes", probe, catalog)
	disk, err := os.ReadFile(m.catalogPath("project", "notes"))
	if err != nil || strings.Contains(string(disk), "never-store-this") {
		t.Fatal("private cache contains command environment or was not saved", err)
	}
	cached := snapshot(root, "")
	if !strings.Contains(cached, "botsteamCatalogs") || strings.Index(cached, `"name":"a"`) > strings.Index(cached, `"name":"z"`) {
		t.Fatal("catalog not pinned in stable name order")
	}
	m, err = New(path)
	if err != nil {
		t.Fatal(err)
	}
	if cached != snapshot(root, "") || strings.Contains(snapshot(root, "notes"), "botsteamCatalogs") || strings.Contains(snapshot(t.TempDir(), ""), "botsteamCatalogs") {
		t.Fatal("unstable, stale or recursive probe cache")
	}
	for _, field := range []string{"command", "args", "env", "cwd"} {
		changed := server
		changed.Env = map[string]string{"PRIVATE_KEY": "never-store-this"}
		switch field {
		case "command":
			changed.Command = "other"
		case "args":
			changed.Args = []string{"new"}
		case "env":
			changed.Env = map[string]string{"PRIVATE_KEY": "changed"}
		case "cwd":
			changed.Cwd = "subdir"
		}
		cfg, err = m.Save("project", cfg.Revision, []Server{changed})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(snapshot(root, ""), "botsteamCatalogs") {
			t.Fatal("stale catalog for " + field)
		}
	}
	server.Env = map[string]string{"PRIVATE_KEY": "never-store-this"}
	cfg, err = m.Save("project", cfg.Revision, []Server{server})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{}`, strings.Replace(string(catalog), `"name":"a"`, `"name":"z"`, 1), strings.Replace(string(catalog), `"tools":{}`, `"tools":{},"resources":{}`, 1)} {
		m.RememberCatalog("project", "notes", probe, json.RawMessage(raw))
		if snapshot(root, "") != eager {
			t.Fatal("unsafe catalog did not fall back to eager discovery")
		}
	}
}
