package api

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func evalSymlinks(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("eval symlinks %q: %v", path, err)
	}
	return resolved
}

func repo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := evalSymlinks(t, t.TempDir())
	runGit(t, dir, "init", "-q")
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiffStatusesFollowGitHead(t *testing.T) {
	dir := repo(t)
	write(t, filepath.Join(dir, "clean.go"), "a\nb\n")
	write(t, filepath.Join(dir, "edit.go"), "one\ntwo\nthree\n")
	write(t, filepath.Join(dir, "gone.go"), "x\ny\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "base")
	write(t, filepath.Join(dir, "edit.go"), "one\nTWO\nthree\nfour\n")
	write(t, filepath.Join(dir, "new.go"), "fresh\n")
	os.Remove(filepath.Join(dir, "gone.go"))
	ctx := context.Background()

	clean, err := computeFileDiff(ctx, dir, "clean.go")
	if err != nil || clean.Status != "unchanged" || clean.Diff != "" || clean.Additions != 0 {
		t.Fatalf("clean tracked file must be unchanged, not a fake addition: %+v %v", clean, err)
	}
	edit, err := computeFileDiff(ctx, dir, "edit.go")
	want := "@@ -1,3 +1,4 @@\n one\n-two\n+TWO\n three\n+four\n"
	if err != nil || edit.Status != "modified" || edit.Diff != want || edit.Additions != 2 || edit.Deletions != 1 {
		t.Fatalf("edit = %+v %v\nwant %q", edit, err, want)
	}
	added, _ := computeFileDiff(ctx, dir, "new.go")
	if added.Status != "added" || added.Diff != "@@ -0,0 +1,1 @@\n+fresh\n" {
		t.Fatalf("added = %+v", added)
	}
	gone, err := computeFileDiff(ctx, dir, "gone.go")
	if err != nil || gone.Status != "deleted" || gone.Deletions != 2 || gone.Diff != "@@ -1,2 +0,0 @@\n-x\n-y\n" {
		t.Fatalf("deleted file must still show its removal: %+v %v", gone, err)
	}
	if _, err = computeFileDiff(ctx, dir, "missing.go"); err != errNoSuchFile {
		t.Fatalf("missing = %v", err)
	}
	plain := evalSymlinks(t, t.TempDir())
	write(t, filepath.Join(plain, "a.txt"), "hi\n")
	if d, err := computeFileDiff(ctx, plain, "a.txt"); err != nil || d.Status != "added" || d.Baseline != "none" {
		t.Fatalf("non-git project = %+v %v", d, err)
	}
}

func TestDiffNeverRunsRepoConfiguredProgramsOrGlobs(t *testing.T) {
	dir := repo(t)
	marker := filepath.Join(t.TempDir(), "ran")
	write(t, filepath.Join(dir, ".gitattributes"), "*.txt diff=evil\n")
	write(t, filepath.Join(dir, "a.txt"), "base\n")
	write(t, filepath.Join(dir, "secret.env"), "TOKEN=abc\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "base")
	runGit(t, dir, "config", "diff.evil.textconv", "touch "+marker+"; cat")
	runGit(t, dir, "config", "diff.external", "touch "+marker)
	runGit(t, dir, "config", "core.fsmonitor", "touch "+marker+"; true")
	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	d, err := computeFileDiff(context.Background(), dir, "a.txt")
	if err != nil || d.Diff != "@@ -1,1 +1,1 @@\n-base\n+changed\n" {
		t.Fatalf("diff = %+v %v", d, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("repository-configured program executed during diff")
	}
	for _, glob := range []string{"*", "*.env", ":(glob)*"} {
		if d, err := computeFileDiff(context.Background(), dir, glob); err == nil && strings.Contains(d.Diff, "TOKEN") {
			t.Fatalf("pathspec %q leaked another file: %+v", glob, d)
		}
	}
}

func TestDiffRejectsSpecialFilesAndBoundsSize(t *testing.T) {
	dir := repo(t)
	fifo := filepath.Join(dir, "pipe")
	if err := makeFifoForTest(fifo); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() { _, err := computeFileDiff(context.Background(), dir, "pipe"); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO must be rejected")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FIFO blocked the diff request")
	}
	if _, err := computeFileDiff(context.Background(), dir, "."); err == nil {
		t.Fatal("directory must be rejected")
	}
	write(t, filepath.Join(dir, "big.txt"), strings.Repeat("line\n", maxFileBytes/5+10))
	if d, err := computeFileDiff(context.Background(), dir, "big.txt"); err != nil || !d.Truncated || d.Diff != "" {
		t.Fatalf("oversize = %+v %v", d, err)
	}
	write(t, filepath.Join(dir, "bin.dat"), "a\x00b")
	if d, err := computeFileDiff(context.Background(), dir, "bin.dat"); err != nil || !d.Binary || d.Diff != "" {
		t.Fatalf("binary = %+v %v", d, err)
	}
}

// Applying the produced hunks to the old text must reproduce the new text.
func TestUnifiedDiffRoundTrips(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for round := 0; round < 300; round++ {
		old := make([]string, r.Intn(40))
		for i := range old {
			old[i] = string(rune('a' + r.Intn(5)))
		}
		next := append([]string{}, old...)
		for e := r.Intn(8); e > 0; e-- {
			switch pos := r.Intn(len(next) + 1); r.Intn(3) {
			case 0:
				next = append(next[:pos], append([]string{"N"}, next[pos:]...)...)
			case 1:
				if pos < len(next) {
					next = append(next[:pos], next[pos+1:]...)
				}
			default:
				if pos < len(next) {
					next[pos] = "M"
				}
			}
		}
		text, _, _, ok := unifiedDiff(old, next)
		if !ok {
			t.Fatal("small diff should not be truncated")
		}
		if got := apply(t, old, text); strings.Join(got, "\n") != strings.Join(next, "\n") {
			t.Fatalf("round %d: patch did not round-trip\nold=%v\nnew=%v\ngot=%v\n%s", round, old, next, got, text)
		}
	}
	many := make([]string, 6000)
	other := make([]string, 6000)
	for i := range many {
		many[i], other[i] = "a"+string(rune(i)), "b"+string(rune(i))
	}
	if _, _, _, ok := unifiedDiff(many, other); ok {
		t.Fatal("pathological edit distance must be bounded and reported as truncated")
	}
}

func apply(t *testing.T, old []string, patch string) []string {
	out, pos := []string{}, 0
	for _, line := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "@@") {
			var oldStart, oldCount, newStart, newCount int
			if _, err := fmtSscanf(line, &oldStart, &oldCount, &newStart, &newCount); err != nil {
				t.Fatalf("bad header %q", line)
			}
			start := oldStart - 1
			if oldCount == 0 {
				start = oldStart
			}
			out = append(out, old[pos:start]...)
			pos = start
			continue
		}
		switch line[0] {
		case ' ':
			out = append(out, old[pos])
			pos++
		case '-':
			pos++
		case '+':
			out = append(out, line[1:])
		}
	}
	return append(out, old[pos:]...)
}

func fmtSscanf(line string, a, b, c, d *int) (int, error) {
	return fmt.Sscanf(line, "@@ -%d,%d +%d,%d @@", a, b, c, d)
}
