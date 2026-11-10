package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestContextStatsAndCompactAPIContracts(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	task := &core.Task{ID: "context-root", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Context fixture"}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	call := func(method, id, action string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(method, "/api/tasks/"+id+"/"+action, strings.NewReader(`{"instructions":"Keep decisions"}`)))
		return w
	}
	for _, id := range []string{task.ID, "missing"} {
		if w := call(http.MethodGet, id, "stats"); w.Code != http.StatusNotFound {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if _, err := db.RecordEvent(ctx, task.ID, "", "context_usage", `{"sessionId":"exact-session","tokens":{"total":900000},"contextUsage":{"tokens":8000,"contextWindow":100000,"percent":8}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordEvent(ctx, task.ID, "", "context_usage", `{"sessionId":"exact-session","tokens":{"total":950000},"contextUsage":{"tokens":800,"contextWindow":100000,"percent":0.8}}`); err != nil {
		t.Fatal(err)
	}
	w := call(http.MethodGet, task.ID, "stats")
	var stats struct {
		SessionID    string `json:"sessionId"`
		ContextUsage struct {
			Tokens int `json:"tokens"`
		} `json:"contextUsage"`
	}
	if json.Unmarshal(w.Body.Bytes(), &stats) != nil || w.Code != http.StatusOK || stats.SessionID != "exact-session" || stats.ContextUsage.Tokens != 800 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call(http.MethodPost, task.ID, "compact"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "busy") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = call(http.MethodPost, "missing", "compact"); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := db.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	if w = call(http.MethodPost, task.ID, "compact"); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body.String())
	}
	remote := &core.Project{ID: "context-remote", Name: "Remote", Mode: core.ModeDirect, DefaultEmployeeID: "bot_frontend", LeaderEmployeeID: "bot_leader", SettingsJSON: "{}", Workspace: &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/srv/fixture", RootIdentity: "device:inode", OS: "linux", Arch: "amd64", PathFlavor: "posix"}}
	if err := db.UpsertProject(ctx, remote); err != nil {
		t.Fatal(err)
	}
	remoteTask := &core.Task{ID: "context-remote-root", ProjectID: remote.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Remote context"}
	if err := db.CreateTask(ctx, remoteTask); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateTaskStatus(ctx, remoteTask.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	// SSH chats keep Pi history locally, so idle compaction is supported; a turn
	// without persisted local history is unavailable, never a remote fallback.
	if w = call(http.MethodPost, remoteTask.ID, "compact"); w.Code != http.StatusNotFound {
		t.Fatal(w.Code, w.Body.String())
	}
}
