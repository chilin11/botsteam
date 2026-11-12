package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"botsteam/internal/core"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

func newLocalDownloadFixture(t *testing.T) (*Server, string, func(string, []byte)) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "download.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.UpsertProject(context.Background(), &core.Project{ID: "local-download", Name: "fixture", RootPath: root, Mode: core.ModeLeader}); err != nil {
		t.Fatal(err)
	}
	s := NewServer(db, nil, fstest.MapFS{}, root)
	s.services.DataDir = filepath.Join(root, "private-store")
	write := func(name string, data []byte) {
		t.Helper()
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return s, root, write
}

func localDownloadRequest(s *Server, endpoint, project, name, extra string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", endpoint+"?project_id="+url.QueryEscape(project)+"&path="+url.QueryEscape(name)+extra, nil)
	r.RemoteAddr, r.Host = "127.0.0.1:12345", "127.0.0.1:8099"
	r.Header.Set("Authorization", "Bearer "+s.LoginToken())
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestLocalDownloadHTTPStreamsBinaryAndEmptyFiles(t *testing.T) {
	s, _, write := newLocalDownloadFixture(t)
	apk := bytes.Repeat([]byte{0, 0xff, 'P', 'K'}, remotessh.MaxChunkBytes/2+1)
	for name, data := range map[string][]byte{"dist/构建 app.apk": apk, "empty.zip": {}} {
		write(name, data)
		check := localDownloadRequest(s, "/api/files/download", "local-download", name, "&check=1")
		var summary struct {
			Name  string
			Files int
			Bytes int
		}
		if check.Code != 200 || json.Unmarshal(check.Body.Bytes(), &summary) != nil || summary.Name != filepath.Base(name) || summary.Files != 1 || summary.Bytes != len(data) {
			t.Fatalf("preflight %d %s", check.Code, check.Body.String())
		}
		w := localDownloadRequest(s, "/api/files/download", "local-download", name, "")
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
			t.Fatalf("download %d len=%d", w.Code, w.Body.Len())
		}
		for key, expected := range map[string]string{"Content-Type": "application/octet-stream", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"} {
			if w.Header().Get(key) != expected {
				t.Fatalf("%s: %v", key, w.Header())
			}
		}
		if w.Header().Get("Content-Length") == "" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
			t.Fatalf("headers %v", w.Header())
		}
	}
	for name, status := range map[string]int{"dist/构建 app.apk": 415, "missing.txt": 404} {
		w := localDownloadRequest(s, "/api/file", "local-download", name, "")
		if w.Code != status {
			t.Fatalf("text %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	request := httptest.NewRequest("GET", "/api/files/download?project_id=local-download&path=empty.zip", nil)
	request.RemoteAddr, request.Host = "127.0.0.1:12345", "127.0.0.1:8099"
	denied := httptest.NewRecorder()
	s.ServeHTTP(denied, request)
	if denied.Code != 401 {
		t.Fatalf("unauthenticated download: %d", denied.Code)
	}
}

func TestLocalDownloadHTTPRefusesProtectedAndNonLocalPaths(t *testing.T) {
	s, root, write := newLocalDownloadFixture(t)
	write("dist/app.apk", []byte("apk"))
	write(".env", []byte("secret"))
	write(".git/config", []byte("secret"))
	write("private-store/secret.txt", []byte("secret"))
	for _, name := range []string{".env", ".git/config", "private-store/secret.txt", "../app.apk", "dist/../dist/app.apk", "/etc/hosts", "dist\\app.apk", "dist/\x00app.apk", "dist/\napp.apk"} {
		for _, extra := range []string{"", "&check=1", "&folder=1&check=1"} {
			w := localDownloadRequest(s, "/api/files/download", "local-download", name, extra)
			if w.Code != 403 || strings.Contains(w.Body.String(), root) {
				t.Fatalf("%q %s: %d %s", name, extra, w.Code, w.Body.String())
			}
		}
	}
	for _, name := range []string{"missing.apk", "dist"} {
		w := localDownloadRequest(s, "/api/files/download", "local-download", name, "&check=1")
		if w.Code != 404 {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
	for project, status := range map[string]int{"": 400, "missing-project": 404} {
		w := localDownloadRequest(s, "/api/files/download", project, "dist/app.apk", "")
		if w.Code != status {
			t.Fatalf("project %s: %d %s", project, w.Code, w.Body.String())
		}
	}
	p := &core.Project{ID: core.DirectorylessProjectID("fixture-bot"), Name: "direct", Mode: core.ModeDirect, DefaultEmployeeID: "fixture-bot"}
	if err := s.store.UpsertProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if w := localDownloadRequest(s, "/api/files/download", p.ID, "dist/app.apk", ""); w.Code != 400 {
		t.Fatalf("directoryless: %d %s", w.Code, w.Body.String())
	}
}

func TestLocalDownloadFolderZipAndLimits(t *testing.T) {
	s, root, write := newLocalDownloadFixture(t)
	write("src/main.go", []byte("package main\n"))
	write("gradlew", []byte("#!/bin/sh\n"))
	write("build/app.apk", []byte{0, 0xff, 'P', 'K'})
	if err := os.Chmod(filepath.Join(root, "gradlew"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", ".git/config", "node_modules/dep/index.js", "private-store/secret.txt"} {
		write(name, []byte("excluded"))
	}
	w := localDownloadRequest(s, "/api/files/download", "local-download", "", "&folder=1&check=1")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"files":3`) || !strings.Contains(w.Body.String(), `"name":"fixture.zip"`) {
		t.Fatalf("preflight: %d %s", w.Code, w.Body.String())
	}
	w = localDownloadRequest(s, "/api/files/download", "local-download", "", "&folder=1")
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if w.Code != 200 || err != nil {
		t.Fatalf("zip %d: %v", w.Code, err)
	}
	if len(archive.File) != 3 {
		t.Fatalf("entries: %v", archive.File)
	}
	for _, entry := range archive.File {
		if !strings.HasPrefix(entry.Name, "fixture/") {
			t.Fatal(entry.Name)
		}
		if entry.Name == "fixture/gradlew" && entry.Mode()&0o111 == 0 {
			t.Fatal("executable mode lost")
		}
		if entry.Name == "fixture/build/app.apk" && entry.Method != zip.Store {
			t.Fatal("APK must be stored")
		}
	}
	if w := localDownloadRequest(s, "/api/files/download", "local-download", "build", "&folder=1&check=1"); w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"build.zip"`) {
		t.Fatalf("subfolder %d %s", w.Code, w.Body.String())
	}
	f, err := os.Create(filepath.Join(root, "build", "large.apk"))
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(maxDownloadFolderBytes + 1)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if w := localDownloadRequest(s, "/api/files/download", "local-download", "build", "&folder=1&check=1"); w.Code != 413 {
		t.Fatalf("oversized folder %d %s", w.Code, w.Body.String())
	}
}

func TestLocalDownloadReaderDetectsSameSizeReplacement(t *testing.T) {
	s, root, write := newLocalDownloadFixture(t)
	data := bytes.Repeat([]byte("a"), remotessh.MaxChunkBytes+11)
	write("app.apk", data)
	d, err := s.openLocalDownload(root)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	first, err := d.ReadChunk(context.Background(), "app.apk", 0, remotessh.MaxChunkBytes)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := streamChunks(context.Background(), d, "app.apk", first, func(b []byte) error { _, err := out.Write(b); return err }); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("stream %v", err)
	}
	write("replacement.apk", data)
	st, _ := os.Stat(filepath.Join(root, "app.apk"))
	os.Chtimes(filepath.Join(root, "replacement.apk"), st.ModTime(), st.ModTime())
	if err := os.Rename(filepath.Join(root, "replacement.apk"), filepath.Join(root, "app.apk")); err != nil {
		t.Fatal(err)
	}
	_, err = d.ReadChunk(context.Background(), "app.apk", first.Size-1, 1)
	if !errors.Is(err, errLocalDownloadConflict) {
		t.Fatalf("replacement must conflict: %v", err)
	}
}

// A folder changing after listing must not bypass its total byte bound.
type growingDownloadReader struct{ remotessh.ChunkReader }

func (r growingDownloadReader) ReadChunk(ctx context.Context, name string, offset int64, length int) (remotessh.FileChunk, error) {
	chunk, err := r.ChunkReader.ReadChunk(ctx, name, offset, length)
	chunk.Size++
	return chunk, err
}
func TestDownloadFolderBoundsChangedFilesAndSanitizesProjectName(t *testing.T) {
	s, root, write := newLocalDownloadFixture(t)
	write("app.apk", []byte("apk"))
	d, err := s.openLocalDownload(root)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	w := httptest.NewRecorder()
	s.downloadFolder(w, httptest.NewRequest("GET", "/", nil), d, growingDownloadReader{d}, "../../evil", "", false)
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 1 || archive.File[0].Name != "evil/BOTSTEAM-SKIPPED.txt" {
		t.Fatalf("unexpected entries: %v", archive.File)
	}
	r, err := archive.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, _ := io.ReadAll(r)
	if !bytes.Contains(data, []byte("app.apk")) {
		t.Fatalf("missing skip note: %s", data)
	}
}
