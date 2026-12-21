package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func TestTurnPatchRealWritesOnly(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	root, data := t.TempDir(), t.TempDir()
	project := "proj_botsteam"
	broker := permissions.New(time.Second, nil)
	if err := broker.SetPolicy(permissions.Policy{ProjectID: project, Root: root, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: data})
	for _, id := range []string{"turn", "first", "second", "other"} {
		p := "turn"
		if id == "turn" || id == "other" {
			p = ""
		}
		if err := db.CreateTask(ctx, &core.Task{ID: id, ProjectID: project, ParentID: p, AssignedEmployeeID: "bot_frontend", Title: id, Mode: core.ModeDirect}); err != nil {
			t.Fatal(err)
		}
	}
	register := func(task string) (string, func()) {
		return broker.Register(ctx, permissions.Run{RunID: "r-" + task, TaskID: task, EmployeeID: "bot_frontend", ProjectID: project, Root: root})
	}
	tool := func(token, name, id, path string, args map[string]string, want int) string {
		t.Helper()
		args["path"] = path
		b, _ := json.Marshal(map[string]any{"call_id": id, "name": name, "args": args})
		r := request("POST", "/api/runtime/file", strings.NewReader(string(b)))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(id, w.Code, w.Body.String())
		}
		if name != "read" && strings.Contains(w.Body.String(), "retained-a") {
			t.Fatal("historical content sent to runtime")
		}
		return w.Body.String()
	}
	get := func(task, proj, path, auth string, want int) string {
		t.Helper()
		r := request("GET", "/api/tasks/"+task+"/changes/file?project_id="+url.QueryEscape(proj)+"&path="+url.QueryEscape(path), nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	auth := "Bearer " + srv.LoginToken()
	p := "sample.txt"
	disk := filepath.Join(root, p)
	external := func(content string) {
		t.Helper()
		if err := os.WriteFile(disk, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	external("context line\nbase\n")
	token, done := register("first")
	tool(token, "write", "a", p, map[string]string{"content": "context line\nretained-a\n"}, 200)
	done()
	external("external context\nbase-two\n")
	token, done = register("second")
	defer done()
	var read struct{ Version string }
	if err := json.Unmarshal([]byte(tool(token, "read", "b0", p, map[string]string{}, 200)), &read); err != nil {
		t.Fatal(err)
	}
	tool(token, "edit", "b1", p, map[string]string{"content": "external context\nretained-b", "expected_version": read.Version}, 200)
	tool(token, "edit", "b2", p, map[string]string{"content": "failed-data", "expected_version": read.Version}, 409)
	external("later unrelated change not in receipts")
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	both := get("turn", project, p, auth, 200)
	review := httptest.NewRecorder()
	srv.ServeHTTP(review, request("GET", "/api/tasks/turn/review/file?project_id="+project+"&path="+p, nil))
	var detail struct {
		Baseline   string            `json:"baseline"`
		Drifted    *bool             `json:"drifted"`
		Operations []json.RawMessage `json:"operations"`
	}
	if review.Code != 200 || json.Unmarshal(review.Body.Bytes(), &detail) != nil || detail.Baseline != "write_patch" || detail.Drifted != nil || len(detail.Operations) != 2 || !strings.Contains(string(detail.Operations[1]), "retained-b") {
		t.Fatalf("turn review did not preserve independent write receipts: %s", review.Body.String())
	}
	for _, s := range []string{"retained-a", "retained-b", "base-two", `"task_id":"first"`, `"task_id":"second"`, `"tool":"edit"`} {
		if !strings.Contains(both, s) {
			t.Fatal("missing", s, both)
		}
	}
	for _, s := range []string{"failed-data", "later unrelated", "external context", "context line"} {
		if strings.Contains(both, s) {
			t.Fatal("contaminated patch", both)
		}
	}
	if strings.Index(both, "retained-b") < strings.Index(both, "retained-a") {
		t.Fatal("receipt order", both)
	}
	if strings.Contains(get("first", project, p, auth, 200), "retained-b") || !strings.Contains(get("other", project, p, auth, 200), `"operations":[]`) {
		t.Fatal("wrong member/turn scope")
	}
	get("turn", "wrong-project", p, auth, 404)
	get("turn", project, p, "", 401)
	get("turn", project, p, "Bearer "+token, 401)
	get("turn", project, "../sample.txt", auth, 400)
	get("turn", project, ".env", auth, 400)
	for _, tc := range []struct{ path, content, reason string }{{"private.txt", "const apiKey = 'needle-private-value'\n", "private"}, {"large.txt", strings.Repeat("text\n", 65), "limit"}} {
		tool(token, "write", tc.path, tc.path, map[string]string{"content": tc.content}, 200)
		body := get("second", project, tc.path, auth, 200)
		if !strings.Contains(body, `"reason":"`+tc.reason+`"`) || strings.Contains(body, "needle-private-value") || strings.Contains(body, `"lines":`) {
			t.Fatal(body)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "binary.txt"), []byte{0, 1, 2}, 0600); err != nil {
		t.Fatal(err)
	}
	tool(token, "write", "binary", "binary.txt", map[string]string{"content": "replace binary"}, 400)
	if !strings.Contains(get("second", project, "binary.txt", auth, 200), `"operations":[]`) {
		t.Fatal("binary falsely recorded")
	}
	// Simulate natural aging using only this test's separate temporary journal.
	journal, err := sql.Open("sqlite3", filepath.Join(data, "turn-patches", "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = journal.Exec(`UPDATE receipts SET at=1`); err != nil {
		t.Fatal(err)
	}
	journal.Close()
	if !strings.Contains(get("turn", project, p, auth, 200), `"operations":[]`) {
		t.Fatal("expired evidence exposed")
	}
}
