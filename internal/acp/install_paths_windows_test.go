package acp

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsInstallRejectsJunctionBeforeStaging(t *testing.T) {
	m := NewManager(t.TempDir())
	if err := os.Mkdir(m.dir, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	keep := filepath.Join(outside, "other-application")
	if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	versions := filepath.Join(m.dir, "versions")
	windowsJunction(t, versions, outside)
	if closePaths, err := m.pinInstallPaths(true); err == nil {
		closePaths()
		t.Fatal("installer can stage through a directory junction")
	}
	saveWindowsInstallFixture(t, m, installRecord{Version: "1.5.25", Path: "agy.exe"})
	if err := m.Uninstall(); err == nil {
		t.Fatal("uninstall accepted a directory junction")
	}
	if _, err := os.Stat(filepath.Join(m.dir, "active.json")); err != nil {
		t.Fatal("uninstall changed active metadata despite unsafe parent", err)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "keep" {
		t.Fatalf("target changed: %q %v", got, err)
	}
}

func TestWindowsInstallMaintenanceKeepsAnotherManagersActiveRecord(t *testing.T) {
	m, _, _ := windowsIsolationFixture(t)
	waitWindowsIsolation(t, m, isolationReady)
	second := NewManager(filepath.Dir(m.dir))
	path := filepath.Join(m.dir, "active.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Uninstall(); !errors.Is(err, ErrBusy) {
		t.Fatalf("uninstall with another approved image: %v", err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("losing maintenance election changed active metadata", err)
	}
	if end := m.beginIsolationChange(); end != nil {
		defer end()
	}
	if err := second.Uninstall(); err != nil {
		t.Fatal("uninstall with no other proof: ", err)
	}
}

func TestWindowsInstallDoesNotPruneUnownedVersionDirectories(t *testing.T) {
	m, _, path := windowsIsolationFixture(t)
	unowned := filepath.Join(m.dir, "versions", "9.9.9")
	if err := os.Mkdir(unowned, 0700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(unowned, "not-agy")
	if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("installed exe left behind: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("unowned version directory was pruned: %v", err)
	}
}
