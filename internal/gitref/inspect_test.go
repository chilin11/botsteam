package gitref

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func inspectGit(t *testing.T, root string, args ...string) {
	t.Helper()
	if _, err := ManagedPlumbing(t.Context(), root, nil, maxOutputBytes, "", 1700000000, args...); err != nil {
		t.Fatalf("%s: %v", args[0], err)
	}
}
func inspectWrite(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}
func mustInspect(t *testing.T, root string, opts InspectOptions) InspectResult {
	t.Helper()
	res, err := Inspect(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestInspectWorkspace(t *testing.T) {
	root := t.TempDir()
	if got := mustInspect(t, root, InspectOptions{}); got.WorkspaceKind != "not_git" || got.Incomplete {
		t.Fatal(got)
	}
	inspectGit(t, root, "init", "-b", "main")
	inspectWrite(t, root, "first", "new\n")
	inspectGit(t, root, "add", "first")
	if got := mustInspect(t, root, InspectOptions{}); got.WorkspaceKind != "unborn" || got.Head != "" || got.Branch != "main" || got.Detached || got.Incomplete || len(got.Staged) != 1 || len(got.DiffStat) != 1 || len(got.RecentCommits) != 0 {
		t.Fatalf("%+v", got)
	}
	inspectGit(t, root, "commit", "-m", "initial")
	linked := filepath.Join(t.TempDir(), "linked tree")
	inspectGit(t, root, "worktree", "add", "-b", "linked", linked)
	got := mustInspect(t, linked, InspectOptions{})
	if got.WorkspaceKind != "worktree" || got.Branch != "linked" || got.Incomplete || got.Detached || len(got.Head) != 40 || len(got.RecentCommits) != 1 {
		t.Fatalf("%+v", got)
	}
	inspectGit(t, root, "checkout", "--detach")
	detached := mustInspect(t, root, InspectOptions{})
	if detached.WorkspaceKind != "normal" || !detached.Detached || detached.Branch != "" || detached.Head != got.Head || detached.Incomplete {
		t.Fatalf("%+v", detached)
	}
}

func TestInspectStatusAndStats(t *testing.T) {
	root := initTestRepo(t)
	name := "-中文 space.txt"
	if runtime.GOOS != "windows" {
		name += "\tline\nfile"
	}
	inspectWrite(t, root, name, "one\n")
	inspectGit(t, root, "add", "--", name)
	old, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	inspectWrite(t, root, name, "one\ntwo\n")
	inspectWrite(t, root, "new file", "untracked")
	if err = os.Remove(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}
	got := mustInspect(t, root, InspectOptions{})
	if got.Incomplete || got.Branch != "main" || !slices.Equal(got.Staged, []string{name}) || !slices.Equal(got.Untracked, []string{"new file"}) || !slices.Equal(got.Unstaged, []string{name, "a.txt"}) || len(got.Files) != 3 || len(got.DiffStat) != 3 || len(got.RecentCommits) != 1 || got.RecentCommits[0].Subject != "initial commit" {
		t.Fatalf("%+v", got)
	}
	if !got.DiffStat[0].Staged || got.DiffStat[0].Path != name || got.DiffStat[0].Additions != 1 || got.DiffStat[1].Staged || got.DiffStat[1].Additions != 1 || got.DiffStat[2].Deletions != 2 {
		t.Fatal(got.DiffStat)
	}
	now, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil || !bytes.Equal(old, now) {
		t.Fatal("changed index", err)
	}
	only := mustInspect(t, root, InspectOptions{Include: []string{"untracked"}})
	if len(only.Files) != 1 || !only.Files[0].Untracked || only.Head != "" || len(only.DiffStat) != 0 || len(only.RecentCommits) != 0 {
		t.Fatal(only)
	}
}

func TestInspectIsolation(t *testing.T) {
	root := initTestRepo(t)
	inspectWrite(t, root, ".gitattributes", "*.txt filter=trap diff=trap\n")
	inspectWrite(t, root, "a.txt", "modified file\n")
	inspectWrite(t, root, ".env.private", "sensitive")
	inspectGit(t, root, "add", ".env.private")
	inspectWrite(t, root, "blocked", "blocked")
	if runtime.GOOS != "windows" {
		if err := os.Symlink("a.txt", filepath.Join(root, "symlink")); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"filter.trap.clean", "filter.trap.process", "diff.external", "diff.trap.textconv", "diff.trap.command", "core.fsmonitor"} {
		inspectGit(t, root, "config", key, "touch EXECUTED")
	}
	t.Setenv("GIT_DIR", t.TempDir())
	t.Setenv("GIT_EXTERNAL_DIFF", "touch EXECUTED")
	got := mustInspect(t, root, InspectOptions{AllowPath: func(p string) bool { return p != "blocked" }})
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Incomplete || !slices.Contains(got.Unstaged, "a.txt") || len(got.DiffStat) != 1 || got.DiffStat[0].Path != "a.txt" || strings.Contains(string(data), ".env.private") || strings.Contains(string(data), "blocked") || strings.Contains(string(data), "symlink") {
		t.Fatal(string(data))
	}
	if _, err := os.Stat(filepath.Join(root, "EXECUTED")); !os.IsNotExist(err) {
		t.Fatal("executed repo code")
	}
	for _, name := range []string{"../escape", "/absolute", "dir/../file", ".git/config", ".npmrc", ".pi/settings.json", "nested/.env", "a//b"} {
		if (&inspectView{root: root}).allowed(name) {
			t.Fatal(name)
		}
	}
}

func TestInspectLimitsAndRedaction(t *testing.T) {
	root := initTestRepo(t)
	for _, msg := range []string{"second", "third", "fourth", strings.Repeat("长", 220), "token=must-not-leak"} {
		inspectGit(t, root, "commit", "--allow-empty", "-m", msg)
	}
	for i := range 270 {
		inspectWrite(t, root, fmt.Sprintf("file%03d", i), "")
	}
	got := mustInspect(t, root, InspectOptions{})
	if !got.Incomplete || len(got.Files) != 256 || len(got.RecentCommits) != 5 || got.RecentCommits[0].Subject != "[redacted]" || len([]rune(got.RecentCommits[1].Subject)) > 161 {
		t.Fatal(len(got.Files), got.RecentCommits)
	}
	got = mustInspect(t, root, InspectOptions{Include: []string{"recent_commits"}, Limit: 1})
	if len(got.RecentCommits) != 1 || len(got.Files) > 0 {
		t.Fatal(got)
	}
	for _, o := range []InspectOptions{{Limit: -1}, {Limit: 21}, {Include: []string{"status", "status"}}, {Include: []string{"--help"}}, {Include: []string{"HEAD"}}, {Include: []string{"cwd"}}} {
		if _, err := Inspect(t.Context(), root, o); !errors.Is(err, ErrInspectOptions) {
			t.Fatal(o, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Inspect(ctx, root, InspectOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Inspect(t.Context(), ".", InspectOptions{}); !errors.Is(err, ErrInspectUnavailable) {
		t.Fatal(err)
	}
}

func TestInspectConcurrent(t *testing.T) {
	root := initTestRepo(t)
	for i := range 4 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			got := mustInspect(t, root, InspectOptions{})
			if got.Incomplete || len(got.Files) != 0 || got.Branch != "main" || len(got.RecentCommits) != 1 {
				t.Fatal(got)
			}
		})
	}
}
