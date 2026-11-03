package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"botsteam/internal/core"
)

func TestHistoryDeleteAPI(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	ctx := context.Background()
	conversation, err := s.CreateConversation(ctx, "proj_botsteam", "Delete me")
	if err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "delete-api-task", ProjectID: "proj_botsteam", ConversationID: conversation.ID, AssignedEmployeeID: "bot_leader", Title: "test", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	check := func(method, path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq(method, path, nil))
		if w.Code != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	url := "/api/conversations/" + conversation.ID + "?project_id=proj_botsteam"
	check("DELETE", "/api/conversations/"+conversation.ID, http.StatusBadRequest)
	check("DELETE", "/api/conversations/"+conversation.ID+"?project_id=wrong", http.StatusNotFound)
	check("DELETE", url, http.StatusConflict)
	check("DELETE", "/api/projects/proj_botsteam", http.StatusConflict)
	check("DELETE", "/api/projects/direct_bot", http.StatusBadRequest)
	check("PUT", url, http.StatusNotFound) // the server's catch-all hides unsupported methods
	// Session-cookie mutations require CSRF, just like other write APIs.
	w := check("POST", "/api/session", http.StatusOK)
	cookies := w.Result().Cookies()
	req := newReq("DELETE", url, nil)
	req.Header.Del("Authorization")
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF: %d", w.Code)
	}
	req = newReq("DELETE", url, nil)
	req.Header.Del("Authorization")
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing authentication: %d", w.Code)
	}
	if err := s.FinalizeTask(ctx, task.ID, "", core.TaskCompleted, core.RunSettled, "done", "", nil); err != nil {
		t.Fatal(err)
	}
	w = check("DELETE", url, http.StatusOK)
	var result struct {
		OK        bool   `json:"ok"`
		ID        string `json:"id"`
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !result.OK || result.ID != conversation.ID || result.ProjectID != task.ProjectID {
		t.Fatalf("acknowledgment: %s %v", w.Body.String(), err)
	}
	check("DELETE", url, http.StatusNotFound)
	check("DELETE", "/api/projects/proj_botsteam", http.StatusOK)
	check("DELETE", "/api/projects/proj_botsteam", http.StatusNotFound)
}
