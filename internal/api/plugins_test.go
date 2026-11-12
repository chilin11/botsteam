package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/plugins"
)

func TestPluginRuntimeCatalogSchemaAndNativeCall(t *testing.T) {
	srv, db, _ := setupTestServer(t)
	defer db.Close()
	ctx := t.Context()
	dir := t.TempDir()
	pkg := filepath.Join(dir, "devkit")
	if err := os.Mkdir(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../resources/plugins/devkit/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest plugins.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		manifest.Command += ".exe"
	}
	bin := filepath.Join(pkg, manifest.Command)
	command := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "../../cmd/plugin-devkit")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build plugin: %v %s", err, output)
	}
	raw, _ = json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(pkg, "plugin.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(2*time.Second, nil)
	manager, err := plugins.New(dir, broker)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Enable("devkit", true); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker, Plugins: manager})
	root, _ := filepath.EvalSymlinks(t.TempDir())
	project, _ := db.GetProject(ctx, "proj_botsteam")
	project.RootPath = root
	if err := db.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "plugin-task", ProjectID: project.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Plugin"}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	token, done := broker.Register(ctx, permissions.Run{RunID: "plugin-run", TaskID: task.ID, ProjectID: project.ID, EmployeeID: task.AssignedEmployeeID, Root: root})
	defer done()
	call := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.RemoteAddr, req.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	catalog := call("/api/runtime/catalog", `{"plugin_id":"devkit"}`)
	if catalog.Code != 200 || !strings.Contains(catalog.Body.String(), `"input_schema"`) || strings.Contains(catalog.Body.String(), `"command"`) {
		t.Fatalf("catalog %d: %s", catalog.Code, catalog.Body.String())
	}
	bad := call("/api/runtime/tool", `{"name":"plugin_call","call_id":"bad","args":{"plugin_id":"devkit","tool":"hash","input":{"text":3}}}`)
	if bad.Code != 400 || !strings.Contains(bad.Body.String(), "invalid plugin arguments") || len(broker.List(project.ID)) != 0 {
		t.Fatalf("schema should reject before asking: %d %s", bad.Code, bad.Body.String())
	}
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		for {
			select {
			case <-finished:
				return
			case <-time.After(5 * time.Millisecond):
				for _, p := range broker.List(project.ID) {
					if p.Status == "pending" {
						_ = broker.Resolve(p.ID, true)
					}
				}
			}
		}
	}()
	result := call("/api/runtime/tool", `{"name":"plugin_call","call_id":"hash-1","args":{"plugin_id":"devkit","tool":"hash","input":{"text":"abc"}}}`)
	if result.Code != 200 || !strings.Contains(result.Body.String(), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") {
		t.Fatalf("actual native tool %d: %s", result.Code, result.Body.String())
	}
	// A runtime token cannot invoke the workbench's install/update controls.
	denied := call("/api/plugins/devkit/update", `{}`)
	if denied.Code != 401 && denied.Code != 403 {
		t.Fatalf("runtime token updated package: %d", denied.Code)
	}
}
