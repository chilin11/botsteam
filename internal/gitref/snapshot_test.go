package gitref

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt", ".gitignore")
	run("commit", "-m", "initial commit")
	return dir
}

func TestTurnBeforeIsCreateOnlyAndAfterCanAdvance(t *testing.T) {
	ctx, dir := context.Background(), initTestRepo(t)
	capture := func(stage string) string {
		t.Helper()
		oid, err := CaptureTurnRef(ctx, dir, "team", stage)
		if err != nil {
			t.Fatal(err)
		}
		return oid
	}
	before := capture("before")
	firstAfter := capture("after")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("member change\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := capture("before"); got != before {
		t.Fatalf("reentry replaced baseline: %s -> %s", before, got)
	}
	lastAfter := capture("after")
	base, target, err := ReviewTrees(ctx, dir, "team")
	if err != nil || base != before || target != lastAfter || target == firstAfter {
		t.Fatalf("before=%s after=%s firstAfter=%s err=%v", base, target, firstAfter, err)
	}
}

func TestCaptureTurnRefScratchIndexAndOverview(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	// Stage a user change in real index to prove CaptureTurnRef never touches it.
	if err := os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("user staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", dir, "add", "staged.txt").CombinedOutput(); err != nil {
		t.Fatalf("stage: %v %s", err, out)
	}

	beforeOID, err := CaptureTurnRef(ctx, dir, "task_snap_1", "before")
	if err != nil || beforeOID == "" {
		t.Fatalf("capture before: %q %v", beforeOID, err)
	}
	// Simulate shell/ACP edit plus ignored file.
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("line1\nline2-edited\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new_shell.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored.log"), []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	afterOID, err := CaptureTurnRef(ctx, dir, "task_snap_1", "after")
	if err != nil || afterOID == "" || afterOID == beforeOID {
		t.Fatalf("capture after: before=%q after=%q err=%v", beforeOID, afterOID, err)
	}
	// Verify real git index still only has staged.txt staged (not new_shell.go).
	cached, err := runGit(ctx, dir, nil, 4096, "diff", "--cached", "--name-only")
	if err != nil || string(cached) != "staged.txt\n" {
		t.Fatalf("real git index mutated: %q err=%v", string(cached), err)
	}
	changes, found, err := TurnChanges(ctx, dir, "task_snap_1")
	if err != nil || !found || len(changes) != 2 {
		t.Fatalf("turn changes: found=%v err=%v changes=%+v", found, err, changes)
	}
	if changes[0].Path != "a.txt" || changes[0].Status != "modified" || changes[1].Path != "new_shell.go" || changes[1].Status != "added" {
		t.Fatalf("unexpected turn changes: %+v", changes)
	}
	ov, err := Overview(ctx, dir, "task_snap_1")
	if err != nil || !ov.IsGit || !ov.HasTurnRef || len(ov.Commits) != 1 || ov.Branch != "main" {
		t.Fatalf("overview: %+v err=%v", ov, err)
	}
	base, target, label, err := ResolveSourceRefs(ctx, dir, "turn", "task_snap_1", "")
	if err != nil || base != beforeOID || target != afterOID || label != "turn_snapshot" {
		t.Fatalf("resolve turn refs: %q %q %q %v", base, target, label, err)
	}
	blob, ok, err := ReadBlob(ctx, dir, target, "new_shell.go", 65536)
	if err != nil || !ok || string(blob) != "package x\n" {
		t.Fatalf("read blob: ok=%v err=%v data=%q", ok, err, string(blob))
	}
}

// Refs must be pruned oldest-first. Task IDs are random hex, so ordering by
// name (what --sort=committerdate fell back to for bare tree refs) could
// delete the turn that was just captured.
func TestPruneOldRefsKeepsNewestTurns(t *testing.T) {
	ctx := context.Background()
	dir := initTestRepo(t)
	treeRaw, err := runGit(ctx, dir, nil, 256, "rev-parse", "HEAD^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(string(treeRaw))
	tagRef := func(name string, when int) {
		body := fmt.Sprintf("object %s\ntype tree\ntag botsteam-turn\ntagger BotsTeam <botsteam@localhost> %d +0000\n\nx\n", tree, when)
		oid, err := runGitInput(ctx, dir, nil, strings.NewReader(body), 256, "mktag")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := runGit(ctx, dir, nil, 256, "update-ref", RefPrefix+name+"/before", strings.TrimSpace(string(oid))); err != nil {
			t.Fatal(err)
		}
	}
	// A legacy ref straight to a tree (pre-tag format) has no date.
	if _, err := runGit(ctx, dir, nil, 256, "update-ref", RefPrefix+"task_legacy/before", tree); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxRetainedRef*2; i++ {
		tagRef(fmt.Sprintf("task_%03d", i), 1_000_000+i)
	}
	tagRef("task_zzz_newest", 2_000_000) // alphabetically last, chronologically newest
	if err := ProtectRecovery(ctx, dir, "protected", tree, tree); err != nil {
		t.Fatal(err)
	}
	pruneOldRefs(ctx, dir)
	if err := VerifyRecovery(ctx, dir, "protected", tree, tree); err != nil {
		t.Fatal("recovery was pruned", err)
	}
	if _, ok := ResolveRef(ctx, dir, RefPrefix+"task_zzz_newest/before^{tree}"); !ok {
		t.Fatal("newest turn ref was pruned")
	}
	if _, ok := ResolveRef(ctx, dir, RefPrefix+"task_legacy/before"); ok {
		t.Fatal("undated legacy ref should be pruned first")
	}
	if _, ok := ResolveRef(ctx, dir, RefPrefix+"task_000/before"); ok {
		t.Fatal("oldest dated ref should be pruned")
	}
	out, _ := runGit(ctx, dir, nil, 1<<20, "for-each-ref", "--format=%(refname)", RefPrefix)
	if n := len(strings.Split(strings.TrimSpace(string(out)), "\n")); n != maxRetainedRef*2 {
		t.Fatalf("retained %d refs, want %d", n, maxRetainedRef*2)
	}
	// Turn refs stay out of history graphs.
	if log, _ := runGit(ctx, dir, nil, 1<<20, "log", "--all", "--format=%s"); strings.TrimSpace(string(log)) != "initial commit" {
		t.Fatalf("turn refs leaked into git log --all: %q", log)
	}
}
