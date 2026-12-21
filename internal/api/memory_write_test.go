package api_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

func TestManagedMemoryWriteCodes(t *testing.T) {
	srv, s, req := setupTestServer(t)
	defer s.Close()
	call := func(method, path, body string, status int, code string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req(method, "/api/memories"+path, strings.NewReader(body)))
		var out map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &out) != nil || code != "" && out["code"] != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return out
	}
	p := &core.Project{ID: "source", Name: "Source workspace", RootPath: t.TempDir(), Mode: core.ModeDirect, DefaultEmployeeID: "bot_frontend"}
	if err := s.UpsertProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	experience := call("POST", "", `{"scope":"employee","employee_id":"bot_frontend","project_id":"source","title":"lesson","content":"experience"}`, 201, "created")
	if detail := call("GET", "/"+experience["id"].(string)+"?project_id=proj_botsteam", "", 200, ""); detail["source_project_name"] != p.Name {
		t.Fatal(detail)
	}
	const base = `{"project_id":"proj_botsteam","title":"manual","content":"alpha fact","aliases":["first"]}`
	original := call("POST", "", base, 201, "created")
	id := original["id"].(string)
	path := "/" + id + "/metadata"
	if same := call("POST", "", base, 200, "unchanged"); same["changed"] != false || same["id"] != id {
		t.Fatal(same)
	}
	for _, key := range []string{"content", "source", "source_task_id", "revision", "access_count", "helpful_count", "employee_id"} {
		call("PATCH", path, fmt.Sprintf(`{"project_id":"proj_botsteam","expected_revision":1,%q:1}`, key), 400, "")
	}
	call("PATCH", path, `{"project_id":"proj_botsteam"}`, 400, "")
	legacy := call("POST", "", fmt.Sprintf(`{"project_id":"proj_botsteam","content":"alpha fact","kind":"core","replaces_id":%q,"expected_revision":1}`, id), 200, "replaced")
	if legacy["id"] != id || legacy["revision"] != float64(2) || legacy["change_type"] != "metadata" || legacy["title"] != "manual" || legacy["kind"] != "core" || len(legacy["aliases"].([]any)) != 1 {
		t.Fatal(legacy)
	}
	stale := call("PATCH", path, `{"project_id":"proj_botsteam","expected_revision":1,"title":"stale"}`, 409, "conflict")
	if stale["reason"] != "revision_mismatch" || stale["current_revision"] != float64(2) || stale["editor"].(map[string]any)["type"] != "user" {
		t.Fatal(stale)
	}
	call("PATCH", path, `{"project_id":"proj_botsteam","expected_revision":2,"kind":"core"}`, 200, "unchanged")
	call("PATCH", path, `{"project_id":"proj_botsteam","expected_revision":2,"aliases":[],"evidence":"evidence"}`, 200, "replaced")
	call("POST", "", `{"project_id":"proj_botsteam","title":"other","content":"known fact"}`, 201, "created")
	replace := func(content string) string {
		return fmt.Sprintf(`{"project_id":"proj_botsteam","title":"updated","content":%q,"replaces_id":%q,"expected_revision":3}`, content, id)
	}
	if dup := call("POST", "", replace("known fact"), 409, "conflict"); dup["reason"] != "duplicate_target" {
		t.Fatal(dup)
	}
	changed := call("POST", "", replace("Alpha fact"), 201, "replaced")
	if changed["id"] == id || changed["revision"] != float64(1) || changed["previous"].(map[string]any)["revision"] != float64(3) {
		t.Fatal(changed)
	}
	if dup := call("POST", "", base, 200, "duplicate_archived"); dup["changed"] != false {
		t.Fatal(dup)
	}
	if archived := call("PATCH", path, `{"project_id":"proj_botsteam","expected_revision":4,"confirm":true}`, 409, "conflict"); archived["reason"] != "inactive" {
		t.Fatal(archived)
	}
	for i := range 9 {
		status, code := 201, "created"
		if i == 8 {
			status, code = 409, "conflict"
		}
		got := call("POST", "", fmt.Sprintf(`{"project_id":"proj_botsteam","title":"core","kind":"core","content":"core%d"}`, i), status, code)
		if i == 8 && got["reason"] != "core_limit" {
			t.Fatal(got)
		}
	}
}
func TestMemoryRefsAuthFeedbackAndPiConflict(t *testing.T) {
	srv, s, req := setupTestServer(t)
	defer s.Close()
	ctx := t.Context()
	task := core.Task{ID: "owner", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "test"}
	if err := s.CreateTask(ctx, &task); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: t.TempDir()})
	if err := s.CreateRun(ctx, &core.Run{ID: "ref-run", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
		t.Fatal(err)
	}
	token, cleanup := broker.Register(ctx, permissions.Run{RunID: "ref-run", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: t.TempDir()})
	defer cleanup()
	call := func(path, body string, runtime bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := req("POST", "/api/"+path, strings.NewReader(body))
		if runtime {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w
	}
	bad := call("runtime/tool", `{"name":"memory_save","call_id":"invalid","args":{"title":"title","content":"PRIVATE_BODY","summary":"Bad. Second."}}`, true, 400)
	if obj := memoryObject(t, bad.Body.String()); obj["code"] != "invalid_input" || obj["reason"] != "summary_invalid" || obj["field"] != "summary" || strings.Contains(bad.Body.String(), "PRIVATE_BODY") {
		t.Fatal(bad.Body.String())
	}
	w := call("runtime/tool", `{"name":"memory_save","call_id":"s","args":{"title":"title","content":"PRIVATE_BODY"}}`, true, 200)
	var result struct{ ID, Code string }
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Code != "created" {
		t.Fatal(w.Body.String())
	}
	conflict := call("runtime/tool", fmt.Sprintf(`{"name":"memory_forget","call_id":"f","args":{"id":%q,"revision":2}}`, result.ID), true, 409)
	if !strings.Contains(conflict.Body.String(), `"code":"conflict"`) {
		t.Fatal(conflict.Body.String())
	}
	refs := fmt.Sprintf(`{"project_id":"proj_botsteam","task_id":"owner","refs":[{"id":%q,"revision":1}]}`, result.ID)
	w = call("memories/resolve", refs, false, 200)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"state":"current"`) || strings.Contains(w.Body.String(), "PRIVATE_BODY") {
		t.Fatal(w.Body.String())
	}
	call("memories/resolve", refs, true, 401)
	call("memories/resolve", strings.Replace(refs, `"revision":1`, `"revision":0`, 1), false, 400)
	feedback := "memories/" + result.ID + "/feedback"
	payload := `{"project_id":"proj_botsteam","task_id":"owner","revision":1,"type":"helpful","request_id":"help-1"}`
	call(feedback, payload, true, 401)
	login := req("POST", "/api/session", nil)
	login.Header.Del("Authorization")
	session := httptest.NewRecorder()
	srv.ServeHTTP(session, login)
	for _, path := range []string{"memories/resolve", feedback} {
		r := req("POST", "/api/"+path, strings.NewReader(`{}`))
		r.Header.Del("Authorization")
		r.AddCookie(session.Result().Cookies()[0])
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("missing CSRF accepted: %s %d", path, w.Code)
		}
	}
	for _, applied := range []bool{true, false} {
		w = call(feedback, payload, false, 200)
		if !strings.Contains(w.Body.String(), fmt.Sprintf(`"applied":%t`, applied)) || !strings.Contains(w.Body.String(), `"helpful_count":1`) {
			t.Fatal(w.Body.String())
		}
	}
	call(feedback, strings.Replace(payload, `"revision":1`, `"revision":2`, 1), false, 409)
}

func TestRuntimeMemoryListErrorProjection(t *testing.T) {
	srv, s, req := setupTestServer(t)
	ctx := t.Context()
	task := core.Task{ID: "list-owner", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "directory"}
	if err := s.CreateTask(ctx, &task); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: t.TempDir()})
	token, cleanup := broker.Register(ctx, permissions.Run{RunID: "list-run", TaskID: task.ID, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Root: t.TempDir()})
	defer cleanup()
	check := func(args string, status int, code, reason, message string) {
		t.Helper()
		body := fmt.Sprintf(`{"name":"memory_list","call_id":"list-%d","args":%s}`, status, args)
		r := req("POST", "/api/runtime/tool", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		obj := memoryObject(t, w.Body.String())
		if w.Code != status || len(obj) != 3 || obj["code"] != code || obj["reason"] != reason || obj["error"] != message {
			t.Fatal(w.Code, obj)
		}
	}
	check(`{"employee_id":"PRIVATE"}`, 400, "invalid_input", "invalid_request", "invalid memory request")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	check(`{}`, 503, "unavailable", "memory_unavailable", "memory service unavailable")
}
