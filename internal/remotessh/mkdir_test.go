package remotessh

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func evalSymlinks(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("eval symlinks %q: %v", path, err)
	}
	return resolved
}

// The remote workspace picker's "New Folder" creates exactly one child folder
// and refuses names that are paths, existing entries and the private directory.
func TestMakeDirectoryCreatesOneFolderOnly(t *testing.T) {
	parent := evalSymlinks(t, t.TempDir())
	private := filepath.Join(parent, "helper-private")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := makeDirectory(parent, "my-app", private)
	if err != nil {
		t.Fatal(err)
	}
	var out BrowseResult
	if err := json.Unmarshal(raw, &out); err != nil || out.Path != filepath.Join(parent, "my-app") || out.Parent != parent || len(out.Entries) != 0 {
		t.Fatalf("listing = %+v, %v", out, err)
	}
	if st, err := os.Lstat(out.Path); err != nil || !st.IsDir() {
		t.Fatalf("folder not created: %v", err)
	}
	for _, name := range []string{"", ".", "..", "a/b", `a\b`, "bad\x00", "line\nbreak", "my-app", "helper-private"} {
		if _, err := makeDirectory(parent, name, private); err == nil {
			t.Fatalf("name %q accepted", name)
		}
	}
	if _, err := makeDirectory(private, "inside", private); err == nil {
		t.Fatal("created inside the helper private directory")
	}
	for _, bad := range []string{"relative/path", "//server/share", filepath.Join(parent, "missing")} {
		if _, err := makeDirectory(bad, "x", private); err == nil {
			t.Fatalf("parent %q accepted", bad)
		}
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 2 {
		t.Fatalf("unexpected entries created: %v", entries)
	}
}
