package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func TestDirectorylessAPIResolveHiddenAndNoWorkspaceFallback(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	eng := engine.NewEngine(s, engine.Options{PiPath: "/nonexistent/offline-pi"})
	defer eng.Close(context.Background())
	root := t.TempDir()
	if err = os.WriteFile(filepath.Join(root, "visible.txt"), []byte("must not leak"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(s, eng, nil, root)
	broker := permissions.New(time.Second, nil)
	srv.ConfigureServices(api.Services{Permissions: broker})
	request := func(method, path string, payload any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.RemoteAddr, r.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		r.Header.Set("Authorization", "Bearer "+srv.LoginToken())
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	if w := request("POST", "/api/direct", map[string]string{"employee_id": "not-a-bot"}); w.Code != 404 {
		t.Fatalf("unknown bot: %d %s", w.Code, w.Body.String())
	}
	if w := request("POST", "/api/direct", map[string]string{}); w.Code != 400 {
		t.Fatalf("missing bot: %d", w.Code)
	}
	var wg sync.WaitGroup
	errs := make(chan string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := request("POST", "/api/direct", map[string]string{"employee_id": "bot_frontend"})
			var p core.Project
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || !core.IsDirectorylessProject(&p) || p.ID != core.DirectorylessProjectID("bot_frontend") {
				errs <- fmt.Sprintf("%d %s", w.Code, w.Body.String())
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	p, _ := s.GetProject(context.Background(), core.DirectorylessProjectID("bot_frontend"))
	w := request("GET", "/api/projects", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), p.ID) || !strings.Contains(w.Body.String(), "proj_botsteam") {
		t.Fatalf("hidden projects leaked: %d %s", w.Code, w.Body.String())
	}
	w = request("POST", "/api/projects", map[string]string{"root_path": root})
	if w.Code != 200 || strings.Contains(w.Body.String(), p.ID) {
		t.Fatalf("rootless chat participated in folder dedup: %s", w.Body.String())
	}
	w = request("POST", "/api/projects", map[string]string{"id": p.ID, "root_path": root})
	if w.Code != 400 {
		t.Fatal("hidden root rewritten through projects API")
	}
	for _, path := range []string{"/api/files", "/api/file?path=visible.txt", "/api/diff?path=visible.txt", "/api/preview?path=visible.txt", "/api/permission-policy", "/api/permissions", "/api/mcp"} {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		w := request("GET", path+sep+"project_id="+p.ID, nil)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "directory") || strings.Contains(w.Body.String(), "must not leak") {
			t.Errorf("workspace fallback at %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		path string
		body any
	}{
		{"/api/file", map[string]string{"project_id": p.ID, "path": "visible.txt", "content": "overwrite", "expected_version": "x"}},
		{"/api/permission-policy", map[string]any{"project_id": p.ID, "capabilities": []string{"shell"}}},
		{"/api/mcp", map[string]any{"project_id": p.ID, "servers": []any{}}},
		{"/api/mcp/test", map[string]any{"project_id": p.ID, "server_id": "x", "confirm": true}},
	} {
		w := request("POST", tc.path, tc.body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "directory") {
			t.Errorf("workspace mutation at %s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	for _, body := range []map[string]string{
		{"channel": "project", "assigned_employee_id": "bot_frontend"},
		{"channel": "direct", "assigned_employee_id": "bot_frontend", "mode": "leader"},
		{"channel": "direct", "assigned_employee_id": "bot_backend_senior"},
		{"channel": "direct", "assigned_employee_id": "bot_frontend", "conversation_id": "foreign"},
	} {
		body["project_id"], body["title"] = p.ID, "Reject invalid chat"
		if w := request("POST", "/api/tasks", body); w.Code != 400 {
			t.Fatalf("invalid rootless submit accepted: %d %s", w.Code, w.Body.String())
		}
	}
	token, cleanup := broker.Register(context.Background(), permissions.Run{RunID: "test_run", TaskID: "test_task", ProjectID: p.ID, EmployeeID: p.DefaultEmployeeID, Root: root})
	defer cleanup()
	for _, body := range []string{`{"call_id":"x","tool":"read","input":{"path":"visible.txt"}}`, `{"call_id":"x","tool":"bash","input":{"command":"pwd"}}`, `{"call_id":"x","tool":"mcp__x__test","input":{}}`} {
		r := httptest.NewRequest("POST", "/api/runtime/authorize", strings.NewReader(body))
		r.RemoteAddr, r.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "directory") {
			t.Errorf("runtime fallback: %d %s", w.Code, w.Body.String())
		}
	}
	data, _ := os.ReadFile(filepath.Join(root, "visible.txt"))
	if string(data) != "must not leak" {
		t.Fatal("workspace file was mutated")
	}
}

func TestDirectorylessAPIAttachActiveAndEmpty(t *testing.T) {
	srv, s, newReq := setupTestServer(t)
	defer s.Close()
	ctx := context.Background()
	source, err := s.ResolveDirectorylessProject(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	target := &core.Project{ID: "target", RootPath: t.TempDir(), Mode: core.ModeLeader}
	if err = s.UpsertProject(ctx, target); err != nil {
		t.Fatal(err)
	}
	request := func(employeeID, projectID string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]string{"employee_id": employeeID, "project_id": projectID})
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq("POST", "/api/direct/attach", bytes.NewReader(raw)))
		return w
	}
	if w := request("missing", target.ID); w.Code != 404 {
		t.Fatalf("unknown bot attach: %d %s", w.Code, w.Body.String())
	}
	if w := request(source.DefaultEmployeeID, "missing"); w.Code != 404 {
		t.Fatalf("unknown target: %d", w.Code)
	}
	if w := request(source.DefaultEmployeeID, source.ID); w.Code != 400 {
		t.Fatalf("rootless target: %d", w.Code)
	}
	task := &core.Task{ID: core.NewID("task"), ProjectID: source.ID, AssignedEmployeeID: source.DefaultEmployeeID, Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Pending"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if w := request(source.DefaultEmployeeID, target.ID); w.Code != 409 {
		t.Fatalf("pending attachment: %d %s", w.Code, w.Body.String())
	}
	if err = s.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	w := request(source.DefaultEmployeeID, target.ID)
	var attached store.DirectAttachment
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &attached) != nil || attached.ProjectID != target.ID || attached.EmployeeID != source.DefaultEmployeeID || attached.ConversationID == "" {
		t.Fatalf("attachment response: %d %s", w.Code, w.Body.String())
	}
	w = request("bot_backend_senior", target.ID) // no /api/direct and no message yet
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &attached) != nil {
		t.Fatalf("empty chat attach: %d %s", w.Code, w.Body.String())
	}
	conv, _ := s.GetConversation(ctx, attached.ConversationID)
	if conv == nil || conv.TurnCount != 0 {
		t.Fatalf("missing empty conversation: %+v", conv)
	}
}
