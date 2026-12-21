package worktree

import (
	"botsteam/internal/gitref"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustWT(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func writeWT(t *testing.T, dir, name, content string) {
	t.Helper()
	mustWT(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0600))
}
func gitWT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}
func repoWT(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitWT(t, dir, "init", "-b", "main")
	writeWT(t, dir, "file.txt", "one")
	gitWT(t, dir, "add", "file.txt")
	gitWT(t, dir, "commit", "-m", "one")
	return dir
}
func TestWorktreeIdentityAndLockedRemoval(t *testing.T) {
	repo := repoWT(t)
	mgr := NewManager(t.TempDir())
	ctx := t.Context()
	one, err := mgr.Ensure(ctx, "proj", repo, "scope")
	mustWT(t, err)
	if one.HeadSHA != one.BaseCommit || one.BaseBranch != "main" || one.BaseTree != gitWT(t, repo, "rev-parse", "HEAD^{tree}") {
		t.Fatal(one)
	}
	writeWT(t, repo, "file.txt", "two")
	gitWT(t, repo, "commit", "-am", "two")
	writeWT(t, one.Path, "file.txt", "staged")
	gitWT(t, one.Path, "add", "file.txt")
	again, err := mgr.Ensure(ctx, "proj", repo, "scope")
	mustWT(t, err)
	if again.HeadSHA != one.HeadSHA || again.WorktreeIdentity != one.WorktreeIdentity {
		t.Fatal(again)
	}
	if _, err = gitref.InspectRestore(ctx, one.Path); err == nil {
		t.Fatal("restore accepted staged index")
	}
	if err = mgr.Remove(ctx, "proj", repo, "scope"); err == nil {
		t.Fatal("removed dirty worktree")
	}
	gitWT(t, one.Path, "commit", "-m", "worktree-only")
	head := gitWT(t, one.Path, "rev-parse", "HEAD")
	list, err := mgr.List("proj", repo)
	mustWT(t, err)
	if len(list) != 1 || list[0].HeadSHA != head {
		t.Fatal(list)
	}
	gitWT(t, repo, "worktree", "lock", one.Path)
	if err = mgr.Remove(ctx, "proj", repo, "scope"); err == nil {
		t.Fatal("Git rejection swallowed")
	}
	data, err := os.ReadFile(filepath.Join(one.Path, "file.txt"))
	mustWT(t, err)
	if string(data) != "staged" {
		t.Fatal("failed removal lost content")
	}
	if _, err = mgr.Ensure(ctx, "proj", repoWT(t), "scope"); err == nil {
		t.Fatal("wrong common repository accepted")
	}
	_, admin, err := gitref.InspectCheckout(ctx, one.Path)
	mustWT(t, err)
	writeWT(t, admin, "gitdir", filepath.Join(repo, ".git")+"\n")
	if _, err = mgr.Ensure(ctx, "proj", repo, "scope"); err == nil {
		t.Fatal("invalid back pointer accepted")
	}
}
func TestWorktreeForgedPathAndDirtyBase(t *testing.T) {
	repo := repoWT(t)
	mgr := NewManager(t.TempDir())
	ctx := t.Context()
	dir, err := mgr.projectDir("proj", true)
	mustWT(t, err)
	fake := filepath.Join(dir, "fake")
	mustWT(t, os.Mkdir(fake, 0700))
	writeWT(t, fake, ".git", "gitdir: "+filepath.Join(repo, ".git")+"\n")
	writeWT(t, fake, "keep.txt", "keep")
	if _, err = mgr.Ensure(ctx, "proj", repo, "fake"); err == nil {
		t.Fatal("forged directory adopted")
	}
	if mgr.Remove(ctx, "proj", repo, "fake") == nil {
		t.Fatal("forged directory removed")
	}
	if _, err = os.Stat(filepath.Join(fake, "keep.txt")); err != nil {
		t.Fatal(err)
	}
	list, err := mgr.List("proj", repo)
	mustWT(t, err)
	if len(list) != 0 {
		t.Fatal(list)
	}
	outside := t.TempDir()
	mustWT(t, os.Symlink(outside, filepath.Join(mgr.baseDir, "escape")))
	if _, err = mgr.Ensure(ctx, "escape", repo, "scope"); err == nil {
		t.Fatal("escaped parent")
	}
	if _, err = os.Lstat(filepath.Join(outside, "scope")); !os.IsNotExist(err) {
		t.Fatal("created outside dir")
	}
	sub := filepath.Join(repo, "sub")
	mustWT(t, os.Mkdir(sub, 0700))
	if _, err = mgr.Ensure(ctx, "proj", sub, "test"); err == nil {
		t.Fatal("nested root")
	}
	writeWT(t, repo, "new.txt", "untracked")
	if _, err = mgr.EnsureWithOptions(ctx, "proj", repo, "dirty", Options{AllowLowDiskSpace: true}); !errors.Is(err, ErrDirty) {
		t.Fatal(err)
	}
}
func TestWorktreeNoHooksOrFilters(t *testing.T) {
	repo := repoWT(t)
	mgr := NewManager(t.TempDir())
	ctx := t.Context()
	marker := filepath.Join(t.TempDir(), "hook")
	mustWT(t, os.WriteFile(filepath.Join(repo, ".git", "hooks", "post-checkout"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700))
	if _, err := mgr.Ensure(ctx, "proj", repo, "ok"); err != nil {
		t.Fatal(err)
	}
	gitWT(t, repo, "config", "filter.unsafe.smudge", "touch '"+marker+"'")
	if _, err := mgr.Ensure(ctx, "proj", repo, "bad"); !errors.Is(err, ErrUnsafe) {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("hook/filter ran")
	}
}
func TestWorktreeIncludeNoReplaceOrEscape(t *testing.T) {
	repo := repoWT(t)
	ctx := t.Context()
	mgr := NewManager(t.TempDir())
	writeWT(t, repo, ".gitignore", "local.txt\nignored/\ncopy.txt\nnested/\nprivate.txt\n")
	writeWT(t, repo, ".worktreeinclude", "local.txt\nignored/a/b.txt\ncopy.txt\nnested/src.txt\nprivate.txt\nfile.txt\n")
	gitWT(t, repo, "add", ".gitignore", ".worktreeinclude")
	gitWT(t, repo, "commit", "-m", "include")
	info, err := mgr.Ensure(ctx, "proj", repo, "inc")
	mustWT(t, err)
	outside := t.TempDir()
	mustWT(t, os.Symlink(outside, filepath.Join(info.Path, "ignored")))
	mustWT(t, os.Symlink(outside, filepath.Join(repo, "nested")))
	writeWT(t, outside, "src.txt", "outside")
	mustWT(t, os.MkdirAll(filepath.Join(repo, "ignored", "a"), 0700))
	writeWT(t, repo, "ignored/a/b.txt", "escape")
	writeWT(t, repo, "local.txt", "source")
	writeWT(t, info.Path, "local.txt", "existing")
	writeWT(t, repo, "private.txt", "password = hidden")
	mustWT(t, os.Link(filepath.Join(repo, "file.txt"), filepath.Join(repo, "copy.txt")))
	p, err := planIncludes(ctx, repo)
	mustWT(t, err)
	copied, err := p.copy(ctx, repo, info.Path)
	mustWT(t, err)
	if len(copied) != 0 || len(p.skipped) != 6 {
		t.Fatal(copied, p.skipped)
	}
	if _, err := os.Stat(filepath.Join(outside, "a")); !os.IsNotExist(err) {
		t.Fatal("mkdir escaped")
	}
	raw, err := os.ReadFile(filepath.Join(info.Path, "local.txt"))
	mustWT(t, err)
	if string(raw) != "existing" {
		t.Fatal("overwrote existing file")
	}
	for _, path := range []string{".env", ".env.local", ".npmrc", ".netrc", "id_ed25519", ".pi/settings.json", ".git/HEAD", ".botsteam/config", "../a", "a/*", "C:/win", "a\tb", "a/../b", "keys/private.key"} {
		if validInclude(path) {
			t.Fatal("accepted", path)
		}
	}
}
func TestWorktreeDiskCapacityAndOptIn(t *testing.T) {
	repo := repoWT(t)
	ctx := t.Context()
	mgr := NewManager(t.TempDir())
	var volume string
	mgr.available = func(dir string) (int64, error) { volume = dir; return 1, nil }
	plan, err := mgr.PlanCreate(ctx, "proj", repo, "low")
	var warning *DiskWarning
	if !errors.As(err, &warning) || warning.Code != "insufficient_disk_space" || warning.RequiredBytes != DiskReserveBytes+4 || warning.EstimatedBytes != 3 || filepath.Base(volume) != "proj" {
		t.Fatal(err, warning, volume)
	}
	if _, err = os.Stat(filepath.Join(volume, "low")); !os.IsNotExist(err) {
		t.Fatal("created before capacity confirmation")
	}
	mgr.available = func(string) (int64, error) { return 0, os.ErrPermission }
	_, err = mgr.Ensure(ctx, "proj", repo, "low")
	if !errors.As(err, &warning) || warning.Code != "disk_space_unknown" {
		t.Fatal(err)
	}
	if plan == nil || plan.BaseCommit == "" || plan.RepositoryIdentity == "" {
		t.Fatal("missing identity for confirmation")
	}
	opts := Options{BaseCommit: plan.BaseCommit, RepositoryIdentity: plan.RepositoryIdentity, AllowLowDiskSpace: true, CreateOnly: true}
	info, err := mgr.EnsureWithOptions(ctx, "proj", repo, "low", opts)
	mustWT(t, err)
	if info.DiskOverride == nil {
		t.Fatal("missing override receipt")
	}
	if _, err = mgr.EnsureWithOptions(ctx, "proj", repo, "low", opts); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	opts.BaseCommit = "HEAD"
	if _, err = mgr.EnsureWithOptions(ctx, "proj", repo, "floating", opts); !errors.Is(err, ErrIdentity) {
		t.Fatal(err)
	}
}
func TestWorktreeConcurrentApproval(t *testing.T) {
	repo := repoWT(t)
	data := t.TempDir()
	mustWT(t, os.Mkdir(filepath.Join(repo, ".botsteam"), 0700))
	writeWT(t, repo, configRelPath, `{"setup":"echo example"}`)
	mgr := NewManager(data)
	results := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		go func() {
			m := NewManager(data)
			_, sha, _ := m.InspectScripts(id, repo)
			_, err := m.ApproveScripts(id, repo, sha)
			results <- err
		}()
	}
	mustWT(t, <-results)
	mustWT(t, <-results)
	for _, id := range []string{"one", "two"} {
		if _, _, ok := mgr.InspectScripts(id, repo); !ok {
			t.Fatal("lost approval", id)
		}
	}
	writeWT(t, repo, configRelPath, `{"setup":"echo changed"}`)
	if _, _, ok := mgr.InspectScripts("one", repo); ok {
		t.Fatal("approval survived script change")
	}
}
func TestWorktreeGitCancellationAndLimit(t *testing.T) {
	repo := repoWT(t)
	if _, err := gitref.ManagedGit(t.Context(), repo, nil, 2, "rev-parse", "HEAD"); !errors.Is(err, gitref.ErrTooLarge) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	if _, err := gitref.ManagedGit(ctx, repo, nil, 1024, "-c", "alias.pause=!sleep 20", "pause"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
