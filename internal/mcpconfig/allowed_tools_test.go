package mcpconfig

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestToolFilterValidationAndProbe(t *testing.T) {
	m, err := New(filepath.Join(t.TempDir(), "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := Server{ID: "nav", Type: "stdio", Command: "gopls", Args: []string{"mcp"}, Cwd: "${workspaceFolder}", Exposure: "deferred"}
	for _, bad := range [][]string{{"a", "a"}, {""}, {"*"}, {"a/b"}, {strings.Repeat("a", 129)}, make([]string, 129)} {
		s.AllowedTools = bad
		if _, err = m.Save("p", 0, []Server{s}); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	s.AllowedTools = []string{"go_symbol_references"}
	saved, err := m.Save("p", 0, []Server{s})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _, err := m.Snapshot("p", "/root", "", 0); err != nil || len(raw) != 0 {
		t.Fatalf("disabled preset leaked into Run: %s %v", raw, err)
	}
	raw, _, err := m.Snapshot("p", "/root", "nav", saved.Revision)
	if err != nil || !strings.Contains(string(raw), `"botsteamAllowedTools":{"nav":["go_symbol_references"]}`) {
		t.Fatalf("no filter in probe: %s %v", raw, err)
	}
	s.AllowedTools = nil
	saved, err = m.Save("p", saved.Revision, []Server{s})
	if err != nil || len(saved.Servers[0].AllowedTools) != 1 {
		t.Fatalf("legacy save lost restrictions: %v", err)
	}
	s.AllowedTools = []string{}
	saved, err = m.Save("p", saved.Revision, []Server{s})
	if err != nil || len(saved.Servers[0].AllowedTools) != 0 {
		t.Fatalf("explicit clear failed: %v", err)
	}
}
