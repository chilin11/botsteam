package gitref

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTurnReviewBlobMetadata(t *testing.T) {
	dir := initTestRepo(t)
	ctx := t.Context()
	before, err := CaptureTurnRef(ctx, dir, "metadata", "before")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	name := "新增 a.txt"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := CaptureTurnRef(ctx, dir, "metadata", "after")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := ReviewChanges(ctx, dir, before, after)
	if err != nil || len(changes) != 2 {
		t.Fatal(changes, err)
	}
	sizes := ReviewBlobSizes(ctx, dir, changes)
	for _, c := range changes {
		present, missing, want := c.Before, c.After, int64(len("line1\nline2\n"))
		if c.Path == name {
			present, missing, want = c.After, c.Before, 4
		}
		if !present.Exists || present.Mode != "100644" || len(present.OID) != 40 || sizes[present.OID] != want || missing.Exists || missing.Mode != "000000" {
			t.Fatal(c, sizes)
		}
	}
}
