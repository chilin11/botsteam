package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorktreeEnsureIncludesAndScriptApproval(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\nlocal.txt\nlinked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Add a symlink parent directory escaping outside repo to verify copyWorktreeIncludes blocks it.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".worktreeinclude"), []byte("local.txt\n.env\n../escape\nlinked/secret.env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("TOKEN=local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "local.txt"), []byte("theme=blue\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".botsteam"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".botsteam", "worktree.json"), []byte(`{"setup":"echo setup_ok"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "main.go", ".gitignore", ".worktreeinclude", ".botsteam/worktree.json")
	run("commit", "-m", "init")

	mgr := NewManager(t.TempDir())
	info, err := mgr.Ensure(ctx, "proj_1", repo, "conv_a")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !info.RequiresScriptApproval || info.ScriptApproved || info.ScriptSHA == "" {
		t.Fatalf("expected unapproved repo script to require explicit approval: %+v", info)
	}
	if len(info.CopiedIncludes) != 1 || info.CopiedIncludes[0] != "local.txt" {
		t.Fatalf("expected only safe local.txt copied (symlink parent must be rejected), got %+v", info.CopiedIncludes)
	}
	if _, err := os.Stat(filepath.Join(info.Path, "linked", "secret.env")); !os.IsNotExist(err) {
		t.Fatal("symlink parent escaped repoRoot during .worktreeinclude copy")
	}
	if got, err := os.ReadFile(filepath.Join(info.Path, "local.txt")); err != nil || string(got) != "theme=blue\n" {
		t.Fatal("ignored file not copied", err)
	}
	if _, err := os.Lstat(filepath.Join(info.Path, ".env")); !os.IsNotExist(err) {
		t.Fatal("credential copied")
	}
	if len(info.SkippedIncludes) != 3 {
		t.Fatal(info.SkippedIncludes)
	}
	// Unapproved setup script must refuse execution.
	if _, err := mgr.RunApprovedSetup(ctx, "proj_1", repo, "conv_a"); err == nil {
		t.Fatal("expected unapproved setup script to be rejected")
	}
	// Wrong SHA fails approval.
	if _, err := mgr.ApproveScripts("proj_1", repo, "deadbeef"); err == nil {
		t.Fatal("expected mismatched script SHA to fail approval")
	}
	if ok, err := mgr.ApproveScripts("proj_1", repo, info.ScriptSHA); err != nil || !ok {
		t.Fatalf("ApproveScripts: ok=%v err=%v", ok, err)
	}
	out, err := mgr.RunApprovedSetup(ctx, "proj_1", repo, "conv_a")
	if err != nil || out != "setup_ok\n" {
		t.Fatalf("RunApprovedSetup after approval: out=%q err=%v", out, err)
	}
	listed, err := mgr.List("proj_1", repo)
	if err != nil || len(listed) != 1 || !listed[0].ScriptApproved || listed[0].RequiresScriptApproval {
		t.Fatalf("List after approval: %+v err=%v", listed, err)
	}
	if err := mgr.Remove(ctx, "proj_1", repo, "conv_a"); err == nil {
		t.Fatal("ignored content removed without confirmation")
	}
	if err := os.Remove(filepath.Join(info.Path, "local.txt")); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Remove(ctx, "proj_1", repo, "conv_a"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	listed, _ = mgr.List("proj_1", repo)
	if len(listed) != 0 {
		t.Fatalf("expected 0 worktrees after remove, got %d", len(listed))
	}
}
