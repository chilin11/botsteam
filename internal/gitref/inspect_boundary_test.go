package gitref

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectMissingGit(t *testing.T) {
	root := initTestRepo(t)
	t.Setenv("PATH", t.TempDir())
	if _, err := Inspect(t.Context(), root, InspectOptions{}); !errors.Is(err, ErrGitUnavailable) {
		t.Fatal(err)
	}
}

func TestInspectRefusesIndexLink(t *testing.T) {
	root := initTestRepo(t)
	index := filepath.Join(root, ".git", "index")
	if err := os.Rename(index, index+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(index+".real", index); err != nil {
		t.Skip(err)
	}
	if _, err := Inspect(t.Context(), root, InspectOptions{}); !errors.Is(err, ErrInspectUnavailable) {
		t.Fatal(err)
	}
}
