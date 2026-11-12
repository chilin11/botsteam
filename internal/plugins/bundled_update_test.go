package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestIndex(t *testing.T, root string, packages ...BundledPackage) {
	t.Helper()
	raw, err := json.Marshal(BundledIndex{Version: 1, Packages: packages})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, BundledIndexName), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func shippedBuild(t *testing.T, versionA, bodyA string) string {
	t.Helper()
	src := t.TempDir()
	writeTestPackage(t, src, "tool-a", versionA, bodyA)
	writeTestPackage(t, src, "tool-b", "1.0.0", "b-v1")
	writeTestIndex(t, src, BundledPackage{ID: "tool-a", Command: testCommand(), Kind: "official"}, BundledPackage{ID: "tool-b", Command: testCommand(), Kind: "example"})
	return src
}

func startManager(t *testing.T, src, dst string) *Manager {
	t.Helper()
	if err := InstallBundled(src, dst); err != nil {
		t.Fatal(err)
	}
	m, err := New(dst, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetBundled(src); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestBundledUpdateIsExplicitAndKeepsConsent(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "plugins")
	m := startManager(t, shippedBuild(t, "1.0.0", "a-v1"), dst)
	if a, b := m.plugins["tool-a"], m.plugins["tool-b"]; a.Bundled != "official" || b.Bundled != "example" || a.UpdateAvailable || b.UpdateAvailable || a.Enabled {
		t.Fatalf("fresh install: %+v / %+v", a, b)
	}
	if err := m.Enable("tool-a", true); err != nil {
		t.Fatal(err)
	}
	consent, _ := os.ReadFile(filepath.Join(dst, "enabled.json"))

	// The app is upgraded and restarted: startup must replace nothing.
	next := shippedBuild(t, "1.1.0", "a-v2")
	m = startManager(t, next, dst)
	a := m.plugins["tool-a"]
	if a.Version != "1.0.0" || !a.Enabled || !a.UpdateAvailable || a.BundledVersion != "1.1.0" || m.plugins["tool-b"].UpdateAvailable {
		t.Fatalf("after app upgrade: %+v", a)
	}
	if after, _ := os.ReadFile(filepath.Join(dst, "enabled.json")); string(after) != string(consent) {
		t.Fatal("startup rewrote consent")
	}

	// The user clicks update: the copy is replaced and stays enabled.
	if err := m.UpdateBundled("tool-a"); err != nil {
		t.Fatal(err)
	}
	a = m.plugins["tool-a"]
	if a.Version != "1.1.0" || !a.Enabled || a.UpdateAvailable || a.Digest != m.bundled["tool-a"].digest {
		t.Fatalf("after explicit update: %+v", a)
	}
	if body, _ := os.ReadFile(filepath.Join(dst, "tool-a", testCommand())); string(body) != "a-v2" {
		t.Fatalf("executable not replaced: %q", body)
	}
	// Consent survives a restart because it was rebound to the new digest.
	restarted, err := New(dst, nil)
	if err != nil || !restarted.plugins["tool-a"].Enabled {
		t.Fatalf("consent not persisted: %+v %v", restarted.plugins["tool-a"], err)
	}

	// A locally modified, disabled copy is offered a restore and stays disabled.
	if err := os.WriteFile(filepath.Join(dst, "tool-b", testCommand()), []byte("edited"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	if b := m.plugins["tool-b"]; !b.UpdateAvailable || b.BundledVersion != "1.0.0" {
		t.Fatalf("modified copy not flagged: %+v", b)
	}
	if err := m.UpdateBundled("tool-b"); err != nil {
		t.Fatal(err)
	}
	if b := m.plugins["tool-b"]; b.Enabled || b.UpdateAvailable {
		t.Fatalf("restored copy: %+v", b)
	}

	// An invalid installed package can be repaired the same way.
	if err := os.WriteFile(filepath.Join(dst, "tool-b", "plugin.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(); err != nil {
		t.Fatal(err)
	}
	if b := m.plugins["tool-b"]; b.Error == "" || !b.UpdateAvailable || b.Bundled != "example" {
		t.Fatalf("invalid copy not flagged: %+v", b)
	}
	if err := m.UpdateBundled("tool-b"); err != nil || m.plugins["tool-b"].Error != "" {
		t.Fatalf("repair: %+v %v", m.plugins["tool-b"], err)
	}

	if err := m.UpdateBundled("user-made"); err == nil {
		t.Fatal("updated a package the app does not ship")
	}
	entries, err := os.ReadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".bundled-") || strings.HasPrefix(entry.Name(), ".enabled-") {
			t.Fatalf("staging leaked: %s", entry.Name())
		}
	}
}

func TestBundledUpdateFailsClosed(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "plugins")
	src := shippedBuild(t, "1.0.0", "a-v1")
	m := startManager(t, src, dst)
	if err := m.Enable("tool-a", true); err != nil {
		t.Fatal(err)
	}
	before := m.plugins["tool-a"].Digest
	// The bundle changed underneath a running app: refuse rather than install unknown bytes.
	if err := os.WriteFile(filepath.Join(src, "tool-a", testCommand()), []byte("swapped"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateBundled("tool-a"); err == nil || !strings.Contains(err.Error(), "changed since startup") {
		t.Fatalf("accepted a changed bundle: %v", err)
	}
	if a := m.plugins["tool-a"]; a.Digest != before || !a.Enabled {
		t.Fatalf("failed update changed the installed package: %+v", a)
	}
	// An extra file in the shipped package is never copied.
	if err := os.WriteFile(filepath.Join(src, "tool-b", "helper.sh"), []byte("#!/bin/sh"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateBundled("tool-b"); err == nil || !strings.Contains(err.Error(), "unexpected package file") {
		t.Fatalf("copied an unlisted file: %v", err)
	}
}

func TestBundledIndexValidation(t *testing.T) {
	for name, index := range map[string]string{
		"unknown field":   `{"version":1,"packages":[],"extra":1}`,
		"wrong version":   `{"version":2,"packages":[]}`,
		"bad id":          `{"version":1,"packages":[{"id":"../x","command":"run","kind":"official"}]}`,
		"duplicate id":    `{"version":1,"packages":[{"id":"a","command":"run","kind":"official"},{"id":"a","command":"run","kind":"example"}]}`,
		"bad kind":        `{"version":1,"packages":[{"id":"a","command":"run","kind":"trusted"}]}`,
		"nested command":  `{"version":1,"packages":[{"id":"a","command":"bin/run","kind":"official"}]}`,
		"hidden command":  `{"version":1,"packages":[{"id":"a","command":".run","kind":"official"}]}`,
		"manifest as cmd": `{"version":1,"packages":[{"id":"a","command":"plugin.json","kind":"official"}]}`,
		"trailing":        `{"version":1,"packages":[]} {}`,
	} {
		src := t.TempDir()
		if err := os.WriteFile(filepath.Join(src, BundledIndexName), []byte(index), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readBundledIndex(src); err == nil {
			t.Errorf("%s: accepted", name)
		}
		dst := filepath.Join(t.TempDir(), "plugins")
		if err := InstallBundled(src, dst); err == nil {
			t.Errorf("%s: installed from an invalid index", name)
		}
	}
	// No index: nothing is shipped, nothing is created, nothing is offered.
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "plugins")
	writeTestPackage(t, src, "stray", "1.0.0", "bin")
	if err := InstallBundled(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("installed a package that is not in the index")
	}
	// The index and the manifest must agree on the executable.
	writeTestIndex(t, src, BundledPackage{ID: "stray", Command: "other", Kind: "official"})
	if err := InstallBundled(src, dst); err == nil {
		t.Fatal("accepted a command the index does not list")
	}
}
