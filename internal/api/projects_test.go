package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"botsteam/internal/core"
)

func TestProjectOpensRealLocalFolder(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	folder := filepath.Join(t.TempDir(), "本地项目 with spaces")
	if err := os.MkdirAll(filepath.Join(folder, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "src", "hello.txt"), []byte("real local file"), 0644); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"root_path": folder})
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("POST", "/api/projects", strings.NewReader(string(body))))
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	var project core.Project
	if err := json.Unmarshal(w.Body.Bytes(), &project); err != nil {
		t.Fatal(err)
	}
	canonical, _ := filepath.EvalSymlinks(folder)
	if project.Name != filepath.Base(folder) || project.RootPath != canonical || project.Mode != core.ModeLeader {
		t.Fatalf("unexpected project: %+v", project)
	}
	stored, err := db.GetProject(context.Background(), project.ID)
	if err != nil || stored.RootPath != canonical {
		t.Fatalf("folder not persisted: %+v %v", stored, err)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/files?project_id="+project.ID, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "src/hello.txt") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/file?project_id="+project.ID+"&path=src/hello.txt", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "real local file") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestProjectRejectsMissingRelativeAndNonDirectoryRoots(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	file := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(file, []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	before, _ := db.ListProjects(context.Background())
	for _, path := range []string{"", " ", ".", "relative/path", "~/Projects", filepath.Join(t.TempDir(), "missing"), file} {
		t.Run(path, func(t *testing.T) {
			body, _ := json.Marshal(map[string]string{"root_path": path})
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, request("POST", "/api/projects", strings.NewReader(string(body))))
			if w.Code != 400 {
				t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
	after, _ := db.ListProjects(context.Background())
	if len(after) != len(before) {
		t.Fatal("invalid folders created project records")
	}
}

func TestProjectFolderAliasesAndConcurrentOpensAreIdempotent(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	folder := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(folder, alias); err != nil {
		t.Fatal(err)
	}
	before, _ := db.ListProjects(context.Background())
	var wg sync.WaitGroup
	ids := make(chan string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path := folder
			if i%2 == 0 {
				path = alias
			}
			body, _ := json.Marshal(map[string]string{"root_path": path})
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, request("POST", "/api/projects", strings.NewReader(string(body))))
			if w.Code != 200 {
				t.Errorf("open: %d %s", w.Code, w.Body.String())
				return
			}
			var p core.Project
			if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
				t.Error(err)
				return
			}
			ids <- p.ID
		}(i)
	}
	wg.Wait()
	close(ids)
	unique := map[string]bool{}
	for id := range ids {
		unique[id] = true
	}
	if len(unique) != 1 {
		t.Fatalf("opened duplicate projects: %v", unique)
	}
	after, _ := db.ListProjects(context.Background())
	if len(after) != len(before)+1 {
		t.Fatal("duplicate folder records persisted")
	}
}

func TestProjectHistoryCannotBeReboundToAnotherFolder(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	original, _ := db.GetProject(context.Background(), "proj_botsteam")
	body, _ := json.Marshal(map[string]string{"id": original.ID, "root_path": t.TempDir()})
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("POST", "/api/projects", strings.NewReader(string(body))))
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	after, _ := db.GetProject(context.Background(), original.ID)
	if after.RootPath != original.RootPath {
		t.Fatal("existing history was rebound")
	}
}
