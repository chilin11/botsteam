package api

import (
	"context"
	"path/filepath"
	"testing"
)

// An autocrlf checkout must show only the real edit, not the line endings.
func TestCRLFCheckoutDiffsLikeGit(t *testing.T) {
	dir := repo(t)
	write(t, filepath.Join(dir, "a.txt"), "one\ntwo\nthree\n")
	write(t, filepath.Join(dir, "crlf.txt"), "x\r\ny\r\n")
	runGit(t, dir, "-c", "core.autocrlf=false", "add", ".")
	runGit(t, dir, "commit", "-qm", "base")
	runGit(t, dir, "config", "core.autocrlf", "true")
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

func TestDiffRespectsPathLineEndingAttributes(t *testing.T) {
	dir := repo(t)
	runGit(t, dir, "config", "core.autocrlf", "false")
	write(t, filepath.Join(dir, ".gitattributes"), "*.txt text=auto eol=crlf\n*.raw -text eol=crlf\n")
	write(t, filepath.Join(dir, "nested", ".gitattributes"), "\"raw bytes.txt\" binary\n")
	cases := []struct {
		path, status string
		changes      int
	}{
		{"auto.txt", "unchanged", 0},
		{"nested/raw bytes.txt", "modified", 2}, // nested binary macro defeats the parent rule
		{"explicit.raw", "modified", 2},         // -text prevails over eol
		{"unspecified.dat", "modified", 2},      // neither attributes nor autocrlf
	}
	for _, tc := range cases {
		write(t, filepath.Join(dir, tc.path), "one\ntwo\n")
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-qm", "base")
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			write(t, filepath.Join(dir, tc.path), "one\r\ntwo\r\n")
			d, err := computeFileDiff(context.Background(), dir, tc.path)
			if err != nil || d.Status != tc.status || d.Additions != tc.changes || d.Deletions != tc.changes {
				t.Fatalf("line ending diff = %+v %v", d, err)
			}
		})
	}
}
