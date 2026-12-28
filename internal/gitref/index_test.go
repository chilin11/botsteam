package gitref

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSnapshotIndexCloneAndPromotion(t *testing.T) {
	ctx, dir := t.Context(), initTestRepo(t)
	for i := range 1024 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file-%04d", i)), []byte("unchanged"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runGit(ctx, dir, nil, 1024, "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, dir, nil, 1024, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "bulk"); err != nil {
		t.Fatal(err)
	}
	before, err := CaptureTurnRef(ctx, dir, "reuse", "before")
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(dir, ".git", "botsteam-turns", "index")
	original, err := os.Stat(cache)
	if err != nil || original.Size() < 64<<10 {
		t.Fatal(original, err)
	}
	scratch := filepath.Join(dir, ".git", "scratch")
	if err = seedIndex(ctx, dir, "", []string{"GIT_INDEX_FILE=" + scratch}, cache, scratch); err != nil {
		t.Fatal(err)
	}
	linked, err := os.Stat(scratch)
	if err != nil || !os.SameFile(original, linked) {
		t.Fatal("warm index was not linked", err)
	}
	copyPath := scratch + "-copy"
	if err = cloneIndex(cache, copyPath, func(string, string) error { return os.ErrPermission }); err != nil {
		t.Fatal(err)
	}
	copied, err := os.Stat(copyPath)
	if err != nil || os.SameFile(copied, original) {
		t.Fatal("copy fallback", err)
	}
	read := func(p string) []byte {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if !bytes.Equal(read(cache), read(copyPath)) {
		t.Fatal("incomplete copy")
	}
	if err = os.WriteFile(filepath.Join(dir, "new"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := CaptureTurnRef(ctx, dir, "reuse", "after")
	if err != nil || before == after {
		t.Fatal(after, err)
	}
	if bytes.Equal(read(cache), read(copyPath)) || !bytes.Equal(read(scratch), read(copyPath)) {
		t.Fatal("cache not replaced atomically")
	}
	if err = os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	after, err = CaptureTurnRef(ctx, dir, "reuse", "after")
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := ReadBlob(ctx, dir, after, "new", 1024); err != nil || found {
		t.Fatal("previously untracked file is now ignored", err)
	}
}

func TestSnapshotTimeoutPreservesIndex(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX git wrapper")
	}
	dir := initTestRepo(t)
	if _, err := CaptureTurnRef(t.Context(), dir, "timeout", "before"); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(dir, ".git", "botsteam-turns", "index")
	old, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := `#!/bin/sh
for arg do
 if [ "$arg" = write-tree ]; then
   : > .git/blocked
   exec sleep 20
 fi
done
exec "` + git + `" "$@"
`
	if err = os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err = CaptureTurnRef(ctx, dir, "timeout", "after"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, ".git", "blocked")); err != nil {
		t.Fatal("timeout before write-tree", err)
	}
	got, err := os.ReadFile(cache)
	if err != nil || !bytes.Equal(old, got) {
		t.Fatal("damaged cache", err)
	}
	entries, err := os.ReadDir(filepath.Dir(cache))
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}

func TestLargeSnapshotDiffStream(t *testing.T) {
	ctx, dir := t.Context(), initTestRepo(t)
	before, ok := ResolveRef(ctx, dir, "HEAD^{tree}")
	if !ok {
		t.Fatal("missing tree")
	}
	oid, ok := ResolveRef(ctx, dir, "HEAD:a.txt")
	if !ok {
		t.Fatal("missing blob")
	}
	var input strings.Builder
	for i := range 12000 {
		fmt.Fprintf(&input, "100644 blob %s\t%05d-%s\x00", oid, i, strings.Repeat("a", 180))
	}
	raw, err := runGitInput(ctx, dir, nil, strings.NewReader(input.String()), 128, "mktree", "-z")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := ReviewChanges(ctx, dir, before, strings.TrimSpace(string(raw)))
	if err != nil || len(changes) != 12002 {
		t.Fatal(len(changes), err)
	}
	if changes[1].After.OID != oid || changes[1].Additions != 2 {
		t.Fatal(changes[1])
	}
	stream := nulStream{consume: func(string) error { return nil }}
	if _, err = stream.Write(bytes.Repeat([]byte{'x'}, maxDiffField+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
}

func TestSnapshotIndexUnbornAndSubdirectory(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	if _, err := runGit(ctx, dir, nil, 1024, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"root.txt", "sub/file.txt"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	capture := func(path string) string {
		t.Helper()
		oid, err := CaptureTurnRef(ctx, path, "unborn", "after")
		if err != nil {
			t.Fatal(err)
		}
		return oid
	}
	first := capture(dir)
	if first != capture(dir) {
		t.Fatal("unstable unborn snapshot")
	}
	scoped := capture(sub)
	if _, found, err := ReadBlob(ctx, dir, scoped, "root.txt", 128); found || err != nil {
		t.Fatal("outside snapshot scope", err)
	}
	if _, found, err := ReadBlob(ctx, dir, scoped, "sub/file.txt", 128); !found || err != nil {
		t.Fatal("missing subdirectory change", err)
	}
	if first != capture(dir) {
		t.Fatal("subdirectory polluted primary index")
	}
}

func TestSnapshotLinkedWorktreeSeparateIndex(t *testing.T) {
	ctx, dir := t.Context(), initTestRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	if _, err := ManagedGit(ctx, dir, nil, 1024, "worktree", "add", "--detach", linked, "HEAD"); err != nil {
		t.Fatal(err)
	}
	if _, err := CaptureTurnRef(ctx, dir, "main", "before"); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(dir, ".git", "botsteam-turns", "index")
	before, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(linked, "a.txt"), []byte("linked"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = CaptureTurnRef(ctx, linked, "other", "before"); err != nil {
		t.Fatal(err)
	}
	_, gitdir, err := InspectCheckout(ctx, linked)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(gitdir, "botsteam-turns", "index")); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(main)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("shared index", err)
	}
}
