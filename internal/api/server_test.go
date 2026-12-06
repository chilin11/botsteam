package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func evalSymlinks(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("eval symlinks %q: %v", path, err)
	}
	return resolved
}

func setupTestServer(t *testing.T) (*api.Server, *store.Store, func(string, string, io.Reader) *http.Request) {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "api_test.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	eng := engine.NewEngine(s, engine.Options{
		MaxConcurrentRuns: 2,
		PiPath:            "pi",
	})

	mockWebFS := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<!DOCTYPE html><html><body>Botsteam IDE Test</body></html>")},
	}

	srv := api.NewServer(s, eng, mockWebFS, tmpDir)
	newReq := func(method, path string, body io.Reader) *http.Request {
		req := httptest.NewRequest(method, path, body)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Host = "127.0.0.1:8099"
		req.Header.Set("Authorization", "Bearer "+srv.LoginToken())
		return req
	}
	return srv, s, newReq
}

func TestServer_RESTEndpoints(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()

	// 1. Health check (unauthenticated, requires loopback)
	req := httptest.NewRequest("GET", "/api/health", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8099"
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 for health, got %d", w.Code)
	}

	// 1b. Session exchange with login token
	body, _ := json.Marshal(map[string]string{"token": srv.LoginToken()})
	req = httptest.NewRequest("POST", "/api/session", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8099"
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("session exchange failed: %d (%s)", w.Code, w.Body.String())
	}
	var sessResp struct {
		CSRF string `json:"csrf"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &sessResp)
	if sessResp.CSRF == "" {
		t.Fatalf("expected non-empty CSRF token")
	}
	// 1c. Seamless desktop session init (without token)
	req = httptest.NewRequest("POST", "/api/session", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8099"
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("seamless session failed: %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), "botsteam_session=") {
		t.Errorf("expected session cookie in seamless auth, got %q", w.Header().Get("Set-Cookie"))
	}

	// 1c. Status & concurrency check
	req = newReq("GET", "/api/status", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "max_concurrency") {
		t.Errorf("expected 200 for status, got %d (%s)", w.Code, w.Body.String())
	}

	// 2. Static root
	req = httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8099"
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Botsteam IDE Test") {
		t.Errorf("failed to serve static root: %s", w.Body.String())
	}

	// 3. List employees
	req = newReq("GET", "/api/employees", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	var emps []core.Employee
	if err := json.Unmarshal(w.Body.Bytes(), &emps); err != nil || len(emps) < 4 {
		t.Fatalf("expected >=4 employees: %v (body: %s)", err, w.Body.String())
	}

	// 4. Update employee model & thinking level
	backend := emps[0]
	backend.ProviderID = "test-provider"
	backend.ModelID = "claude-sonnet-4-custom"
	backend.ThinkingLevel = "high"
	b, _ := json.Marshal(backend)

	req = newReq("PUT", "/api/employees/"+backend.ID, bytes.NewReader(b))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("update employee failed: %d (%s)", w.Code, w.Body.String())
	}
	// The delegated member also needs its own explicit model; it cannot inherit the coordinator's.
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, newReq("POST", "/api/employees/bot_frontend", strings.NewReader(`{"provider_id":"test-provider","model_id":"member-model"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("configure member failed: %d (%s)", w.Code, w.Body.String())
	}

	// 5. Submit task
	taskReq := engine.SubmitTaskRequest{
		ProjectID:          "proj_botsteam",
		Title:              "测试 API 提交任务",
		Description:        "验证 REST API 派发",
		Mode:               core.ModeDirect,
		AssignedEmployeeID: backend.ID,
	}
	tb, _ := json.Marshal(taskReq)
	req = newReq("POST", "/api/tasks", bytes.NewReader(tb))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("submit task failed: %d (%s)", w.Code, w.Body.String())
	}
	var createdTask core.Task
	_ = json.Unmarshal(w.Body.Bytes(), &createdTask)

	// 6. Get task details
	req = newReq("GET", "/api/tasks/"+createdTask.ID, nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get task failed: %d", w.Code)
	}

	// 7. Path traversal guard check (blocked)
	req = newReq("GET", "/api/file?project_id=proj_botsteam&path=../../../../etc/passwd", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden && w.Code != http.StatusBadRequest {
		t.Errorf("expected 403/400 for path traversal, got %d", w.Code)
	}

	// 8. Safe write and read of workspace file
	saveBody, _ := json.Marshal(map[string]string{
		"project_id": "proj_botsteam",
		"path":       "test_safe.txt",
		"content":    "safe content text",
		"version":    "new",
	})
	req = newReq("POST", "/api/file", bytes.NewReader(saveBody))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("save file failed: %d (%s)", w.Code, w.Body.String())
	}

	req = newReq("GET", "/api/file?project_id=proj_botsteam&path=test_safe.txt", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "safe content text") {
		t.Errorf("expected safe file read, got %d (%s)", w.Code, w.Body.String())
	}
	// 8b. Version mismatch conflict (409)
	mismatchBody, _ := json.Marshal(map[string]string{
		"project_id":       "proj_botsteam",
		"path":             "test_safe.txt",
		"content":          "conflict edit",
		"expected_version": "stale_version_hash",
	})
	req = newReq("POST", "/api/file", bytes.NewReader(mismatchBody))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Errorf("expected 409 Conflict for stale version, got %d (%s)", w.Code, w.Body.String())
	}

	// 9. Delegate subtask via API
	parentTask := &core.Task{
		ID:                 core.NewID("task"),
		ProjectID:          "proj_botsteam",
		AssignedEmployeeID: backend.ID,
		Title:              "父级任务",
		Mode:               core.ModeLeader,
		Status:             core.TaskPending,
		CreatedAt:          time.Now().UTC(),
		UpdatedAt:          time.Now().UTC(),
	}
	if err := s.CreateTask(context.Background(), parentTask); err != nil {
		t.Fatalf("create parent task: %v", err)
	}
	_ = s.UpdateTaskStatus(context.Background(), parentTask.ID, core.TaskRunning)

	delegateReq := map[string]any{
		"assigned_employee_id": "bot_frontend",
		"title":                "开发对应的前端页面",
		"description":          "对接后端 API 契约",
		"handoff": core.HandoffContract{
			SourceTaskID:     parentTask.ID,
			SourceEmployeeID: backend.ID,
			Summary:          "后端 API 已经就绪",
			APISpec:          "GET /api/v1/items -> []Item",
		},
	}
	db, _ := json.Marshal(delegateReq)
	req = newReq("POST", "/api/tasks/"+parentTask.ID+"/delegate", bytes.NewReader(db))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("delegate subtask failed: %d (%s)", w.Code, w.Body.String())
	}
	var subtask core.Task
	_ = json.Unmarshal(w.Body.Bytes(), &subtask)
	if subtask.ParentID != parentTask.ID || subtask.AssignedEmployeeID != "bot_frontend" {
		t.Errorf("unexpected delegated subtask: %+v", subtask)
	}

	// 10. Test team stop all
	stopReq := map[string]any{"project_id": "proj_botsteam"}
	sb, _ := json.Marshal(stopReq)
	req = newReq("POST", "/api/team/stop", bytes.NewReader(sb))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 for team stop, got %d (%s)", w.Code, w.Body.String())
	}

	// 11. Test team pivot
	pivotReq := map[string]any{"project_id": "proj_botsteam", "new_goal": "紧急改为纯只读仪表板"}
	pb, _ := json.Marshal(pivotReq)
	req = newReq("POST", "/api/team/pivot", bytes.NewReader(pb))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Errorf("expected 201 for team pivot, got %d (%s)", w.Code, w.Body.String())
	}

	// 12. Test list global memories
	req = newReq("GET", "/api/memories?scope=global", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 for memories, got %d (%s)", w.Code, w.Body.String())
	}

	// 13. Missing stats are unavailable; this queued task is busy for compaction.
	req = newReq("GET", "/api/tasks/"+createdTask.ID+"/stats", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("expected 404 for inactive task stats, got %d (%s)", w.Code, w.Body.String())
	}

	cb, _ := json.Marshal(map[string]string{"instructions": "Summarize task history"})
	req = newReq("POST", "/api/tasks/"+createdTask.ID+"/compact", bytes.NewReader(cb))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Errorf("expected 409 for queued task compact, got %d (%s)", w.Code, w.Body.String())
	}

	// 14. Test employee delete: leader protected, custom deletable
	req = newReq("DELETE", "/api/employees/bot_leader", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400 when deleting leader, got %d", w.Code)
	}

	customBot := core.Employee{ID: "bot_custom_temp", Name: "Temp Specialist", Role: "backend"}
	cbb, _ := json.Marshal(customBot)
	req = newReq("POST", "/api/employees", bytes.NewReader(cbb))
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create custom employee failed: %d %s", w.Code, w.Body.String())
	}

	req = newReq("DELETE", "/api/employees/bot_custom_temp", nil)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("expected 200 when deleting custom employee, got %d (%s)", w.Code, w.Body.String())
	}
}
