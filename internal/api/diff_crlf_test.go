package api

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
)

// Git for Windows checks LF blobs out as CRLF; the diff must show only the
// real edit, like `git diff`, instead of every line as changed.
func TestWindowsCRLFCheckoutDiffsLikeGit(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("CRLF checkout normalization applies to Windows working trees only")
	}
	dir := repo(t)
	write(t, filepath.Join(dir, "a.txt"), "one\ntwo\nthree\n")
	write(t, filepath.Join(dir, "crlf.txt"), "x\r\ny\r\n")
	runGit(t, dir, "-c", "core.autocrlf=false", "add", ".")
	runGit(t, dir, "commit", "-qm", "base")
	ctx := context.Background()

	write(t, filepath.Join(dir, "a.txt"), "one\r\ntwo\r\nthree\r\n")
	if d, err := computeFileDiff(ctx, dir, "a.txt"); err != nil || d.Status != "unchanged" {
		t.Fatalf("CRLF checkout of an unchanged LF blob: %+v %v", d, err)
	}
	write(t, filepath.Join(dir, "a.txt"), "one\r\nTWO\r\nthree\r\n")
	d, err := computeFileDiff(ctx, dir, "a.txt")
	if want := "@@ -1,3 +1,3 @@\n one\n-two\n+TWO\n three\n"; err != nil || d.Diff != want || d.Additions != 1 || d.Deletions != 1 {
		t.Fatalf("CRLF checkout edit = %+v %v", d, err)
	}
	// A blob committed with CRLF is compared byte for byte.
	write(t, filepath.Join(dir, "crlf.txt"), "x\ny\n")
	if d, err := computeFileDiff(ctx, dir, "crlf.txt"); err != nil || d.Status != "modified" || d.Additions != 2 {
		t.Fatalf("CRLF blob converted to LF must stay modified: %+v %v", d, err)
	}
}
