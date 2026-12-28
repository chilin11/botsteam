package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/permissions"
)

func TestRuntimeCredentialEditAsksBeforeSnapshotAndOnlyOnce(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := evalSymlinks(t, t.TempDir())
	const file = ".npmrc"
	name := filepath.Join(root, file)
	if err := os.WriteFile(name, []byte("fixture credential body"), 0600); err != nil {
		t.Fatal(err)
	}
	const project = "proj_botsteam"
	p, err := db.GetProject(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	pending := make(chan permissions.Request, 4)
	b := permissions.New(5*time.Second, func(r permissions.Request) {
		if r.Status == "pending" {
			pending <- r
		}
	})
	if err = b.SetPolicy(permissions.Policy{ProjectID: project, Root: root, Capabilities: []string{"file_read", "file_write"}}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: b})
	token, cleanup := b.Register(ctx, permissions.Run{RunID: "credential-test", TaskID: "credential-task", ProjectID: project, Root: root})
	defer cleanup()
	post := func(path, body string) *httptest.ResponseRecorder {
		req := request("POST", "/api/runtime/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	awaitApproval := func() permissions.Request {
		t.Helper()
		select {
		case req := <-pending:
			return req
		case w := <-result:
			t.Fatalf("returned before consent: status=%d", w.Code)
		case <-time.After(3 * time.Second):
			t.Fatal("no permission request")
		}
		return permissions.Request{}
	}
	go func() { result <- post("file", `{"name":"read","call_id":"logical-edit","args":{"path":".npmrc"}}`) }()
	consent := awaitApproval()
	if consent.CallID != "logical-edit" || consent.Capability != "file_write" || consent.Operation != "edit" || strings.Join(consent.AllowedScopes[:], ",") != "once" || strings.Contains(consent.Reason, "fixture credential body") {
		t.Fatalf("bad edit preflight consent %+v", consent)
	}
	if err := b.Resolve(consent.ID, true); err != nil {
		t.Fatal(err)
	}
	w := <-result
	var snapshot struct{ Content, Version string }
	if err = json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil || w.Code != 200 || snapshot.Content != "fixture credential body" || snapshot.Version == "" {
		t.Fatalf("snapshot unavailable: %d %v", w.Code, err)
	}
	body, _ := json.Marshal(map[string]any{"name": "edit", "call_id": "logical-edit", "args": map[string]string{"path": file, "content": "replacement credential", "expected_version": snapshot.Version}})
	if w = post("file", string(body)); w.Code != 200 || strings.Contains(w.Body.String(), "replacement credential") {
		t.Fatalf("edit without second prompt = %d", w.Code)
	}
	if raw, err := os.ReadFile(name); err != nil || string(raw) != "replacement credential" {
		t.Fatal("edit did not publish", err)
	}
	if w = post("file", string(body)); w.Code != 403 {
		t.Fatalf("edit consent replay status %d", w.Code)
	}
	go func() {
		result <- post("authorize", `{"tool":"read","call_id":"later-read","input":{"path":".npmrc"}}`)
	}()
	consent = awaitApproval()
	if consent.CallID != "later-read" || consent.Capability != "file_read" {
		t.Fatalf("unexpected later approval %+v", consent)
	}
	if err = b.Resolve(consent.ID, false); err != nil {
		t.Fatal(err)
	}
	if w = <-result; w.Code != 403 {
		t.Fatalf("denied read status %d", w.Code)
	}
	if w = post("authorize", `{"tool":"read","call_id":"hard-denied","input":{"path":".ssh/id_rsa"}}`); w.Code != 403 || len(pending) != 0 {
		t.Fatal("hard deny requested permission or allowed access")
	}
}

func TestRuntimeToolAliasesRejectConflictsBeforeSideEffects(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root := evalSymlinks(t, t.TempDir())
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = root
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	b := permissions.New(time.Second, nil)
	if err = b.SetPolicy(permissions.Policy{ProjectID: p.ID, Root: root, Capabilities: []string{"file_write", "shell"}}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: b})
	token, cleanup := b.Register(ctx, permissions.Run{RunID: "alias-test", ProjectID: p.ID, Root: root})
	defer cleanup()
	post := func(path, body string) *httptest.ResponseRecorder {
		req := request("POST", "/api/runtime/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	for _, test := range []struct{ endpoint, raw, code string }{
		{"file", `{"name":"write","call_id":"bad","args":{"path":"new.txt","file_path":"different.txt","content":"must-not-write"}}`, "alias_conflict"},
		{"validate-tool-arguments", `{"name":"edit","args":{"path":"new.txt","edits":[{"oldText":"one","newText":"two"}],"oldText":"one","newText":"three"}}`, "alias_conflict"},
		{"authorize", `{"tool":"bash","call_id":"bad","input":{"command":"","cmd":"not-an-empty-command"}}`, "alias_conflict"},
		{"authorize", `{"tool":"edit","call_id":"bad","input":{"path":"new.txt","edits":[{"oldText":"","old_text":"not-empty","newText":"replacement"}]}}`, "alias_conflict"},
		{"tool", `{"name":"grep","call_id":"bad","args":{"pattern":"x","offset":2}}`, "offset_only_for_logs"},
		{"ssh-tool", `{"name":"grep","call_id":"bad","args":{"pattern":"x","offset":2}}`, "offset_only_for_logs"},
		{"tool", `{"name":"grep","call_id":"bad","args":{"pattern":"x","offset":"1"}}`, "invalid_type"},
		{"tool", `{"name":"grep","call_id":"bad","args":{"pattern":"x","offset":1,"unknown":true}}`, "unknown_field"},
		{"tool", `{"name":"grep","call_id":"bad","args":{"pattern":"x","ignore_case":false,"ignoreCase":true}}`, "alias_conflict"},
		{"ssh-tool", `{"name":"bash","call_id":"bad","args":{"command":"echo fixture","timeout":0,"timeout_seconds":1}}`, "alias_conflict"},
		{"file", `{"name":"write","call_id":"bad","args":{"path":"new.txt","pa\u0074h":"new.txt","content":"must-not-write"}}`, "duplicate_key"},
		{"file", `{"name":"write","call_id":"bad","args":{"file_path":false,"content":"must-not-write"}}`, "invalid_type"},
		{"file", `{"name":"write","call_id":"bad","args":{"filename":"new.txt","content":"must-not-write"}}`, "unknown_field"},
	} {
		w := post(test.endpoint, test.raw)
		if w.Code != 400 || !strings.Contains(w.Body.String(), `"error":"invalid_arguments"`) || !strings.Contains(w.Body.String(), `"code":"`+test.code+`"`) || strings.Contains(w.Body.String(), "new.txt") || strings.Contains(w.Body.String(), "must-not-write") {
			t.Fatalf("%s expected %s, got %d %s", test.endpoint, test.code, w.Code, w.Body.String())
		}
	}
	if len(b.List(p.ID)) != 0 || len(b.Claims(p.ID)) != 0 {
		t.Fatal("invalid arguments created requests or claims")
	}
	for _, file := range []string{"new.txt", "different.txt"} {
		if _, err := os.Stat(filepath.Join(root, file)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("conflict changed workspace", err)
		}
	}
	if w := post("file", `{"name":"write","call_id":"accepted","args":{"path":"same.txt","file_path":"same.txt","content":"accepted"}}`); w.Code != 200 {
		t.Fatalf("same-value aliases rejected: %d %s", w.Code, w.Body.String())
	}
	if w := post("file", `{"name":"write","call_id":"alias-only","args":{"file_path":"alias.txt","content":"accepted"}}`); w.Code != 200 {
		t.Fatalf("alias-only write rejected: %d %s", w.Code, w.Body.String())
	}
	if w := post("tool", `{"name":"grep","call_id":"start","args":{"path":".","pattern":"accepted","offset":1,"glob":"*.txt","context":0,"literal":true,"ignore_case":false,"limit":10}}`); w.Code != 200 || !strings.Contains(w.Body.String(), "same.txt") {
		t.Fatalf("default offset rejected: %d %s", w.Code, w.Body.String())
	}
}
