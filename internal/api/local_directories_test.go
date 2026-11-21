package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalDirectoriesListsOnlyRealSubfolders(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	base := t.TempDir()
	for _, dir := range []string{"b-app", "A 项目", ".hidden"} {
		if err := os.Mkdir(filepath.Join(base, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "secret.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Windows runners may lack symlink privilege; the listing rules still apply.
	if err := os.Symlink(filepath.Join(base, "b-app"), filepath.Join(base, "link")); err != nil {
		t.Log("symlink unavailable:", err)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/local/directories?path="+url.QueryEscape(base), nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var out struct {
		Path    string `json:"path"`
		Parent  string `json:"parent"`
		Entries []struct {
			Name   string `json:"name"`
			Path   string `json:"path"`
			Hidden bool   `json:"hidden"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	canonical, _ := filepath.EvalSymlinks(base)
	if out.Path != canonical || out.Parent != filepath.Dir(canonical) {
		t.Fatalf("path/parent: %+v", out)
	}
	names := []string{}
	for _, e := range out.Entries {
		names = append(names, e.Name)
		if e.Path != filepath.Join(canonical, e.Name) || e.Hidden != (e.Name == ".hidden") {
			t.Fatalf("entry: %+v", e)
		}
	}
	if len(names) != 3 || names[0] != ".hidden" || names[1] != "A 项目" || names[2] != "b-app" {
		t.Fatalf("want only real folders sorted, got %v", names)
	}
}

func TestLocalDirectoriesDefaultsHomeAndRejectsBadPaths(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/local/directories", nil))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	canonical, _ := filepath.EvalSymlinks(home)
	if w.Code != 200 || out["path"] != canonical {
		t.Fatal(w.Code, w.Body.String())
	}
	file := filepath.Join(home, "f.txt")
	_ = os.WriteFile(file, nil, 0o600)
	for path, code := range map[string]int{"relative/dir": 400, filepath.Join(home, "missing"): 404, file: 400} {
		w = httptest.NewRecorder()
		srv.ServeHTTP(w, request("GET", "/api/local/directories?path="+url.QueryEscape(path), nil))
		if w.Code != code {
			t.Fatalf("%s: want %d got %d %s", path, code, w.Code, w.Body.String())
		}
	}
}
