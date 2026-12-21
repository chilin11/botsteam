package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/permissions"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRuntimeFileToolsObserveActualChangesAndRetainClaims(t *testing.T) {
	t.Setenv("BOTSTEAM_POST_EDIT_DIAGNOSTICS", "1")
	srv, db, request := setupTestServer(t)
	defer db.Close()
	root := t.TempDir()
	broker := permissions.New(time.Second, nil)
	if err := broker.SetPolicy(permissions.Policy{ProjectID: "proj_botsteam", Root: root, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker})
	token, cleanup := broker.Register(context.Background(), permissions.Run{RunID: "files", TaskID: "writer", ProjectID: "proj_botsteam", Root: root})
	defer cleanup()
	other, done := broker.Register(context.Background(), permissions.Run{RunID: "other", TaskID: "other-writer", ProjectID: "proj_botsteam", Root: root})
	defer done()
	post := func(token, name, id string, args map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"name": name, "call_id": id, "args": args})
		r := request("POST", "/api/runtime/file", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	bad := "package demo\nvar x = )\n"
	written := post(token, "write", "syntax", map[string]any{"path": "bad.go", "content": bad})
	if written.Code != 200 || !strings.Contains(written.Body.String(), `"source":"go/parser"`) || !strings.Contains(written.Body.String(), `"line":2`) || strings.Contains(written.Body.String(), "var x") {
		t.Fatal("syntax error must not fail the write or return source", written.Code, written.Body.String())
	}
	if content, err := os.ReadFile(filepath.Join(root, "bad.go")); err != nil || string(content) != bad {
		t.Fatal("syntax error rolled back the publication", err)
	}
	for i, tc := range []struct {
		before, after  string
		added, removed int
	}{
		{"", "one\ntwo\n", 2, 0}, {"same\n", "same\n", 0, 0}, {"a\nkeep\nb\n", "A\nkeep\nB\nextra\n", 3, 2},
		{"old", "", 0, 1}, {"one\n", "one", 1, 1}, {"你好\n尾\n", "你好\n新\n尾\n", 1, 0},
	} {
		name := fmt.Sprintf("nested/file-%d.txt", i)
		if tc.before != "" {
			os.MkdirAll(filepath.Join(root, "nested"), 0700)
			os.WriteFile(filepath.Join(root, name), []byte(tc.before), 0600)
		}
		w := post(token, "write", fmt.Sprintf("write-%d", i), map[string]any{"path": name, "content": tc.after, "changes": map[string]int{"added": 999, "removed": 999}})
		var result struct {
			Changes *struct {
				Added   int `json:"added"`
				Removed int `json:"removed"`
			} `json:"changes"`
		}
		json.Unmarshal(w.Body.Bytes(), &result)
		if w.Code != 200 || result.Changes == nil || result.Changes.Added != tc.added || result.Changes.Removed != tc.removed {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
		actual, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(actual) != tc.after {
			t.Fatal("file result not real", err)
		}
		if strings.Contains(w.Body.String(), `"content"`) || strings.Contains(w.Body.String(), `"diff"`) {
			t.Fatal("write returned body/diff", w.Body.String())
		}
	}
	os.WriteFile(filepath.Join(root, "edits.txt"), []byte("first\nsecond\nthird\n"), 0600)
	snapshot := post(token, "read", "snapshot", map[string]any{"path": "edits.txt"})
	var read struct {
		Content string `json:"content"`
		Version string `json:"version"`
	}
	json.Unmarshal(snapshot.Body.Bytes(), &read)
	if snapshot.Code != 200 || read.Content != "first\nsecond\nthird\n" || read.Version == "" {
		t.Fatal(snapshot.Code, snapshot.Body.String())
	}
	w := post(token, "edit", "edit", map[string]any{"path": "edits.txt", "content": "second\nLAST\nEXTRA\nthird\n", "expected_version": read.Version})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"added":2`) || !strings.Contains(w.Body.String(), `"removed":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	actual, _ := os.ReadFile(filepath.Join(root, "edits.txt"))
	if string(actual) != "second\nLAST\nEXTRA\nthird\n" {
		t.Fatal("edits were not matched against original", string(actual))
	}
	w = post(other, "write", "conflict", map[string]any{"path": "edits.txt", "content": "other"})
	if w.Code != 403 || !strings.Contains(w.Body.String(), "owned by member") {
		t.Fatal("lost successful file claim", w.Code, w.Body.String())
	}
	// The first successful write reserved a missing path before MkdirAll and
	// Rename. A second spelling must now follow actual volume semantics.
	const original, variant = "Drafts/Deep/Notes.txt", "drafts/deep/notes.txt"
	w = post(token, "write", "new-claim", map[string]any{"path": original, "content": "owner"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, statErr := os.Stat(filepath.Join(root, variant))
	w = post(other, "write", "case-variant", map[string]any{"path": variant, "content": "other"})
	if statErr == nil {
		if w.Code != 403 || !strings.Contains(w.Body.String(), "owned by member") {
			t.Fatal("published alias escaped claim", w.Code, w.Body.String())
		}
	} else if !os.IsNotExist(statErr) || w.Code != 200 {
		t.Fatal("independent spelling denied", statErr, w.Code, w.Body.String())
	}
	if got, err := os.ReadFile(filepath.Join(root, original)); err != nil || string(got) != "owner" {
		t.Fatal("original overwritten", string(got), err)
	}
	os.WriteFile(filepath.Join(root, "failed.txt"), []byte("unchanged"), 0600)
	w = post(token, "edit", "bad-edit", map[string]any{"path": "failed.txt", "content": "bad", "expected_version": "stale-version"})
	if w.Code == 200 || strings.Contains(w.Body.String(), `"changes"`) {
		t.Fatal("failed edit has counts", w.Body.String())
	}
	w = post(other, "write", "after-failure", map[string]any{"path": "failed.txt", "content": "other"})
	if w.Code != 200 {
		t.Fatal("failed call retained file claim", w.Code, w.Body.String())
	}
	for _, name := range []string{"../outside.txt", "AGENTS.md", ".env", "linked.txt"} {
		if name == "linked.txt" {
			os.Symlink(filepath.Join(root, "edits.txt"), filepath.Join(root, name))
		}
		w = post(token, "write", name, map[string]any{"path": name, "content": "denied"})
		if w.Code != 403 {
			t.Fatal("unsafe file write allowed", name, w.Code, w.Body.String())
		}
	}
	// A bounded diff budget must not turn a real, successful write into +0/-0.
	os.WriteFile(filepath.Join(root, "large.txt"), []byte(strings.Repeat("old\n", 21000)), 0600)
	w = post(token, "write", "large", map[string]any{"path": "large.txt", "content": strings.Repeat("new\n", 21000)})
	if w.Code != 200 || strings.Contains(w.Body.String(), `"changes"`) {
		t.Fatal("unavailable stats must stay unknown", w.Code, w.Body.String())
	}
	for _, p := range []string{"nested", "."} {
		files, _ := os.ReadDir(filepath.Join(root, p))
		for _, f := range files {
			if strings.HasPrefix(f.Name(), ".botsteam-write-") {
				t.Fatal("leaked write checkpoint", f.Name())
			}
		}
	}
}

func TestRuntimeFileToolsRejectDisabledRoleBeforeApproval(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{Permissions: broker})
	token, cleanup := broker.Register(context.Background(), permissions.Run{RunID: "disabled", TaskID: "disabled", ProjectID: "proj_botsteam", Root: t.TempDir(), ToolCapabilities: []string{}})
	defer cleanup()
	r := request("POST", "/api/runtime/file", strings.NewReader(`{"name":"write","call_id":"disabled","args":{"path":"a.txt","content":"denied"}}`))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "disabled") || len(broker.List("")) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
