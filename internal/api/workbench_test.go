package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPreviewServesRealAssetsInOpaqueProjectSandbox(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "assets"), 0700)
	os.WriteFile(filepath.Join(root, "index.html"), []byte(`<script src="assets/main.js"></script><svg id="pelican"></svg>`), 0600)
	os.WriteFile(filepath.Join(root, "assets/main.js"), []byte(`document.body.dataset.ready="yes"`), 0600)
	os.WriteFile(filepath.Join(root, ".env"), []byte("never expose"), 0600)
	os.Symlink(filepath.Join(root, ".env"), filepath.Join(root, "linked.txt"))
	p, _ := db.GetProject(context.Background(), "proj_botsteam")
	p.RootPath = root
	db.UpsertProject(context.Background(), p)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request("GET", "/api/preview?project_id=proj_botsteam&path=index.html", nil))
	var result struct {
		URL string `json:"url"`
	}
	json.Unmarshal(w.Body.Bytes(), &result)
	if w.Code != 200 || !strings.HasPrefix(result.URL, "/preview/") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{result.URL, strings.TrimSuffix(result.URL, "index.html") + "assets/main.js"} {
		req := request("GET", path, nil)
		req.Header.Del("Authorization")
		req.Header.Set("Origin", "null")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		out := httptest.NewRecorder()
		srv.ServeHTTP(out, req)
		csp := out.Header().Get("Content-Security-Policy")
		if out.Code != 200 || !strings.Contains(csp, "sandbox allow-scripts;") || strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "connect-src 'none'") || out.Header().Get("X-Frame-Options") != "" {
			t.Fatal(out.Code, csp)
		}
	}
	base := strings.TrimSuffix(result.URL, "index.html")
	for _, path := range []string{base + ".env", base + "linked.txt", base + "missing.html", strings.Replace(result.URL, "proj_botsteam", "other", 1)} {
		out := httptest.NewRecorder()
		srv.ServeHTTP(out, request("GET", path, nil))
		if out.Code == 200 {
			t.Fatal("invalid preview served", path)
		}
	}
	out := httptest.NewRecorder()
	req := request("GET", "/api/providers", nil)
	req.Header.Del("Authorization")
	req.Header.Set("Origin", "null")
	srv.ServeHTTP(out, req)
	if out.Code != 403 {
		t.Fatal("opaque preview can access API", out.Code)
	}
}
func TestProjectPolicyAPIAndStopDoNotCreateNewTask(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := db.GetProject(context.Background(), "proj_botsteam")
	p.RootPath = root
	db.UpsertProject(context.Background(), p)
	broker := permissions.New(time.Second, nil)
	broker.LoadPolicies(filepath.Join(t.TempDir(), "permissions.json"))
	srv.ConfigureServices(api.Services{Permissions: broker})
	post := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("POST", path, strings.NewReader(body)))
		return w
	}
	if w := post("/api/permission-policy", `{"project_id":"proj_botsteam","capabilities":["file_write","shell"]}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(broker.Policy(p.ID, root).Capabilities) != 2 {
		t.Fatal("grant not applied")
	}
	if w := post("/api/permission-policy", `{"project_id":"proj_botsteam","capabilities":["wildcard"]}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := post("/api/permission-policy", `{"project_id":"proj_botsteam","capabilities":[]}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if len(broker.Policy(p.ID, root).Capabilities) != 0 {
		t.Fatal("grant not revoked")
	}
	task := &core.Task{ID: "pending-fixture", ProjectID: p.ID, AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "Create a page"}
	db.CreateTask(context.Background(), task)
	if w := post("/api/team/stop", `{"project_id":"proj_botsteam"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	tasks, _ := db.ListTasksByProject(context.Background(), p.ID)
	if len(tasks) != 1 || tasks[0].Status != core.TaskCancelled {
		t.Fatal("stop created a new task", tasks)
	}
	// A runtime token is not a workbench credential and cannot grant itself policy.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	token, done := broker.Register(ctx, permissions.Run{RunID: "runtime", TaskID: task.ID, ProjectID: p.ID, Root: root})
	defer done()
	req := request("POST", "/api/permission-policy", bytes.NewBufferString(`{"project_id":"proj_botsteam","capabilities":["shell"]}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal("runtime self-granted policy", w.Code)
	}
}
