package piruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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
		if err != nil || !st.IsDir() || (runtime.GOOS != "windows" && st.Mode().Perm() != 0700) {
			t.Fatalf("private directory permissions: %v %v", st, err)
		}
		for _, name := range []string{"models.json", "settings.json", "auth.json", "control.ts"} {
			st, err := os.Stat(filepath.Join(c.cfg.AgentDir, name))
			if err != nil || !st.Mode().IsRegular() || (runtime.GOOS != "windows" && st.Mode().Perm() != 0600) {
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
		if err != nil || string(raw) != `{"cacheWarming":"off","fixture":"v1"}` {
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
	if string(raw) != `{"cacheWarming":"off","fixture":"v1"}` {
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

func TestControlExtensionModulesAreSnapshottedWithoutUnlistedSiblings(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	entry := filepath.Join(source, "control.ts")
	module := filepath.Join(source, "control-mcp.ts")
	for path, value := range map[string]string{entry: `import "./control-mcp.ts"; export default function() {}`, module: `export const revision = 1;`, filepath.Join(source, "untrusted.ts"): `throw new Error("must not load");`} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := snapshotExtension(entry, target); err != nil || got != filepath.Join(target, "control.ts") {
		t.Fatalf("bundle snapshot: %q %v", got, err)
	}
	if err := os.WriteFile(module, []byte(`export const revision = 2;`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(target, "control-mcp.ts")); err != nil || !strings.Contains(string(got), "revision = 1") {
		t.Fatal("module not frozen", err)
	}
	if _, err := os.Stat(filepath.Join(target, "untrusted.ts")); !os.IsNotExist(err) {
		t.Fatal("unlisted sibling copied", err)
	}
	if err := os.Remove(module); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshotExtension(entry, t.TempDir()); err == nil {
		t.Fatal("accepted a missing imported module")
	}
	if err := os.Symlink(filepath.Join(source, "untrusted.ts"), module); err == nil {
		if _, err = snapshotExtension(entry, t.TempDir()); err == nil {
			t.Fatal("accepted a symlink module")
		}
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
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatal("snapshot is not private")
	}
}

// Snapshot the explicit choice; never inherit Pi's paid default when unset.
func TestRunSnapshotFreezesCacheWarmingChoice(t *testing.T) {
	for _, mode := range []string{"off", "streaming", "idle", "unknown", ""} {
		source := t.TempDir()
		path := filepath.Join(source, "settings.json")
		original := `{"unknown":{"retain":true}}`
		if mode != "" {
			original = `{"unknown":{"retain":true},"cacheWarming":"` + mode + `"}`
		}
		if err := os.WriteFile(path, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		client, err := NewClient(Config{AgentDir: source})
		if err != nil {
			t.Fatal(mode, err)
		}
		want := mode
		if !ValidCacheWarming(mode) {
			want = "off"
		}
		read := func() {
			var settings map[string]any
			raw, err := os.ReadFile(filepath.Join(client.cfg.AgentDir, "settings.json"))
			if err != nil || json.Unmarshal(raw, &settings) != nil || settings["cacheWarming"] != want || settings["unknown"] == nil {
				t.Fatalf("%s: snapshot mismatch: %s %v", mode, raw, err)
			}
		}
		read()
		if raw, err := os.ReadFile(path); err != nil || string(raw) != original {
			t.Fatal("source configuration changed")
		}
		_ = os.WriteFile(path, []byte(`{"cacheWarming":"off"}`), 0600)
		read() // Editing the template cannot alter a live Run's frozen choice.
		client.Close()
	}
	client, err := NewClient(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	config, err := ReadCacheWarming(client.cfg.AgentDir)
	if err != nil || config.Mode != "off" {
		t.Fatal("missing template must default off", config, err)
	}
}

func TestSnapshotImageInputIsPrivateAndRespectsExplicitValues(t *testing.T) {
	source := t.TempDir()
	path := filepath.Join(source, "models.json")
	original := `{"providers":{"CPA":{"baseUrl":"http://127.0.0.1:8317/v1","models":[{"id":"gpt-6.1-sol","compat":{"future":true}},{"id":"gpt-6.1-terra","input":["text"]},{"id":"gpt-6-astra","input":[]},{"id":"claude-opus-5-5","input":null},{"id":"unknown-model","botsteam":{"capacityDefaults":{"input":["text","image"]}}}]}}}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(Config{AgentDir: source})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	raw, err := os.ReadFile(filepath.Join(c.cfg.AgentDir, "models.json"))
	var models ModelsFile
	if err != nil || json.Unmarshal(raw, &models) != nil {
		t.Fatal(string(raw), err)
	}
	for i, want := range []string{`["text","image"]`, `["text"]`, `[]`, `null`, ""} {
		model := models.Providers["CPA"].Models[i]
		if string(model.raw["input"]) != want {
			t.Fatalf("%s input=%s want=%s", model.ID, model.raw["input"], want)
		}
	}
	if !strings.Contains(string(raw), `"future":true`) {
		t.Fatal("unknown compatibility metadata lost")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != original {
		t.Fatal("source models changed")
	}
}
