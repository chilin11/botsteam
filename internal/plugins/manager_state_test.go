package plugins_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"botsteam/internal/plugins"
)

func stateFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "state-tool")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	command := "run"
	if runtime.GOOS == "windows" {
		command = "run.exe"
	}
	manifest := plugins.Manifest{Protocol: plugins.ProtocolVersion, ID: "state-tool", Name: "State tool", Version: "1.0.0", Command: command, Tools: []plugins.Tool{{Name: "echo", Description: "Fixture only; never executed"}}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, command), []byte("fixture executable; must never run"), 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestEnableWriteFailureDoesNotChangeConsent(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "enable"
		if enabled {
			name = "disable"
		}
		t.Run(name, func(t *testing.T) {
			root := stateFixture(t)
			mgr, err := plugins.New(root, nil)
			if err != nil {
				t.Fatal(err)
			}
			if enabled {
				if err := mgr.Enable("state-tool", true); err != nil {
					t.Fatal(err)
				}
			}
			// A directory is a deterministic failed atomic-replace target on every OS.
			state := filepath.Join(root, "enabled.json")
			if err := os.Remove(state); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := os.Mkdir(state, 0700); err != nil {
				t.Fatal(err)
			}
			if err := mgr.Enable("state-tool", !enabled); err == nil {
				t.Fatal("expected state-write failure")
			}
			if err := mgr.Reload(); err != nil {
				t.Fatal(err)
			}
			if got := mgr.List()[0].Enabled; got != enabled {
				t.Fatalf("failed save changed consent after Reload: got %v, want %v", got, enabled)
			}
		})
	}
}

func TestNullEnableStateCanBeReplacedByExplicitConsent(t *testing.T) {
	root := stateFixture(t)
	if err := os.WriteFile(filepath.Join(root, "enabled.json"), []byte("null"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr, err := plugins.New(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mgr.List()[0].Enabled {
		t.Fatal("null state must not enable a plugin")
	}
	if err := mgr.Enable("state-tool", true); err != nil {
		t.Fatal(err)
	}
	reopened, err := plugins.New(root, nil)
	if err != nil || !reopened.List()[0].Enabled {
		t.Fatalf("explicit consent did not survive reopening: %v", err)
	}
}
