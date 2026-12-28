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

func TestConversationUsageAPIReportsEveryRoundOfTheOwningConversation(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	for _, task := range []*core.Task{
		{ID: "round-1", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Title: "one", Mode: core.ModeLeader},
		{ID: "round-1-member", ParentID: "round-1", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "member", Mode: core.ModeDirect},
	} {
		if err := db.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	first, err := db.GetTask(ctx, "round-1")
	if err != nil || first.ConversationID == "" {
		t.Fatal(first, err)
	}
	if err := db.CreateTask(ctx, &core.Task{ID: "round-2", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Title: "two", Mode: core.ModeLeader, ConversationID: first.ConversationID}); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(ctx, &core.Run{ID: "round-2-run", TaskID: "round-2", EmployeeID: "bot_leader", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordEvent(ctx, "round-2", "round-2-run", "context_usage", `{"usage_scope":"run","usage_final":true,"tokens":{"input":3,"output":4,"cacheRead":500,"cacheWrite":6}}`); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRun(ctx, "round-2-run", core.RunAborted, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateTaskStatus(ctx, "round-2", core.TaskCancelled); err != nil {
		t.Fatal(err)
	}
	get := func(path string) (int, map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request(http.MethodGet, path, nil))
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Code, body
	}
	// The stopped second round is reported by its own endpoint and by the conversation.
	if code, body := get("/api/tasks/round-2/usage"); code != 200 || body["ready"] != true || body["status"] != "cancelled" || body["tokens"].(map[string]any)["total"] != float64(513) {
		t.Fatal(code, body)
	}
	code, body := get("/api/tasks/round-1/conversation-usage")
	if code != 200 || body["conversation_id"] != first.ConversationID || body["rounds"] != float64(2) || body["live_rounds"] != float64(1) || body["counted_rounds"] != float64(1) || body["complete"] != false {
		t.Fatal(code, body)
	}
	tokens, turns := body["tokens"].(map[string]any), body["turns"].([]any)
	if tokens["total"] != float64(513) || tokens["cache_read"] != float64(500) || len(turns) != 2 {
		t.Fatal(body)
	}
	if live := turns[0].(map[string]any); live["task_id"] != "round-1" || live["ready"] != false || live["tokens"] != nil {
		t.Fatal(live)
	}
	code, summary := get("/api/tasks/round-1/conversation-usage?summary=1")
	if code != 200 || len(summary) != 4 || summary["rounds"] != body["rounds"] || summary["counted_rounds"] != body["counted_rounds"] || summary["complete"] != false || summary["tokens"].(map[string]any)["total"] != tokens["total"] {
		t.Fatal(code, summary)
	}
	if code, _ := get("/api/tasks/round-1-member/conversation-usage"); code != 400 {
		t.Fatal(code)
	}
	if code, _ := get("/api/tasks/absent/conversation-usage"); code != 404 {
		t.Fatal(code)
	}
}
