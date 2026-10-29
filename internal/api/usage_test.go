package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"botsteam/internal/core"
)

func TestTurnUsageAPIOnlyReturnsSettledRootTotals(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	for _, task := range []*core.Task{
		{ID: "usage-root", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Title: "usage", Mode: core.ModeLeader},
		{ID: "usage-child", ParentID: "usage-root", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "member", Mode: core.ModeDirect},
	} {
		if err := db.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	get := func(id string) (int, map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(http.MethodGet, "/api/tasks/"+id+"/usage", nil))
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Code, body
	}
	if code, body := get("usage-root"); code != 200 || body["ready"] != false || body["tokens"] != nil || body["bots"] != nil {
		t.Fatal(code, body)
	}
	if code, _ := get("usage-child"); code != 400 {
		t.Fatal(code)
	}
	if code, _ := get("absent"); code != 404 {
		t.Fatal(code)
	}
	if err := db.UpdateTaskStatus(ctx, "usage-root", core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	if code, body := get("usage-root"); code != 200 || body["ready"] != false || body["tokens"] != nil {
		t.Fatal(code, body)
	}
	if err := db.UpdateTaskStatus(ctx, "usage-child", core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	code, body := get("usage-root")
	if code != 200 || body["ready"] != true || body["complete"] != true || body["tokens"].(map[string]any)["total"] != float64(0) {
		t.Fatal(code, body)
	}
}
