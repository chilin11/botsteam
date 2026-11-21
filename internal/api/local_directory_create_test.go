package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateLocalDirectoryThenOpenProject(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	parent := t.TempDir()
	body, _ := json.Marshal(map[string]string{"parent": parent, "name": "手机项目 🚀"})
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("POST", "/api/local/directories/create", strings.NewReader(string(body))))
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created struct {
		Path    string `json:"path"`
		Created bool   `json:"created"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	canonical, _ := filepath.EvalSymlinks(parent)
	if !created.Created || created.Path != filepath.Join(canonical, "手机项目 🚀") {
		t.Fatal(w.Body.String())
	}
	if info, err := os.Stat(created.Path); err != nil || !info.IsDir() {
		t.Fatal(info, err)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/local/directories?path="+url.QueryEscape(parent), nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"can_create":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	project, _ := json.Marshal(map[string]string{"root_path": created.Path})
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, request("POST", "/api/projects", strings.NewReader(string(project))))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	// Repeating a lost response must not silently adopt the existing directory.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, request("POST", "/api/local/directories/create", strings.NewReader(string(body))))
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestCreateLocalDirectoryRejectsUnsafeNamesAndExistingEntries(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	parent := t.TempDir()
	post := func(at, name string) int {
		body, _ := json.Marshal(map[string]string{"parent": at, "name": name})
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", "/api/local/directories/create", strings.NewReader(string(body))))
		return w.Code
	}
	for _, name := range []string{"", ".", "..", "../escape", "a/b", `a\b`, "a:b", "x\x00", "x\n", "x\u0085", "name.", "name ", "CON", "nul.txt", "COM1", "LPT².txt", strings.Repeat("中", 86)} {
		if code := post(parent, name); code != 400 {
			t.Fatalf("name %q: got %d", name, code)
		}
	}
	if code := post("relative", "safe"); code != 400 {
		t.Fatal(code)
	}
	if code := post(filepath.Join(parent, "missing"), "safe"); code != 404 {
		t.Fatal(code)
	}
	if _, err := os.Stat(filepath.Join(parent, "missing")); !os.IsNotExist(err) {
		t.Fatal("created missing parents", err)
	}
	file := filepath.Join(parent, "existing")
	if err := os.WriteFile(file, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := post(parent, "existing"); code != 409 {
		t.Fatal(code)
	}
	if data, _ := os.ReadFile(file); string(data) != "preserve" {
		t.Fatal("file overwritten")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(parent, "link")); err == nil {
		if code := post(parent, "link"); code != 409 {
			t.Fatal(code)
		}
	}
	// The normal UI CSRF boundary applies; no creation from an unauthenticated request.
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest("POST", "/api/local/directories/create", strings.NewReader(`{}`)))
	if w.Code != 403 && w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
}
