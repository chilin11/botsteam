package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func bundledFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	command := "sample-plugin"
	if runtime.GOOS == "windows" {
		command += ".exe"
	}
	index, _ := json.Marshal(BundledIndex{Version: 1, Packages: []BundledPackage{{ID: "example-text", Command: command, Kind: "example"}, {ID: "example-json", Command: command, Kind: "example"}}})
	if err := os.WriteFile(filepath.Join(root, BundledIndexName), index, 0600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"example-text", "example-json"} {
		dir := filepath.Join(root, id)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		// Discovery validates executability, not the executable format; never run this fixture.
		raw, _ := json.Marshal(Manifest{Protocol: 1, ID: id, Name: id, Version: "1", Command: command, Capabilities: []string{}, Tools: []Tool{{Name: "stats", Description: "test"}}})
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, command), []byte("native test fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
func TestBundledInstall(t *testing.T) {
	src, dst := bundledFixture(t), filepath.Join(t.TempDir(), "plugins")
	if err := InstallBundled(src, dst); err != nil {
		t.Fatal(err)
	}
	m, err := New(dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.plugins) != 2 {
		t.Fatalf("plugins: %v", m.plugins)
	}
	for _, info := range m.plugins {
		if info.Enabled || info.Error != "" || info.Digest == "" {
			t.Fatalf("invalid installed info: %+v", info)
		}
	}
	state := []byte(`{"example-text":"user-consent"}`)
	if err := os.WriteFile(filepath.Join(dst, "enabled.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(dst, "example-text", "plugin.json")
	if err := os.WriteFile(custom, []byte("custom"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := InstallBundled(src, dst); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{custom: "custom", filepath.Join(dst, "enabled.json"): string(state)} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("changed %s: %q %v", path, got, err)
		}
	}
	if err := InstallBundled(dst, dst); err != nil {
		t.Fatal(err)
	}
}
func TestBundledMissingAndInvalid(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "plugins")
	if err := InstallBundled(filepath.Join(t.TempDir(), "absent"), dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("missing source created destination")
	}
	for _, kind := range []string{"malformed", "symlink", "directory"} {
		t.Run(kind, func(t *testing.T) {
			src := bundledFixture(t)
			dst := filepath.Join(t.TempDir(), "plugins")
			path := filepath.Join(src, "example-text", "plugin.json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "malformed":
				if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(filepath.Join(src, "example-json", "plugin.json"), path); err != nil {
					t.Skip(err)
				}
			}
			if err := InstallBundled(src, dst); err == nil {
				t.Fatal("accepted invalid package")
			}
			if _, err := os.Lstat(filepath.Join(dst, "example-text")); !os.IsNotExist(err) {
				t.Fatal("published partial package")
			}
			entries, err := os.ReadDir(dst)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Name() != "example-json" {
					t.Fatalf("staging leaked: %s", entry.Name())
				}
			}
		})
	}
}
func TestBundledPreservesExistingEntries(t *testing.T) {
	for _, kind := range []string{"file", "directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			src, dst := bundledFixture(t), t.TempDir()
			target := filepath.Join(dst, "example-text")
			switch kind {
			case "file":
				if err := os.WriteFile(target, []byte("mine"), 0600); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(target, 0500); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(src, target); err != nil {
					t.Skip(err)
				}
			}
			before, err := os.Lstat(target)
			if err != nil {
				t.Fatal(err)
			}
			if err := InstallBundled(src, dst); err != nil {
				t.Fatal(err)
			}
			after, err := os.Lstat(target)
			if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
				t.Fatal("replaced existing entry")
			}
		})
	}
}
