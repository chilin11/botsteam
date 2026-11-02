//go:build linux || darwin

package remotessh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The helper-side executor must list through pinned handles, skip links and
// special files, refuse escapes, and enforce CAS without overwriting conflicts.
func TestFileWorkspaceListReadCASAndEscape(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0600)
	os.Mkdir(filepath.Join(root, "dir"), 0700)
	os.WriteFile(filepath.Join(root, "dir", "b.txt"), []byte("two\n"), 0600)
	os.Symlink("/etc/hosts", filepath.Join(root, "link"))
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0700)
	w, err := OpenFileWorkspace(root, private)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ctx := context.Background()
	entries, err := w.List(ctx, "")
	if err != nil || len(entries) != 2 || entries[0].Name != "a.txt" || !entries[1].Directory {
		t.Fatalf("root listing %v %v", entries, err)
	}
	if sub, err := w.List(ctx, "dir"); err != nil || len(sub) != 1 || sub[0].Size != 4 {
		t.Fatalf("sub listing %v %v", sub, err)
	}
	if _, err = w.Read(ctx, "link"); err == nil {
		t.Fatal("symlink read must be refused")
	}
	for _, bad := range []string{"../x", "/etc/hosts", "dir/../a.txt", `dir\b.txt`} {
		if _, err = w.Read(ctx, bad); !errors.Is(err, ErrEscape) {
			t.Fatalf("%q escaped: %v", bad, err)
		}
	}
	snap, err := w.Read(ctx, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Apply(ctx, "a.txt", "stale", "x"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale CAS accepted: %v", err)
	}
	if _, err = w.Apply(ctx, "a.txt", snap.Version, "updated\n"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(b) != "updated\n" {
		t.Fatalf("apply wrote %q", b)
	}
	if _, err = w.Apply(ctx, "new.txt", "missing", "n\n"); err != nil {
		t.Fatal(err)
	}
	if _, err = w.Apply(ctx, "new.txt", "missing", "again\n"); !errors.Is(err, ErrConflict) {
		t.Fatalf("create over existing file accepted: %v", err)
	}
	if _, err = OpenFileWorkspace(filepath.Dir(private), private); err == nil {
		t.Fatal("workspace overlapping helper private storage accepted")
	}
}

// Like the local write tool, a NEW file creates missing parent folders, but
// only through pinned no-follow handles: links, files-as-folders and stale
// versions never create anything.
func TestFileWorkspaceNewFileCreatesParentsWithoutFollowingLinks(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	os.Symlink(outside, filepath.Join(root, "linked"))
	os.WriteFile(filepath.Join(root, "plain.txt"), []byte("x"), 0600)
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0700)
	w, err := OpenFileWorkspace(root, private)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ctx := context.Background()
	if _, err := w.Read(ctx, "src/new/a.ts"); !os.IsNotExist(err) {
		t.Fatalf("missing parent read err = %v, want not-exist", err)
	}
	if _, err := w.Apply(ctx, "src/new/a.ts", "missing", "export {}\n"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "src", "new", "a.ts")); err != nil || string(b) != "export {}\n" {
		t.Fatalf("nested file = %q, %v", b, err)
	}
	if st, err := os.Lstat(filepath.Join(root, "src", "new")); err != nil || !st.IsDir() {
		t.Fatalf("parent folder not created: %v", err)
	}
	entries, err := w.List(ctx, "src")
	if err != nil || len(entries) != 1 || !entries[0].Directory || entries[0].Name != "new" {
		t.Fatalf("list src = %+v, %v", entries, err)
	}
	for _, p := range []string{"linked/escape/a.txt", "linked/a.txt", "plain.txt/a.txt"} {
		if _, err := w.Apply(ctx, p, "missing", "no\n"); err == nil {
			t.Fatalf("%s was written", p)
		}
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Fatalf("write followed a link outside the root: %v", left)
	}
	if _, err := w.Apply(ctx, "stale/b.txt", digest([]byte("old")), "no\n"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale version err = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "stale")); !os.IsNotExist(err) {
		t.Fatal("a conflicting write created folders")
	}
}
