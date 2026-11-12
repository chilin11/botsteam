//go:build linux || darwin

package api

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLocalDownloadRefusesLinksAndFIFO(t *testing.T) {
	s, root, write := newLocalDownloadFixture(t)
	write("dist/app.apk", []byte("fixture"))
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.apk"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"file-link.apk": filepath.Join(outside, "secret.apk"), "dir-link": outside, "inside-link.apk": "dist/app.apk"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(root, "pipe.apk"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file-link.apk", "dir-link/secret.apk", "inside-link.apk", "pipe.apk"} {
		for _, extra := range []string{"", "&check=1"} {
			w := localDownloadRequest(s, "/api/files/download", "local-download", name, extra)
			if w.Code != 403 || strings.Contains(w.Body.String(), outside) {
				t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
			}
		}
	}
	w := localDownloadRequest(s, "/api/files/download", "local-download", "", "&folder=1")
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil || len(archive.File) != 1 || archive.File[0].Name != "fixture/dist/app.apk" {
		t.Fatalf("zip: %v / %s", err, w.Body.String())
	}
}
