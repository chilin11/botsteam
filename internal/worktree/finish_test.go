package worktree

import (
	"botsteam/internal/core"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func finishFixture(t *testing.T) (*Manager, core.ExecutionBinding) {
	repo := repoWT(t)
	m := NewManager(t.TempDir())
	x, err := m.Ensure(t.Context(), "project", repo, "scope")
	mustWT(t, err)
	return m, core.ExecutionBinding{ID: "wb_test", Generation: 1, Scope: x.Scope, ProjectID: x.ProjectID, CanonicalRoot: x.CanonicalRoot, RepositoryRoot: x.RepositoryRoot, RepositoryIdentity: x.RepositoryIdentity, CommonDir: x.CommonDir, WorktreeIdentity: x.WorktreeIdentity, BaseCommit: x.BaseCommit, BaseTree: x.BaseTree}
}
func TestWorkspaceFinishCommitAndDirty(t *testing.T) {
	for _, action := range []string{"merge", "branch", "discard"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			m, b := finishFixture(t)
			repo, root := b.RepositoryRoot, b.CanonicalRoot
			writeWT(t, root, "file.txt", "committed")
			gitWT(t, root, "commit", "-am", "work")
			writeWT(t, root, "staged", "stage")
			gitWT(t, root, "add", "staged")
			writeWT(t, root, "added", "unstaged")
			branch := ""
			if action == "branch" {
				branch = "feature/ok"
				writeWT(t, repo, "file.txt", "dirty")
			}
			if action == "merge" {
				writeWT(t, repo, "other", "upstream")
				gitWT(t, repo, "add", "other")
				gitWT(t, repo, "commit", "-m", "diverged")
			}
			before := gitWT(t, root, "status", "--porcelain")
			p, err := m.PlanFinish(ctx, b, action, branch, 0)
			mustWT(t, err)
			if p.Changed != 3 || p.Unmerged != 3 || p.Untracked != 1 {
				t.Fatal(p)
			}
			if before != gitWT(t, root, "status", "--porcelain") {
				t.Fatal("modified source index")
			}
			mustWT(t, m.ValidateFinish(ctx, b, p))
			mustWT(t, m.Publish(ctx, b, p, "op"))
			if action != "discard" {
				for _, name := range []string{"file.txt", "added", "staged"} {
					if gitWT(t, repo, "show", p.Result+":"+name) == "" {
						t.Fatal(name)
					}
				}
			}
			if action == "branch" {
				if gitWT(t, repo, "rev-parse", "HEAD") != b.BaseCommit || gitWT(t, repo, "rev-parse", branch) != p.Result {
					t.Fatal("branch publication")
				}
				data, _ := os.ReadFile(filepath.Join(repo, "file.txt"))
				if string(data) != "dirty" {
					t.Fatal("main overwritten")
				}
			}
			if action == "merge" && gitWT(t, repo, "show", "HEAD:other") != "upstream" {
				t.Fatal("upstream lost")
			}
			mustWT(t, m.RemoveConfirmed(ctx, b, p))
			if _, err = os.Stat(root); !os.IsNotExist(err) {
				t.Fatal("worktree remains")
			}
		})
	}
}
func TestWorkspaceFinishRefusesConflictAndDrift(t *testing.T) {
	ctx := t.Context()
	m, b := finishFixture(t)
	root, repo := b.CanonicalRoot, b.RepositoryRoot
	writeWT(t, root, "file.txt", "mine")
	p, err := m.PlanFinish(ctx, b, "merge", "", 0)
	mustWT(t, err)
	writeWT(t, repo, "file.txt", "theirs")
	if err = m.ValidateFinish(ctx, b, p); !errors.Is(err, ErrDirty) {
		t.Fatal(err)
	}
	gitWT(t, repo, "commit", "-am", "theirs")
	if err = m.ValidateFinish(ctx, b, p); !errors.Is(err, ErrTargetHead) {
		t.Fatal(err)
	}
	head := gitWT(t, repo, "rev-parse", "HEAD")
	index := gitWT(t, repo, "ls-files", "--stage")
	conflict, err := m.PlanFinish(ctx, b, "merge", "", 0)
	if !errors.Is(err, ErrConflict) || len(conflict.Conflicts) != 1 || conflict.Conflicts[0] != "file.txt" {
		t.Fatal(err, conflict)
	}
	if gitWT(t, repo, "rev-parse", "HEAD") != head || gitWT(t, repo, "ls-files", "--stage") != index || gitWT(t, repo, "status", "--porcelain") != "" {
		t.Fatal("conflict changed main")
	}
	writeWT(t, root, ".gitignore", "cache\n")
	writeWT(t, root, "cache", "one")
	p, err = m.PlanFinish(ctx, b, "discard", "", 0)
	mustWT(t, err)
	if p.Ignored != 1 {
		t.Fatal(p)
	}
	writeWT(t, root, "cache", "two")
	if err = m.ValidateFinish(ctx, b, p); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	for _, name := range []string{"main", "-bad", "a..b", "refs/heads/ok", "botsteam/unsafe", "HEAD", strings.Repeat("a", 220)} {
		if validateBranch(ctx, repo, name) == nil {
			t.Fatal(name)
		}
	}
}

func TestWorkspaceFinishIgnoredCollisionAndStagedDivergence(t *testing.T) {
	ctx := t.Context()
	m, b := finishFixture(t)
	root, repo := b.CanonicalRoot, b.RepositoryRoot
	writeWT(t, repo, ".gitignore", "cache.txt\n")
	gitWT(t, repo, "add", ".gitignore")
	gitWT(t, repo, "commit", "-m", "ignore")
	writeWT(t, repo, "cache.txt", "preserve")
	writeWT(t, root, "cache.txt", "new")
	if _, err := m.PlanFinish(ctx, b, "merge", "", 0); !errors.Is(err, ErrDirty) {
		t.Fatal(err)
	}
	writeWT(t, root, "file.txt", "staged")
	gitWT(t, root, "add", "file.txt")
	writeWT(t, root, "file.txt", "worktree")
	p, err := m.PlanFinish(ctx, b, "branch", "save", 0)
	mustWT(t, err)
	if len(p.ExcludedPaths) != 1 || p.ExcludedPaths[0] != "file.txt" {
		t.Fatal(p)
	}
	mustWT(t, m.Publish(ctx, b, p, "op"))
	if m.RemoveConfirmed(ctx, b, p) == nil {
		t.Fatal("discarded a staged version")
	}
	if got := gitWT(t, root, "show", ":file.txt"); got != "staged" {
		t.Fatal(got)
	}
	if got := gitWT(t, repo, "show", "save:file.txt"); got != "worktree" {
		t.Fatal(got)
	}
	data, err := os.ReadFile(filepath.Join(repo, "cache.txt"))
	mustWT(t, err)
	if string(data) != "preserve" {
		t.Fatal("ignored collision")
	}
}
