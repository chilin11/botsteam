package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/permissions"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPermissionDefaultAPIAndExplicitOverrideLifecycle(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	broker := permissions.New(time.Second, nil)
	if err := broker.LoadPolicies(filepath.Join(t.TempDir(), "permissions.json")); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(method, path, strings.NewReader(body)))
		return w
	}
	// Global configuration works without a selected workspace.
	if w := call("GET", "/api/permission-default", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"mode":"ask"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/permission-default", `{"mode":"files"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	p, err := db.GetProject(context.Background(), "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err := db.UpsertProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	check := func(inherits bool, caps int) {
		t.Helper()
		w := call("GET", "/api/permission-policy?project_id="+p.ID, "")
		var state permissions.PolicyState
		if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || state.InheritsDefault != inherits || len(state.Capabilities) != caps {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	check(true, 1)
	if w := call("POST", "/api/permission-policy", `{"project_id":"proj_botsteam","capabilities":[]}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/permission-default", `{"mode":"trusted"}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	check(false, 0)
	if w := call("POST", "/api/permission-policy", `{"project_id":"proj_botsteam","inherit_default":true}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	check(true, 8)
	for _, body := range []string{`{}`, `{"mode":"custom"}`, `{"mode":"sudo"}`, `{"mode":true}`} {
		if w := call("POST", "/api/permission-default", body); w.Code != 400 {
			t.Fatal("invalid default accepted", w.Code, body)
		}
	}
	if w := call("POST", "/api/permission-policy", `{"project_id":"proj_botsteam","inherit_default":true,"capabilities":[]}`); w.Code != 400 {
		t.Fatal("ambiguous request accepted", w.Code)
	}
}

func TestPermissionDefaultAPIRejectsRuntimeTokensAndCrossOriginWrites(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{Permissions: broker})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	token, done := broker.Register(ctx, permissions.Run{RunID: "r", ProjectID: "p", Root: t.TempDir()})
	defer done()
	for _, method := range []string{"GET", "POST"} {
		req := request(method, "/api/permission-default", strings.NewReader(`{"mode":"trusted"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatal("runtime accessed global policy", method, w.Code, w.Body.String())
		}
	}
	req := request("POST", "/api/permission-default", strings.NewReader(`{"mode":"trusted"}`))
	req.Header.Set("Origin", "https://untrusted.example")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("cross-origin write accepted", w.Code)
	}
	if broker.DefaultPolicy().Mode != "ask" {
		t.Fatal("rejected write changed default")
	}
}
