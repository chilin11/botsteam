//go:build linux || darwin

package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/remotessh"
)

// helperWorkspace adapts the helper-side FileWorkspace to the client interface.
type helperWorkspace struct{ *remotessh.FileWorkspace }

func (w helperWorkspace) GitHead(context.Context, string) (remotessh.GitBaseline, error) {
	return remotessh.GitBaseline{}, errors.New("unused")
}

func downloadFixture(t *testing.T) (helperWorkspace, []byte) {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	write := func(name string, data []byte, mode os.FileMode) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
		if err := os.WriteFile(filepath.Join(root, name), data, mode); err != nil {
			t.Fatal(err)
		}
	}
	apk := bytes.Repeat([]byte{0x50, 0x4b, 0, 0xff}, remotessh.MaxChunkBytes/2+7)
	write("src/main.go", []byte("package main\n"), 0o644)
	write("gradlew", []byte("#!/bin/sh\n"), 0o755)
	write("build/app.apk", apk, 0o644)
	write(".env", []byte("SECRET=1\n"), 0o600)
	write("node_modules/dep/index.js", []byte("x\n"), 0o644)
	os.Symlink("/etc/hosts", filepath.Join(root, "hosts-link"))
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	w, err := remotessh.OpenFileWorkspace(root, private)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return helperWorkspace{w}, apk
}

func TestRemoteFolderDownloadZipsCodeWithModesAndWithoutSecrets(t *testing.T) {
	w, apk := downloadFixture(t)
	request := httptest.NewRequest("GET", "/api/files/download?folder=1", nil)
	check := httptest.NewRecorder()
	(&Server{}).downloadFolder(check, request, w, w, "speedplay", "", true)
	var summary struct {
		Name  string `json:"name"`
		Files int    `json:"files"`
		Bytes int64  `json:"bytes"`
	}
	if err := json.Unmarshal(check.Body.Bytes(), &summary); err != nil || summary.Name != "speedplay.zip" || summary.Files != 3 {
		t.Fatalf("preflight %s %v", check.Body.String(), err)
	}
	recorder := httptest.NewRecorder()
	(&Server{}).downloadFolder(recorder, request, w, w, "speedplay", "", false)
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "application/zip" {
		t.Fatalf("zip response %d %v", recorder.Code, recorder.Header())
	}
	archive, err := zip.NewReader(bytes.NewReader(recorder.Body.Bytes()), int64(recorder.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]*zip.File{}
	for _, file := range archive.File {
		names[file.Name] = file
	}
	if len(names) != 3 || names["speedplay/src/main.go"] == nil || names["speedplay/gradlew"] == nil || names["speedplay/build/app.apk"] == nil {
		t.Fatalf("unexpected archive entries %v", names)
	}
	if names["speedplay/gradlew"].Mode()&0o111 == 0 {
		t.Fatal("executable scripts must stay executable")
	}
	if names["speedplay/build/app.apk"].Method != zip.Store {
		t.Fatal("already-compressed artifacts are stored")
	}
	rc, _ := names["speedplay/build/app.apk"].Open()
	var got bytes.Buffer
	got.ReadFrom(rc)
	rc.Close()
	if !bytes.Equal(got.Bytes(), apk) {
		t.Fatal("multi-chunk binary differs after download")
	}
	sub := httptest.NewRecorder()
	(&Server{}).downloadFolder(sub, request, w, w, "speedplay", "build", true)
	if !bytes.Contains(sub.Body.Bytes(), []byte(`"name":"build.zip"`)) {
		t.Fatalf("subfolder preflight %s", sub.Body.String())
	}
}

// changingReader reports a different file identity after the first chunk.
type changingReader struct{ remotessh.ChunkReader }

func (r changingReader) ReadChunk(ctx context.Context, p string, offset int64, length int) (remotessh.FileChunk, error) {
	chunk, err := r.ChunkReader.ReadChunk(ctx, p, offset, length)
	if offset > 0 {
		chunk.Identity += ":rewritten"
	}
	return chunk, err
}

func TestRemoteFileDownloadStopsWhenTheFileChangesMidway(t *testing.T) {
	w, apk := downloadFixture(t)
	ctx := context.Background()
	first, err := w.ReadChunk(ctx, "build/app.apk", 0, remotessh.MaxChunkBytes)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := streamChunks(ctx, w, "build/app.apk", first, func(b []byte) error { _, e := out.Write(b); return e }); err != nil || !bytes.Equal(out.Bytes(), apk) {
		t.Fatalf("stable file must stream completely: %v", err)
	}
	out.Reset()
	if err := streamChunks(ctx, changingReader{w}, "build/app.apk", first, func(b []byte) error { _, e := out.Write(b); return e }); !errors.Is(err, remotessh.ErrConflict) {
		t.Fatalf("a rewritten file must abort, got %v", err)
	}
}

func TestDownloadAttachmentNamesAreEncoded(t *testing.T) {
	if got := attachment("构建 app.apk"); !bytes.Contains([]byte(got), []byte("filename*=utf-8''")) {
		t.Fatalf("non-ASCII names need RFC 2231 encoding: %s", got)
	}
}
