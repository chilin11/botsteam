package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func TestRepoMapProtectionAndBinding(t *testing.T) {
	if !workspaceRuntimeTool("repo_map", nil) {
		t.Fatal("repo_map requires a workspace")
	}
	ctx := t.Context()
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Server{store: db, services: Services{DataDir: filepath.Join(root, "private")}}
	p := core.Project{ID: "repo_map", Name: "map", RootPath: root, Mode: core.ModeDirect}
	if err := db.UpsertProject(ctx, &p); err != nil {
		t.Fatal(err)
	}
	rev, err := db.ProjectBindingRevision(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := permissions.Run{Context: permissions.WithLocalPiRepoMap(ctx, root, "cl100k_base"), Root: root, ProjectID: p.ID, BindingRevision: rev, ToolCapabilities: []string{"files"}}
	for _, name := range []string{".env", ".ssh/id_rsa", "private/key.go", ".git/config", "visible.go"} {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package project"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(r permissions.Run, args string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		s.serveSearchTool(ctx, w, r, "repo_map", []byte(args))
		if w.Code != code {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	w := httptest.NewRecorder()
	s.serveSSHSearch(ctx, w, nil, "repo_map", []byte(`{}`))
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	got := call(run, `{}`, 200)
	if !strings.Contains(got, "visible.go") || strings.Contains(got, "private") || strings.Contains(got, ".env") || strings.Contains(got, ".git") || strings.Contains(got, ".ssh") {
		t.Fatal(got)
	}
	call(run, `{"path":".env"}`, 403)
	call(run, `{"path":"private"}`, 403)
	call(run, `{"encoding":"o200k_base"}`, 400)
	invalid := run
	invalid.ReadOnly = true
	call(invalid, `{}`, 403)
	invalid = run
	invalid.Root = permissions.RemoteRootKey("a", "b")
	call(invalid, `{}`, 403)
	invalid = run
	invalid.BindingRevision++
	call(invalid, `{}`, 409)
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root + "-old")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	call(run, `{}`, 409)
}
