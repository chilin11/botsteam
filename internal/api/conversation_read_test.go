package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestConversationReadScope(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	const project = "proj_botsteam"
	a, err := db.CreateConversation(ctx, project, "A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := db.CreateConversation(ctx, project, "B")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ id, conv, parent string }{{"root-a", a.ID, ""}, {"child-a", a.ID, "root-a"}, {"private-b", b.ID, ""}} {
		task := &core.Task{ID: item.id, ProjectID: project, ConversationID: item.conv, ParentID: item.parent, AssignedEmployeeID: "bot_frontend", Title: item.id, Mode: core.ModeDirect}
		if err := db.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	var cursor int64
	for _, id := range []string{"root-a", "private-b", "child-a", "private-b"} {
		ev, err := db.RecordEvent(ctx, id, "run", "text_delta", id)
		if err != nil {
			t.Fatal(err)
		}
		if id == "child-a" {
			cursor = ev.ID
		}
	}
	for _, item := range []struct {
		suffix string
		count  int
	}{{"", 3}, {"&conversation_id=" + a.ID, 2}, {"&conversation_id=" + b.ID, 1}, {"&conversation_id=absent", 0}} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, request("GET", "/api/tasks?project_id="+project+item.suffix, nil))
		var rows []core.Task
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != item.count {
			t.Errorf("%s: status=%d tasks=%d want %d", item.suffix, w.Code, len(rows), item.count)
		}
		if item.count == 2 {
			for _, row := range rows {
				if row.ConversationID != a.ID {
					t.Errorf("wrong conversation %s", row.ID)
				}
			}
		}
	}
	for _, skip := range []int64{0, cursor} {
		stream, cancel := context.WithTimeout(ctx, time.Second*2)
		w := &replayRecorder{ResponseRecorder: httptest.NewRecorder()}
		w.onFlush = func() {
			if strings.Contains(w.Body.String(), "event: stream_ready") {
				cancel()
			}
		}
		srv.ServeHTTP(w, request("GET", fmt.Sprintf("/api/events?project_id=%s&conversation_id=%s&after_id=%d", project, a.ID, skip), nil).WithContext(stream))
		cancel()
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, "private-b") || !strings.Contains(body, fmt.Sprintf(`"after_id":%d`, cursor)) || (skip == 0 && (!strings.Contains(body, "root-a") || !strings.Contains(body, "child-a"))) || (skip > 0 && strings.Contains(body, "text_delta")) {
			t.Fatalf("scope/cursor not honored: %s", body)
		}
	}
	// Last historical event belongs to B; A's checkpoint must still complete.
	// Both chats also change between capture of that boundary and the first page.
	stream, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	w := &replayRecorder{ResponseRecorder: httptest.NewRecorder()}
	inserted := false
	w.onFlush = func() {
		if !inserted {
			inserted = true
			for _, x := range []struct{ id, kind, text string }{{"private-b", "text_delta", "HIDDEN-TEXT"}, {"private-b", "task_completed", "HIDDEN-STATE"}, {"child-a", "text_delta", "visible-live"}} {
				if _, err := db.RecordEvent(ctx, x.id, "run", x.kind, x.text); err != nil {
					t.Fatal(err)
				}
			}
		}
		if strings.Contains(w.Body.String(), "event: project_update") {
			cancel()
		}
	}
	srv.ServeHTTP(w, request("GET", "/api/events?project_id="+project+"&conversation_id="+a.ID+"&project_updates=1", nil).WithContext(stream))
	body := w.Body.String()
	before, after, ok := strings.Cut(body, "event: stream_ready")
	if !ok || strings.Contains(body, "private-b") || strings.Contains(body, "HIDDEN") || !strings.Contains(before, "child-a") || strings.Contains(before, "visible-live") || !strings.Contains(after, "visible-live") || strings.Count(after, "event: project_update\ndata: {}") != 1 {
		t.Fatalf("wrong scoped replay/live notification: %s", body)
	}
}
