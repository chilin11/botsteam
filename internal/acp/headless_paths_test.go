package acp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestHeadlessRuntimeRejectsDependenciesInResolvedWorkspace(t *testing.T) {
	// Emulate Windows installation discovery on any host. These aren't real
	// executables: dependency confinement must reject before Node starts.
	root := t.TempDir()
	m := NewManager(filepath.Join(root, "data"))
	m.hostOS = "windows"
	programs := filepath.Join(root, "programs")
	nodeDir := filepath.Join(programs, "nodejs")
	modules := filepath.Join(nodeDir, "node_modules")
	browser := filepath.Join(root, "chrome.exe")
	for _, name := range []string{browser, filepath.Join(nodeDir, "node.exe"), filepath.Join(modules, "npm", "bin", "npm-cli.js")} {
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("not an executable"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", "")
	t.Setenv("ProgramFiles", programs)
	t.Setenv(headlessBrowserPathEnv, browser)
	t.Run("npm CLI inside the workspace", func(t *testing.T) {
		if _, err := m.headlessRuntimeFor(modules); !errors.Is(err, errProjectHeadlessDependency) {
			t.Fatalf("workspace npm CLI was not rejected before probing Node: %v", err)
		}
	})
	t.Run("workspace directory alias", func(t *testing.T) {
		alias := filepath.Join(root, "workspace-alias")
		if err := os.Symlink(nodeDir, alias); err != nil {
			t.Skipf("cannot create workspace symlink: %v", err)
		}
		if _, err := m.headlessRuntimeFor(alias); !errors.Is(err, errProjectHeadlessDependency) {
			t.Fatalf("aliased workspace admitted its Node dependency: %v", err)
		}
	})
}
