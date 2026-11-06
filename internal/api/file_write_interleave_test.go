package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/permissions"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEditorRuntimeConcurrentPublication(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	root := t.TempDir()
	p, err := db.GetProject(context.Background(), "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err = db.UpsertProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	if err = broker.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker})
	token, cleanup := broker.Register(context.Background(), permissions.Run{RunID: "interleave", TaskID: "writer", ProjectID: p.ID, Root: root})
	defer cleanup()
	for i := 0; i < 20; i++ {
		base := "first\nsecond\nthird\n"
		if err = os.WriteFile(filepath.Join(root, "shared.txt"), []byte(base), 0600); err != nil {
			t.Fatal(err)
		}
		read := httptest.NewRecorder()
		srv.ServeHTTP(read, request("GET", "/api/file?project_id="+p.ID+"&path=shared.txt", nil))
		var snapshot struct {
			Version string `json:"version"`
		}
		if err = json.Unmarshal(read.Body.Bytes(), &snapshot); err != nil || snapshot.Version == "" {
			t.Fatalf("snapshot: %s %v", read.Body.String(), err)
		}
		editor, _ := json.Marshal(map[string]any{"project_id": p.ID, "path": "shared.txt", "version": snapshot.Version, "base": base, "content": "FIRST\nsecond\nthird\n"})
		bot, _ := json.Marshal(map[string]any{"name": "edit", "call_id": "publish", "args": map[string]any{"path": "shared.txt", "expected_version": snapshot.Version, "content": "first\nsecond\nTHIRD\n"}})
		start := make(chan struct{})
		results := make(chan *httptest.ResponseRecorder, 2)
		for n, body := range [][]byte{editor, bot} {
			go func(n int, body []byte) {
				<-start
				url := "/api/file"
				if n == 1 {
					url = "/api/runtime/file"
				}
				r := request("POST", url, strings.NewReader(string(body)))
				if n == 1 {
					r.Header.Set("Authorization", "Bearer "+token)
				}
				w := httptest.NewRecorder()
				srv.ServeHTTP(w, r)
				results <- w
			}(n, body)
		}
		close(start)
		a, b := <-results, <-results
		for _, w := range []*httptest.ResponseRecorder{a, b} {
			if w.Code != 200 && w.Code != 409 {
				t.Fatalf("write: %d %s", w.Code, w.Body.String())
			}
		}
		actual, err := os.ReadFile(filepath.Join(root, "shared.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if a.Code == 200 && b.Code == 200 && string(actual) != "FIRST\nsecond\nTHIRD\n" {
			t.Fatalf("silent overwrite: %q", actual)
		}
	}
}
