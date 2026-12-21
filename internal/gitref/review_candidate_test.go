package gitref

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewCandidateUnpublishedAndRaw(t *testing.T) {
	ctx, dir := t.Context(), initTestRepo(t)
	before, err := CaptureTurnRef(ctx, dir, "gate", "before")
	if err != nil {
		t.Fatal(err)
	}
	readIndex := func() []byte {
		raw, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	original := readIndex()
	if tree, err := ReviewCandidate(ctx, dir, "gate"); err != nil || tree != before {
		t.Fatal(tree, before, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	tree, err := ReviewCandidate(ctx, dir, "gate")
	if err != nil || tree == before {
		t.Fatal(tree, err)
	}
	if raw, exists, err := ReadReviewBlob(ctx, dir, tree, "new.txt", 64); err != nil || !exists || string(raw) != "new" {
		t.Fatal(string(raw), err)
	}
	if _, _, err := ReviewTrees(ctx, dir, "gate"); err == nil || !bytes.Equal(original, readIndex()) {
		t.Fatal("altered formal history or index")
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("*.txt filter=trap\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReviewCandidate(ctx, dir, "gate"); err == nil {
		t.Fatal("accepted conversion")
	}
	if _, err := runGit(ctx, dir, nil, 256, "config", "filter.trap.clean", "touch EXECUTED"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReviewCandidate(ctx, dir, "gate"); err == nil {
		t.Fatal("accepted filter")
	}
	if _, err := os.Stat(filepath.Join(dir, "EXECUTED")); !os.IsNotExist(err) {
		t.Fatal("ran filter")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ReviewCandidate(cancelled, dir, "gate"); err == nil {
		t.Fatal("accepted cancellation")
	}
	if ConfirmNonGit(ctx, dir) {
		t.Fatal("git checkout treated as plain folder")
	}
}
