package mcpconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/safefile"
)

func TestPrivateProjectConfigurationCASAndSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	m, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	server := Server{ID: "docs", Type: "stdio", Command: "/usr/bin/true", Env: map[string]string{"TOKEN": "private-fixture"}}
	config, err := m.Save("A", 0, []Server{server})
	if err != nil {
		t.Fatal(err)
	}
	if config.Servers[0].Enabled || config.Servers[0].Env["TOKEN"] != "" {
		t.Fatal("new server enabled or secret exposed")
	}
	if _, _, err := m.Snapshot("A", "/tmp", "", 0); err != nil {
		t.Fatal(err)
	}
	if raw, _, _ := m.Snapshot("B", "/tmp", "", 0); len(raw) != 0 {
		t.Fatal("cross-project server exposed")
	}
	if _, err = m.Save("A", 0, []Server{server}); !errors.Is(err, ErrConflict) {
		t.Fatal("stale save accepted")
	}
	masked, err := m.Get("A")
	if err != nil {
		t.Fatal(err)
	}
	masked.Servers[0].Enabled = true
	if _, err = m.Save("A", 1, masked.Servers); err != nil {
		t.Fatal(err)
	}
	snapshot, ids, err := m.Snapshot("A", "/project", "", 0)
	if err != nil || len(ids) != 1 || !strings.Contains(string(snapshot), "private-fixture") || !strings.Contains(string(snapshot), "/project") {
		t.Fatalf("snapshot %s %v", snapshot, err)
	}
	if _, _, err = m.Snapshot("A", "/project", "docs", 1); !errors.Is(err, ErrConflict) {
		t.Fatal("test accepted stale config")
	}
	st, _ := os.Stat(path)
	if !safefile.PrivateRegular(path, st) {
		t.Fatal("nonprivate configuration")
	}
	masked, _ = m.Get("A")
	masked.Servers[0].Env = map[string]string{}
	if _, err = m.Save("A", 2, masked.Servers); err != nil {
		t.Fatal(err)
	}
	snapshot, _, _ = m.Snapshot("A", "/project", "", 0)
	if strings.Contains(string(snapshot), "private-fixture") {
		t.Fatal("removed secret retained")
	}
	var native map[string]any
	if json.Unmarshal(snapshot, &native) != nil {
		t.Fatal("invalid snapshot")
	}
}
func TestNoCommandResolutionOrAmbiguousIdentity(t *testing.T) {
	for _, server := range []Server{
		{ID: "bad__id", Type: "stdio", Command: "true"},
		{ID: "safe", Type: "stdio", Command: "true", Env: map[string]string{"TOKEN": "!read-secret"}},
		{ID: "safe", Type: "stdio", Command: "true", Env: map[string]string{"TOKEN": "${PRIVATE}"}},
		{ID: "safe", Type: "stdio", Command: "true", Env: map[string]string{"BOTSTEAM_RUN_TOKEN": "bad"}},
		{ID: "safe", Type: "http", URL: "https://user:secret@example.com/mcp"},
		{ID: "safe", Type: "http", URL: "https://example.com/mcp?token=secret"},
	} {
		if validate([]Server{server}) == nil {
			t.Fatalf("unsafe config accepted: %s", server.ID)
		}
	}
}
