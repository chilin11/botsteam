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
		t.Fatalf("unexpected skills: %+v", result)
	}
	list, err := s.ListMemories(context.Background(), store.MemoryFilter{Scope: core.ScopeProject, ProjectID: "proj_botsteam"})
	if err != nil || len(list) == 0 {
		t.Fatal("project facts missing", err)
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

func TestMemoryAPIReplacementPinsRevisionAndPersistsAliases(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	request := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq("POST", "/api/memories", strings.NewReader(body)))
		return w
	}
	w := request(`{"project_id":"proj_botsteam","title":"Clipboard","content":"Use main frame permission","aliases":["复制失败","Clipboard","CLIPBOARD"]}`)
	var original core.MemoryEntry
	if err := json.Unmarshal(w.Body.Bytes(), &original); err != nil || w.Code != 201 || len(original.Aliases) != 2 {
		t.Fatalf("aliases: %d %s %v", w.Code, w.Body.String(), err)
	}
	for _, revision := range []int{0, 2} {
		w = request(fmt.Sprintf(`{"project_id":"proj_botsteam","title":"Correction","content":"Stale correction","replaces_id":%q,"expected_revision":%d}`, original.ID, revision))
		if w.Code != 409 {
			t.Fatalf("revision %d accepted: %d %s", revision, w.Code, w.Body.String())
		}
	}
	current, _ := s.GetMemory(context.Background(), original.ID)
	if current.Revision != 1 || current.Verification != core.VerificationValidated {
		t.Fatal("conflict changed target")
	}
	w = request(fmt.Sprintf(`{"project_id":"proj_botsteam","title":"Correction","content":"Use corrected permission","aliases":["复制修复"],"replaces_id":%q,"expected_revision":1}`, original.ID))
	if w.Code != 201 {
		t.Fatalf("correction: %d %s", w.Code, w.Body.String())
	}
	current, _ = s.GetMemory(context.Background(), original.ID)
	if current.Revision != 2 || current.Verification != core.VerificationStale {
		t.Fatal("replacement failed to archive target")
	}
	old, _ := s.GetMemoryRevision(context.Background(), original.ID, 1)
	if len(old.Aliases) != 2 || old.Verification != core.VerificationValidated {
		t.Fatal("replacement rewrote original snapshot")
	}
}

func TestMemoryManagementAllProjectsRequiresExplicitBotScope(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	ctx := context.Background()
	personal := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: "proj_botsteam", EmployeeID: "bot_backend_senior", Title: "owned experience", Content: "owned across projects", Verification: core.VerificationValidated}
	if err := s.SaveMemory(ctx, personal); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query   string
		status  int
		visible bool
	}{
		{"scope=employee&employee_id=bot_backend_senior", 200, false},
		{"scope=employee&employee_id=bot_backend_senior&all_projects=true", 200, true},
		{"scope=employee&employee_id=bot_frontend&all_projects=true", 200, false},
		{"scope=employee&all_projects=true", 400, false},
		{"scope=project&project_id=proj_botsteam&all_projects=true", 400, false},
		{"scope=employee&employee_id=bot_backend_senior&project_id=proj_botsteam&all_projects=true", 400, false},
		{"scope=employee&employee_id=bot_backend_senior&all_projects=maybe", 400, false},
	} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq("GET", "/api/memories?"+tc.query, nil))
		if w.Code != tc.status || strings.Contains(w.Body.String(), personal.ID) != tc.visible {
			t.Fatalf("%s: %d %s", tc.query, w.Code, w.Body.String())
		}
	}
}

func TestMemoryReferenceDetailRequiresUserIdentity(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	m := &core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: "bot_backend_senior", Title: "private reference", Content: "PRIVATE_REFERENCE_BODY", Verification: core.VerificationValidated}
	if err := s.SaveMemory(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, newReq("GET", "/api/memories/"+m.ID, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), m.Content) {
		t.Fatalf("user detail: %d %s", w.Code, w.Body.String())
	}
	r := newReq("GET", "/api/memories/"+m.ID, nil)
	r.Header.Set("Authorization", "Bearer runtime-only-not-ui")
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if w.Code != 401 || strings.Contains(w.Body.String(), m.Content) {
		t.Fatalf("non-user detail: %d %s", w.Code, w.Body.String())
	}
}
