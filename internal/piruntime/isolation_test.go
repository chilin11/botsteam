package piruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateRunSnapshots(t *testing.T) {
	source := t.TempDir()
	for _, name := range []string{"models.json", "settings.json", "auth.json"} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(`{"fixture":"v1"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"sessions", "skills", "extensions"} {
		if err := os.Mkdir(filepath.Join(source, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(source, "AGENTS.md"), []byte("UNRELATED_PRIVATE_INSTRUCTION"), 0600); err != nil {
		t.Fatal(err)
	}
	extension := filepath.Join(t.TempDir(), "control.ts")
	if err := os.WriteFile(extension, []byte("export default function() {}"), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"fixture": "v1"}
	a, err := NewClient(Config{AgentDir: source, ExtensionPath: extension, SystemPrompt: "FIXED ROLE", Env: env})
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewClient(Config{AgentDir: source, ExtensionPath: extension, SystemPrompt: "FIXED ROLE"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	defer b.Close()
	if a.cfg.AgentDir == b.cfg.AgentDir || a.cfg.AgentDir == source {
		t.Fatal("clients share writable configuration")
	}
	for _, c := range []*Client{a, b} {
		st, err := os.Stat(c.cfg.AgentDir)
		if err != nil || st.Mode().Perm() != 0700 {
			t.Fatalf("private directory permissions: %v %v", st, err)
		}
		for _, name := range []string{"models.json", "settings.json", "auth.json", "control.ts"} {
			st, err := os.Stat(filepath.Join(c.cfg.AgentDir, name))
			if err != nil || st.Mode().Perm() != 0600 {
				t.Fatalf("private file %s: %v %v", name, st, err)
			}
		}
		for _, name := range []string{"AGENTS.md", "sessions", "skills", "extensions"} {
			if _, err := os.Stat(filepath.Join(c.cfg.AgentDir, name)); !os.IsNotExist(err) {
				t.Fatalf("unselected resource inherited: %s", name)
			}
		}
	}
	env["fixture"] = "v2"
	if a.cfg.Env["fixture"] != "v1" {
		t.Fatal("caller can mutate run environment")
	}
	if err := os.WriteFile(filepath.Join(source, "settings.json"), []byte(`{"fixture":"v2"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extension, []byte("throw new Error('changed')"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*Client{a, b} {
		raw, err := os.ReadFile(filepath.Join(c.cfg.AgentDir, "settings.json"))
		if err != nil || string(raw) != `{"fixture":"v1"}` {
			t.Fatal("run settings changed with source")
		}
		raw, err = os.ReadFile(c.cfg.ExtensionPath)
		if err != nil || string(raw) != "export default function() {}" {
			t.Fatal("extension was not frozen")
		}
	}
	if err := os.WriteFile(filepath.Join(a.cfg.AgentDir, "settings.json"), []byte(`{"run":"A only"}`), 0600); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(b.cfg.AgentDir, "settings.json"))
	if string(raw) != `{"fixture":"v1"}` {
		t.Fatal("run A contaminated run B")
	}
	aDir := a.cfg.AgentDir
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(aDir); !os.IsNotExist(err) {
		t.Fatal("private snapshot retained after close")
	}
}

func TestConfigSnapshotFailsClosed(t *testing.T) {
	for _, fixture := range []string{"invalid-json", "symlink", "oversize"} {
		t.Run(fixture, func(t *testing.T) {
			source := t.TempDir()
			path := filepath.Join(source, "models.json")
			switch fixture {
			case "invalid-json":
				if err := os.WriteFile(path, []byte("secret invalid config"), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), path); err != nil {
					t.Fatal(err)
				}
			case "oversize":
				if err := os.WriteFile(path, []byte(strings.Repeat(" ", maxConfigBytes+1)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			c, err := NewClient(Config{AgentDir: source})
			if err == nil {
				c.Close()
				t.Fatal("invalid selected config accepted")
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), source) {
				t.Fatal("private config leaked in error")
			}
		})
	}
}

func TestLegacyProjectInstructionsAreNotAutoMigrated(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, ".pi", "commands")
	if err := os.MkdirAll(old, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(old, "fixture.md")
	if err := os.WriteFile(path, []byte("must stay in place"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(Config{PiPath: "/unneeded/pi", WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "explicit user-managed migration") {
		t.Fatalf("legacy project migration not fenced: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "must stay in place" {
		t.Fatal("legacy instructions changed")
	}
	if _, err := os.Stat(filepath.Join(root, ".pi", "prompts")); !os.IsNotExist(err) {
		t.Fatal("automatic prompts migration occurred")
	}
}

func TestPrivateCompactionOverridePreservesSourceAndUnknownSettings(t *testing.T) {
	source := t.TempDir()
	path := filepath.Join(source, "settings.json")
	original := `{"unknown":{"retain":true},"compaction":{"enabled":true,"reserveTokens":3210}}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	enabled := false
	client, err := NewClient(Config{AgentDir: source, AutoCompaction: &enabled})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	enabled = true
	raw, err := os.ReadFile(filepath.Join(client.cfg.AgentDir, "settings.json"))
	if err != nil || !strings.Contains(string(raw), `"enabled":false`) || !strings.Contains(string(raw), `"reserveTokens":3210`) || !strings.Contains(string(raw), `"retain":true`) {
		t.Fatalf("override lost settings: %s %v", raw, err)
	}
	if *client.cfg.AutoCompaction {
		t.Fatal("caller mutated frozen override")
	}
	raw, err = os.ReadFile(path)
	if err != nil || string(raw) != original {
		t.Fatal("source configuration changed")
	}
	info, err := os.Stat(filepath.Join(client.cfg.AgentDir, "settings.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("snapshot is not private")
	}
}
