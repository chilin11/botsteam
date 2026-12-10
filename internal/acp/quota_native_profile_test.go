package acp

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func installFakeRuntime(t *testing.T, m *Manager, version string) {
	t.Helper()
	dir := filepath.Join(m.dir, "versions", version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte("fake"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(m.dir, "active.json"), []byte(`{"version":"`+version+`","path":"agy","bytes":4}`)); err != nil {
		t.Fatal(err)
	}
}

// A native-layout Darwin account never launches on an older or missing agy,
// even if the account was created before the runtime was installed.
func TestDarwinNativeRuntimeReadyFailsClosed(t *testing.T) {
	m := NewManager(t.TempDir())
	m.hostOS = "darwin"
	if err := m.darwinNativeRuntimeReady(); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("missing runtime: %v", err)
	}
	installFakeRuntime(t, m, "1.5.25")
	if err := m.darwinNativeRuntimeReady(); !errors.Is(err, errDarwinNativeRuntimeTooOld) {
		t.Fatalf("old runtime: %v", err)
	}
	installFakeRuntime(t, m, minDarwinNativeQuotaVersion)
	if err := m.darwinNativeRuntimeReady(); err != nil {
		t.Fatalf("current runtime: %v", err)
	}
}

// Ordinary builds never pin the Windows runtime; only the preview flag does.
func TestWindowsNativeQuotaIsPreviewOnly(t *testing.T) {
	m := NewManager(t.TempDir())
	m.hostOS = "windows"
	if v := m.CompatibleWindowsRuntimeVersion(); v != "" {
		t.Fatalf("ordinary build pinned Windows runtime %q", v)
	}
	if m.pinnedURL != windowsCompatibleRelease.URL {
		t.Fatalf("pinned URL default: %q", m.pinnedURL)
	}
}
