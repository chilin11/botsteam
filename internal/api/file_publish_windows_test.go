package api

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWindowsPublishCheckpointPreservesReadOnlyFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "locked.txt")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(target, 0o644) })
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	st, err := root.Stat("locked.txt")
	if err != nil {
		t.Fatal(err)
	}
	mode := st.Mode().Perm()
	if err = os.WriteFile(filepath.Join(dir, "tmp"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = root.Chmod("tmp", checkpointMode(mode)); err != nil {
		t.Fatal(err)
	}
	if err = publishCheckpoint(root, "tmp", "locked.txt", mode); !windowsReplaceDenied(err) {
		t.Fatalf("want read-only refusal, got %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Fatalf("original content = %q, %v", got, err)
	}
	if st, err := os.Stat(target); err != nil || st.Mode().Perm()&0o200 != 0 {
		t.Fatalf("read-only attribute not preserved: %v, %v", st, err)
	}
	if err = root.Remove("tmp"); err != nil {
		t.Fatalf("checkpoint cannot be cleaned up: %v", err)
	}
}

func TestWindowsFileInUseIsReported(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "open.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	name, _ := syscall.UTF16PtrFromString(target)
	// Hold the file the way IDEs and Office do: no delete sharing.
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = os.WriteFile(filepath.Join(dir, "tmp"), []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = publishCheckpoint(root, "tmp", "open.txt", 0o644)
	if !windowsReplaceDenied(err) {
		t.Fatalf("publishing over an open file = %v, want a Windows replacement refusal", err)
	}
}
