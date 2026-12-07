package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func TestForkRouteRejectsBusyAndUnprovedHistory(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.MigrateFork(); err != nil {
		t.Fatal(err)
	}
	e := engine.NewEngine(db, engine.Options{PiPath: "/nonexistent/test-only"})
	defer e.Close(ctx)
	srv := NewServer(db, e, nil)
	task := &core.Task{ID: "task_fork_fixture", ProjectID: "proj_botsteam", Channel: core.ChannelDirect, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Title: "Original question"}
	if err = db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	run := &core.Run{ID: "run_fixture", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	end, err := db.RecordEvent(ctx, task.ID, run.ID, "assistant_message_end", `{"index":1}`)
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/tasks/"+task.ID+"/fork", strings.NewReader(body))
		r.RemoteAddr, r.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		r.Header.Set("Authorization", "Bearer "+srv.LoginToken())
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	body := `{"assistant_end_event_id":` + strconv.FormatInt(end.ID, 10) + `,"request_id":"retry"}`
	if w := post(body); w.Code != 409 || !strings.Contains(w.Body.String(), "conversation_busy") {
		t.Fatalf("busy = %d %s", w.Code, w.Body.String())
	}
	if err = db.FinalizeTask(ctx, task.ID, run.ID, core.TaskCompleted, core.RunSettled, "reply", "", nil); err != nil {
		t.Fatal(err)
	}
	if w := post(body); w.Code != 422 || !strings.Contains(w.Body.String(), "fork_context_unavailable") {
		t.Fatalf("legacy = %d %s", w.Code, w.Body.String())
	}
	if w := post(`{"assistant_end_event_id":1,"request_id":"retry","employee_id":"not-accepted"}`); w.Code != 400 {
		t.Fatalf("accepted caller identity: %d", w.Code)
	}
}
