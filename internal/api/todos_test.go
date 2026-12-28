package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func TestTodoWriteReplacesChecklistAsDurableEvent(t *testing.T) {
	srv, db, _ := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	root := evalSymlinks(t, t.TempDir())
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	db.UpsertProject(ctx, p)
	broker := permissions.New(150*time.Millisecond, nil)
	broker.LoadPolicies(filepath.Join(t.TempDir(), "permissions.json"))
	srv.ConfigureServices(api.Services{Permissions: broker})
	task := &core.Task{ID: "todo-task", ProjectID: p.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Build page"}
	db.CreateTask(ctx, task)
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	token, done := broker.Register(rctx, permissions.Run{RunID: "todo-run", TaskID: task.ID, ProjectID: p.ID, EmployeeID: "bot_frontend", Root: root})
	defer done()
	call := func(args string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/runtime/tool", strings.NewReader(`{"name":"todo_write","call_id":"c","args":`+args+`}`))
		req.RemoteAddr, req.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}

	for _, bad := range []string{`{}`, `{"todos":[{"content":"  ","status":"pending"}]}`, `{"todos":[{"content":"x","status":"done"}]}`, `{"todos":[{"content":"x","status":"pending","priority":"urgent"}]}`, `{"todos":"x"}`} {
		if w := call(bad); w.Code != 400 {
			t.Fatalf("invalid %s accepted: %d %s", bad, w.Code, w.Body.String())
		}
	}
	many := make([]map[string]string, 51)
	for i := range many {
		many[i] = map[string]string{"content": "step", "status": "pending"}
	}
	raw, _ := json.Marshal(map[string]any{"todos": many})
	if w := call(string(raw)); w.Code != 400 {
		t.Fatalf("51 todos accepted: %d", w.Code)
	}

	w := call(`{"todos":[{"content":"Read  the\nspec","status":"completed"},{"content":"Write page","status":"in_progress","priority":"high"},{"content":"Run checks","status":"pending"},{"content":"Old idea","status":"cancelled"}]}`)
	if w.Code != 200 {
		t.Fatalf("todo_write = %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Revision int64    `json:"revision"`
		Text     string   `json:"text"`
		Warnings []string `json:"warnings"`
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	if out.Revision == 0 || out.Text != "Checklist updated: 1/3 completed; current: Write page" || len(out.Warnings) != 0 {
		t.Fatalf("result = %+v", out)
	}
	if w = call(`{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"in_progress"}]}`); w.Code != 200 || !strings.Contains(w.Body.String(), "only one item in_progress") {
		t.Fatalf("double in_progress should warn, got %d %s", w.Code, w.Body.String())
	}
	if w = call(`{"todos":[]}`); w.Code != 200 || !strings.Contains(w.Body.String(), "Checklist cleared") {
		t.Fatalf("clear = %d %s", w.Code, w.Body.String())
	}

	events, err := db.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var payloads []string
	for _, ev := range events {
		if ev.Type == "todo_update" {
			if ev.RunID != "todo-run" {
				t.Fatalf("event run = %q", ev.RunID)
			}
			payloads = append(payloads, ev.Payload)
		}
	}
	if len(payloads) != 3 {
		t.Fatalf("todo events = %d, want 3 (invalid calls must not be recorded)", len(payloads))
	}
	if !strings.Contains(payloads[0], `"content":"Read the spec"`) || !strings.Contains(payloads[0], `"priority":"high"`) || payloads[2] != `{"todos":[]}` {
		t.Fatalf("payloads = %v", payloads)
	}
	if err := db.CreateRun(ctx, &core.Run{ID: "todo-run", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
		t.Fatal(err)
	}
	record := func(kind, data string) {
		t.Helper()
		if _, err := db.RecordEvent(ctx, task.ID, "todo-run", "tool_execution_"+kind, data); err != nil {
			t.Fatal(err)
		}
	}
	const closeList = `{"todos":[{"content":"Build package","status":"completed"}]}`
	check := func(want ...string) {
		t.Helper()
		w := call(closeList)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Warnings) != len(want) || strings.Contains(w.Body.String(), "PRIVATE") {
			t.Fatalf("expected %v, got %s", want, w.Body.String())
		}
		for i, part := range want {
			if !strings.Contains(out.Warnings[i], part) {
				t.Fatal(out.Warnings)
			}
		}
	}
	record("start", `{"toolName":"bash","toolCallId":"pwd","args":{"command":"pwd"}}`)
	record("end", `{"toolName":"bash","toolCallId":"pwd","exitCode":0}`)
	record("end", `{"toolName":"edit","isError":false}`)
	check()
	job := store.CommandJob{ID: "job", TaskID: task.ID, RunID: "todo-run", ToolCallID: "bg", Owner: store.CommandJobOwner{ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, SessionKey: "todo"}}
	if err := db.ReserveCommandJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := db.StartCommandJob(ctx, job.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DetachCommandJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	record("end", `{"toolName":"bash","toolCallId":"bg","background":true,"outcomeUnconfirmed":true}`)
	check("confirmed exit")
	zero := 0
	if _, err := db.FinishCommandJob(ctx, job.ID, "exited", "", &zero, store.CommandJobTail{Output: "PRIVATE"}, true); err != nil {
		t.Fatal(err)
	}
	check()
	record("start", `{"toolName":"bash","toolCallId":"build","args":{"command":"npm run build"}}`)
	record("end", `{"toolName":"bash","toolCallId":"build","exitCode":0}`)
	record("end", `{"toolName":"apply_patch","isError":true}`)
	record("end", `{"toolName":"apply_patch","isError":false,"outcomeUnconfirmed":true}`)
	check()
	record("end", `{"toolName":"apply_patch","isError":false,"changedPaths":["PRIVATE.go"]}`)
	check("rebuild requested artifacts")
	record("start", `{"toolName":"bash","toolCallId":"retry","args":{"command":"npm run build"}}`)
	record("end", `{"toolName":"bash","toolCallId":"retry","exitCode":0}`)
	check()
	record("end", `{"toolName":"apply_patch","isError":true,"changedPaths":["PRIVATE.go"]}`)
	check("rebuild requested artifacts")
	record("end", `{"toolName":"bash","toolCallId":"bad","exitCode":2,"args":{"command":"echo PRIVATE"}}`)
	record("end", `{"toolName":"powershell","toolCallId":"lost","outcomeUnconfirmed":true,"exitCode":0}`)
	check("failed or was blocked", "confirmed exit", "rebuild requested artifacts")
}
