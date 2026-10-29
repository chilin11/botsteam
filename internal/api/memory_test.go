package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestMemoryManagementAPIReviewIsolationAndConflicts(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	ctx := context.Background()
	m := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: "proj_botsteam", EmployeeID: "bot_backend_senior", Title: "API memory", Content: "candidate visible in knowledge panel"}
	if err := s.SaveMemory(ctx, m); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq(method, path, strings.NewReader(body)))
		return w
	}
	w := request("GET", "/api/memories?project_id=proj_botsteam&verification=candidate", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), m.ID) {
		t.Fatalf("candidate listing failed: %d %s", w.Code, w.Body.String())
	}
	w = request("GET", "/api/memories?scope=project&project_id=proj_botsteam", "")
	if w.Code != 200 {
		t.Fatalf("frontend project query failed: %d %s", w.Code, w.Body.String())
	}
	w = request("POST", "/api/memories/"+m.ID+"/review", `{"project_id":"foreign","revision":1,"verification":"validated"}`)
	if w.Code != 404 {
		t.Fatalf("cross-project review got %d", w.Code)
	}
	w = request("POST", "/api/memories/"+m.ID+"/review", `{"project_id":"proj_botsteam","revision":1,"verification":"validated"}`)
	if w.Code != 200 {
		t.Fatalf("review failed: %d %s", w.Code, w.Body.String())
	}
	w = request("POST", "/api/memories/"+m.ID+"/review", `{"project_id":"proj_botsteam","revision":1,"verification":"stale"}`)
	if w.Code != 409 {
		t.Fatalf("lost update not rejected: %d", w.Code)
	}
	w = request("GET", "/api/memories/"+m.ID+"/revisions/1?project_id=proj_botsteam", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"candidate"`) {
		t.Fatalf("old revision missing: %d %s", w.Code, w.Body.String())
	}
	w = request("GET", "/api/memories/"+m.ID+"/revisions/1?project_id=foreign", "")
	if w.Code != 404 {
		t.Fatal("revision crossed project boundary")
	}
	w = request("POST", "/api/memories", `{"project_id":"proj_botsteam","title":"manual","content":"explicit user fact","verification":"validated"}`)
	if w.Code != 400 {
		t.Fatal("caller selected status accepted")
	}
	w = request("POST", "/api/memories", `{"project_id":"proj_botsteam","title":"manual","content":"explicit user fact"}`)
	if w.Code != 201 {
		t.Fatalf("manual fact failed: %d %s", w.Code, w.Body.String())
	}
	// Browser mutation still requires CSRF even after seamless local session creation.
	session := httptest.NewRecorder()
	req := newReq("POST", "/api/session", nil)
	req.Header.Del("Authorization")
	srv.ServeHTTP(session, req)
	req = newReq("POST", "/api/memories/"+m.ID+"/review", strings.NewReader(`{"project_id":"proj_botsteam","revision":2,"verification":"stale"}`))
	req.Header.Del("Authorization")
	for _, cookie := range session.Result().Cookies() {
		req.AddCookie(cookie)
	}
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("review without CSRF got %d", w.Code)
	}
}

func TestProjectSkillsEndpointReturnsSafeMetadata(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	skill := &core.Skill{ProjectID: "proj_botsteam", EmployeeID: "bot_backend_senior", Name: "safe-skill", Description: "<img src=x onerror=alert(1)>", Body: "PRIVATE SKILL BODY", Active: true}
	if err := s.SaveSkill(context.Background(), skill); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, newReq("GET", "/api/skills?project_id=proj_botsteam", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "safe-skill") || strings.Contains(w.Body.String(), "PRIVATE SKILL BODY") {
		t.Fatalf("project skills broken/leaky: %d %s", w.Code, w.Body.String())
	}
	var result []core.Skill
	if err := json.NewDecoder(bytes.NewReader(w.Body.Bytes())).Decode(&result); err != nil {
		t.Fatal(err)
	}
	// Project skill bodies stay private; only the app's static built-in documents carry a body.
	if len(result) != 1+len(store.BuiltinSkills()) || result[0].Name != "safe-skill" || result[0].Body != "" || !result[1].Builtin || result[1].Body == "" {
		t.Fatal(fmt.Sprintf("unexpected skills: %+v", result))
	}
	list, err := s.ListMemories(context.Background(), store.MemoryFilter{Scope: core.ScopeGlobal})
	if err != nil || len(list) == 0 {
		t.Fatal("generic facts missing")
	}
}

func TestRecordedMemoryAPIIsHonestAndUserManagementRemainsOptional(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	ctx := context.Background()
	task := &core.Task{ID: "recorded-api-source", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_backend_senior", Title: "memory API", Mode: core.ModeDirect}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	m := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, SourceTaskID: task.ID, Source: "bot", Title: "recorded fact", Content: "needle automatically recorded, not independently verified", Evidence: "model-reported context only"}
	if err := s.SaveMemory(ctx, m); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq(method, path, strings.NewReader(body)))
		return w
	}
	w := request("GET", "/api/memories?project_id=proj_botsteam&verification=recorded", "")
	var list []core.MemoryEntry
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != 200 || len(list) != 1 || list[0].ID != m.ID || list[0].Verification != core.VerificationRecorded || list[0].Source != "bot" || list[0].Evidence != m.Evidence {
		t.Fatalf("recorded metadata lost or mislabeled: %d %s %v", w.Code, w.Body.String(), err)
	}
	found, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 5)
	recalled := false
	for _, row := range found {
		if row.ID == m.ID && row.Revision == 1 && row.Verification == core.VerificationRecorded {
			recalled = true
		}
	}
	if err != nil || !recalled {
		t.Fatalf("fact required a review before recall: %v %+v", err, found)
	}
	w = request("POST", "/api/memories/"+m.ID+"/review", `{"project_id":"proj_botsteam","revision":1,"verification":"validated"}`)
	if w.Code != 200 {
		t.Fatalf("optional user confirmation failed: %d %s", w.Code, w.Body.String())
	}
	w = request("GET", "/api/memories/"+m.ID+"/revisions/1?project_id=proj_botsteam", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"verification":"recorded"`) || !strings.Contains(w.Body.String(), "model-reported context only") {
		t.Fatalf("optional confirmation rewrote original trust: %d %s", w.Code, w.Body.String())
	}
	w = request("POST", "/api/memories/"+m.ID+"/review", `{"project_id":"proj_botsteam","revision":1,"verification":"stale"}`)
	if w.Code != 409 {
		t.Fatalf("recorded management CAS failed: %d %s", w.Code, w.Body.String())
	}
	w = request("POST", "/api/memories/"+m.ID+"/review", `{"project_id":"proj_botsteam","revision":2,"verification":"stale"}`)
	if w.Code != 200 {
		t.Fatalf("optional revocation failed: %d %s", w.Code, w.Body.String())
	}
	found, err = s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "needle", 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range found {
		if row.ID == m.ID {
			t.Fatalf("revoked fact still recalled: %+v", row)
		}
	}
}
