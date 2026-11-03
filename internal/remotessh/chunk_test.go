//go:build linux || darwin

package remotessh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFileWorkspaceReadChunkIsRawBoundedAndNoFollow(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	data := bytes.Repeat([]byte{0, 1, 2, 0xff}, MaxChunkBytes/2+10) // binary, > one chunk
	if err := os.WriteFile(filepath.Join(root, "app.apk"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "gradlew"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Symlink("/etc/hosts", filepath.Join(root, "link"))
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	w, err := OpenFileWorkspace(root, private)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	ctx := context.Background()
	var got []byte
	identity := ""
	for offset := int64(0); offset < int64(len(data)); {
		chunk, err := w.ReadChunk(ctx, "app.apk", offset, 10*MaxChunkBytes)
		if err != nil {
			t.Fatal(err)
		}
		if len(chunk.Data) > MaxChunkBytes || chunk.Size != int64(len(data)) || chunk.Offset != offset || chunk.Identity == "" {
			t.Fatalf("unbounded or inconsistent chunk: %d bytes size=%d offset=%d", len(chunk.Data), chunk.Size, chunk.Offset)
		}
		if identity != "" && chunk.Identity != identity {
			t.Fatal("identity changed for an unchanged file")
		}
		identity = chunk.Identity
		got = append(got, chunk.Data...)
		offset += int64(len(chunk.Data))
	}
	if !bytes.Equal(got, data) {
		t.Fatal("binary content was not returned byte for byte")
	}
	if chunk, err := w.ReadChunk(ctx, "gradlew", 0, 64); err != nil || chunk.Mode&0o111 == 0 {
		t.Fatalf("executable bit must be reported: %+v %v", chunk, err)
	}
	if _, err := w.ReadChunk(ctx, "link", 0, 64); !errors.Is(err, ErrEscape) {
		t.Fatalf("symlink must be refused, got %v", err)
	}
	for _, bad := range []string{"../x", "/etc/hosts"} {
		if _, err := w.ReadChunk(ctx, bad, 0, 64); err == nil {
			t.Fatalf("%s must be refused", bad)
		}
	}
	if _, err := w.ReadChunk(ctx, "app.apk", int64(len(data))+1, 64); err == nil {
		t.Fatal("a range past the end must fail")
	}
	if _, err := w.ReadChunk(ctx, "app.apk", -1, 64); err == nil {
		t.Fatal("a negative offset must fail")
	}
}
