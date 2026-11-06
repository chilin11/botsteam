//go:build linux || darwin

package api

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/remotessh"
)

// textOnly hides the chunk reader, as an older helper would.
type textOnly struct{ remotessh.WorkspaceIO }

func TestRemotePreviewReadsBinaryAssetsAndBoundsSize(t *testing.T) {
	w, apk := downloadFixture(t)
	ctx := context.Background()
	root := w.Ref().CanonicalRoot
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0, 0xff, 0x10}, remotessh.MaxChunkBytes/2)...)
	if err := os.WriteFile(filepath.Join(root, "shot.png"), png, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readRemotePreview(ctx, w, "shot.png")
	if err != nil || !bytes.Equal(got, png) {
		t.Fatalf("multi-chunk binary preview must be exact: %v", err)
	}
	if got, err := readRemotePreview(ctx, w, "build/app.apk"); err != nil || !bytes.Equal(got, apk) {
		t.Fatalf("binary asset: %v", err)
	}
	if err := remotePreviewSize(ctx, w, "shot.png"); err != nil {
		t.Fatalf("size check: %v", err)
	}
	big := make([]byte, previewMaxBytes+1)
	os.WriteFile(filepath.Join(root, "big.bin"), big, 0o644)
	if err := remotePreviewSize(ctx, w, "big.bin"); !errors.Is(err, errPreviewTooLarge) {
		t.Fatalf("oversized preview must be rejected, got %v", err)
	}
	if _, err := readRemotePreview(ctx, w, "big.bin"); !errors.Is(err, errPreviewTooLarge) {
		t.Fatalf("oversized asset must be rejected, got %v", err)
	}
	if _, err := readRemotePreview(ctx, w, "hosts-link"); err == nil {
		t.Fatal("symlinks must not be previewed")
	}
	// Older helpers keep the UTF-8 text path working.
	if got, err := readRemotePreview(ctx, textOnly{w}, "src/main.go"); err != nil || string(got) != "package main\n" {
		t.Fatalf("text fallback: %q %v", got, err)
	}
	if err := remotePreviewSize(ctx, textOnly{w}, "src/main.go"); err != nil {
		t.Fatalf("text fallback size: %v", err)
	}
}

func TestPreviewHeadersStaySandboxed(t *testing.T) {
	for name, want := range map[string]string{"a.png": "image/png", "README.md": "text/plain; charset=utf-8", "x.unknownext": "text/plain; charset=utf-8"} {
		rec := httptest.NewRecorder()
		setPreviewHeaders(rec, name, 3)
		h := rec.Header()
		if h.Get("Content-Type") != want || h.Get("Content-Security-Policy") != previewCSP || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s headers %v", name, h)
		}
	}
}
