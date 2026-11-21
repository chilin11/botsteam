package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestHistorySearchAPI(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	project := &core.Project{ID: "project_search", Name: "Search", RootPath: t.TempDir(), Mode: core.ModeDirect}
	if err := db.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertEmployee(ctx, &core.Employee{ID: "bot_search", Name: "Search", Role: "backend"}); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "task_search", ProjectID: project.ID, AssignedEmployeeID: "bot_search", Title: "中文 history", Description: "unique-text", Mode: core.ModeDirect, Status: core.TaskPending}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("GET", path, nil))
		return w
	}
	w := get("/api/history/search?q=" + url.QueryEscape("中文"))
	var page store.HistoryPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Hits) != 1 || page.Hits[0].TaskID != task.ID {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/history/search?q=", "/api/history/search?q=x&before=-1", "/api/history/search?q=x&before=oops", "/api/history/search?q=" + strings.Repeat("x", 201)} {
		if w := get(path); w.Code != 400 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if w := get("/api/conversations/" + task.ConversationID + "?project_id=wrong"); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := get("/api/conversations/" + task.ConversationID + "?project_id=" + project.ID); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := get("/api/history/projects/" + project.ID); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := get("/api/history/projects/missing"); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	// UI session required: a loopback GET without the cookie cannot search history.
	r := httptest.NewRequest("GET", "http://localhost/api/history/search?q=history", nil)
	r.RemoteAddr = "127.0.0.1:40000"
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code == 200 {
		t.Fatal("unauthenticated search allowed")
	}
}
