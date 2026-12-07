package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func TestRuntimeSearchToolsAreRootConfined(t *testing.T) {
	srv, db, _ := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	root := evalSymlinks(t, t.TempDir())
	write := func(rel, body string) {
		full := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main.go", "package main\n// TODO: wire search\n")
	write("src/util_test.go", "package main\n")
	write(".env", "TODO=secret\n")
	write(".git/config", "TODO in git\n")
	write("src/.npmrc", "TODO credential sentinel\n")
	write("src/id_ed25519", "TODO credential sentinel\n")
	write("src/id_ed25519.pub", "public key\n")
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	db.UpsertProject(ctx, p)
	broker := permissions.New(150*time.Millisecond, nil)
	broker.LoadPolicies(filepath.Join(t.TempDir(), "permissions.json"))
	srv.ConfigureServices(api.Services{Permissions: broker})
	task := &core.Task{ID: "search-task", ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Search"}
	db.CreateTask(ctx, task)
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	token, done := broker.Register(rctx, permissions.Run{RunID: "search-run", TaskID: task.ID, ProjectID: p.ID, EmployeeID: "bot_frontend", Root: root})
	defer done()
	call := func(name, args string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/runtime/tool", strings.NewReader(`{"name":"`+name+`","call_id":"c","args":`+args+`}`))
		req.RemoteAddr, req.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}

	w := call("grep", `{"pattern":"TODO"}`)
	if w.Code != 200 {
		t.Fatalf("grep = %d %s", w.Code, w.Body.String())
	}
	var grep struct {
		Matches []struct {
			Path string `json:"path"`
			Line int    `json:"line"`
		} `json:"matches"`
	}
	json.Unmarshal(w.Body.Bytes(), &grep)
	if len(grep.Matches) != 1 || grep.Matches[0].Path != "src/main.go" || grep.Matches[0].Line != 2 {
		t.Fatalf("grep leaked or missed matches: %s", w.Body.String())
	}

	w = call("find", `{"pattern":"*_test.go"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"src/util_test.go"`) || strings.Contains(w.Body.String(), "main.go") {
		t.Fatalf("find = %d %s", w.Code, w.Body.String())
	}

	w = call("ls", `{}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"src"`) || strings.Contains(w.Body.String(), ".env") || strings.Contains(w.Body.String(), ".git") {
		t.Fatalf("ls = %d %s", w.Code, w.Body.String())
	}

	if w = call("ls", `{"path":"src"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "id_ed25519.pub") || strings.Contains(w.Body.String(), `"id_ed25519"`) || strings.Contains(w.Body.String(), ".npmrc") {
		t.Fatalf("unsafe subdirectory list: %d %s", w.Code, w.Body.String())
	}
	if w = call("find", `{"pattern":"**/.npmrc"}`); w.Code != 200 || strings.Contains(w.Body.String(), ".npmrc") {
		t.Fatalf("precise glob exposed a credential name: %d %s", w.Code, w.Body.String())
	}
	if w = call("grep", `{"path":"src/.npmrc","pattern":"TODO"}`); w.Code != 403 || !strings.Contains(w.Body.String(), "explicit read") {
		t.Fatalf("explicit grep should defer to read: %d %s", w.Code, w.Body.String())
	}

	for _, bad := range []struct{ name, args string }{{"grep", `{"pattern":"x","path":"../"}`}, {"grep", `{"pattern":"x","path":".git"}`}, {"find", `{"pattern":"x","path":"/etc"}`}, {"grep", `{"pattern":"("}`}} {
		if w := call(bad.name, bad.args); w.Code != 400 && w.Code != 403 {
			t.Fatalf("%s %s accepted: %d %s", bad.name, bad.args, w.Code, w.Body.String())
		}
	}
}
