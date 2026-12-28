package worktree

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAbsentRequiresReachableStorage(t *testing.T) {
	m, b := finishFixture(t)
	ctx := t.Context()
	mustWT(t, m.Remove(ctx, b.ProjectID, b.RepositoryRoot, b.Scope))
	confirm := func() error {
		return m.ConfirmAbsent(ctx, b.ProjectID, b.RepositoryRoot, b.Scope, b.RepositoryIdentity, b.CanonicalRoot)
	}
	mustWT(t, confirm())
	data := filepath.Dir(m.baseDir)
	offline := data + "-offline"
	mustWT(t, os.Rename(data, offline))
	defer func() { mustWT(t, os.Rename(offline, data)) }()
	if err := confirm(); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := m.Inventory(); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := m.List(b.ProjectID, b.RepositoryRoot); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestRemovalBlocksPausedOperations(t *testing.T) {
	m, b := finishFixture(t)
	ctx := t.Context()
	plan, err := m.PlanFinish(ctx, b, "discard", "", 0)
	mustWT(t, err)
	_, dir, err := checkout(ctx, b.CanonicalRoot)
	mustWT(t, err)
	for _, marker := range []string{"MERGE_HEAD", "AUTO_MERGE", "MERGE_AUTOSTASH", "REBASE_HEAD", "rebase-merge", "rebase-apply"} {
		t.Run(marker, func(t *testing.T) {
			path := filepath.Join(dir, marker)
			if marker == "rebase-merge" || marker == "rebase-apply" {
				mustWT(t, os.Mkdir(path, 0700))
				writeWT(t, path, "autostash", b.BaseCommit)
			} else {
				writeWT(t, dir, marker, b.BaseCommit)
			}
			defer os.RemoveAll(path)
			if err := m.RemoveConfirmed(ctx, b, plan); !errors.Is(err, ErrPaused) {
				t.Fatal(err)
			}
			if err := m.Remove(ctx, b.ProjectID, b.RepositoryRoot, b.Scope); !errors.Is(err, ErrPaused) {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRemovalRejectsGitlinkAndObstruction(t *testing.T) {
	m, b := finishFixture(t)
	ctx := t.Context()
	root := b.CanonicalRoot
	gitWT(t, root, "update-index", "--add", "--cacheinfo", "160000,"+b.BaseCommit+",module")
	check := func(want error) {
		t.Helper()
		if _, err := m.PlanFinish(ctx, b, "discard", "", 0); !errors.Is(err, want) {
			t.Fatal(err)
		}
		if err := m.Remove(ctx, b.ProjectID, b.RepositoryRoot, b.Scope); !errors.Is(err, want) {
			t.Fatal(err)
		}
	}
	check(ErrGitlink)
	gitWT(t, root, "commit", "-m", "add gitlink")
	gitWT(t, root, "update-index", "--force-remove", "module")
	check(ErrGitlink)
	gitWT(t, root, "reset", "--hard", b.BaseCommit)
	blocked := filepath.Join(root, "file.txt")
	mustWT(t, os.Remove(blocked))
	mustWT(t, os.Mkdir(blocked, 0700))
	writeWT(t, blocked, "local", "retain")
	check(ErrObstructed)
	if data, err := os.ReadFile(filepath.Join(blocked, "local")); err != nil || string(data) != "retain" {
		t.Fatal(err)
	}
}
