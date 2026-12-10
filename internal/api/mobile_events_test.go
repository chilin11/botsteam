package api_test

import (
	"botsteam/internal/core"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMobileSSEKeepsCursorAndLaterEventsAcrossLargePayloads(t *testing.T) {
	srv, db, request := setupTestServer(t)
	ctx := context.Background()
	conversation, err := db.CreateConversation(ctx, "proj_botsteam", "mobile")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.CreateTask(ctx, &core.Task{ID: "wire-mobile", ProjectID: "proj_botsteam", ConversationID: conversation.ID, AssignedEmployeeID: "bot_frontend", Title: "wire", Mode: core.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("大的输出", 100000)
	raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolCallId": "command-1", "toolName": "bash", "summary": big, "exitCode": 7, "args": map[string]any{"command": "echo fixture", "content": big}})
	for _, ev := range []struct{ typ, payload string }{{"tool_execution_end", string(raw)}, {"text_delta", big}, {"text_delta", "visible-next"}, {"task_completed", `{"reply":"done"}`}} {
		if _, err = db.RecordEvent(ctx, "wire-mobile", "run-mobile", ev.typ, ev.payload); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"", "&mobile=1"} {
		stream, cancel := context.WithTimeout(ctx, 2*time.Second)
		w := &replayRecorder{ResponseRecorder: httptest.NewRecorder()}
		w.onFlush = func() {
			if strings.Contains(w.Body.String(), "event: stream_ready") {
				cancel()
			}
		}
		srv.ServeHTTP(w, request("GET", fmt.Sprintf("/api/events?project_id=proj_botsteam&conversation_id=%s%s", conversation.ID, mode), nil).WithContext(stream))
		cancel()
		body := w.Body.String()
		if w.Code != 200 || strings.Count(body, "id: ") != 4 || !strings.Contains(body, "visible-next") || !strings.Contains(body, "stream_ready") || !strings.Contains(body, "task_completed") {
			t.Fatalf("missing history: status=%d size=%d", w.Code, len(body))
		}
		if mode == "" {
			if len(body) < 1<<20 || strings.Contains(body, "mobile_event_omitted") {
				t.Fatal("desktop stream changed")
			}
		} else if len(body) >= 1<<20 || !strings.Contains(body, "mobilePreview") || !strings.Contains(body, "command-1") || !strings.Contains(body, "exitCode") || !strings.Contains(body, "mobile_event_omitted") {
			t.Fatal("mobile stream crossed budget or lost the receipt/gap marker")
		}
	}
}

func TestMobileSubmissionHasQueryableIDAndCannotDispatchTwice(t *testing.T) {
	f := newScheduledFixture(t, func(_ scheduledModelRequest, _ int) scheduledReply { return scheduledReply{Text: "one offline reply"} })
	srv, db, ctx := f.server, f.db, f.ctx
	request := func(method, path string, body io.Reader) *http.Request {
		req := httptest.NewRequest(method, path, body)
		req.RemoteAddr, req.Host = "127.0.0.1:12345", "127.0.0.1:8099"
		req.Header.Set("Authorization", "Bearer "+srv.LoginToken())
		return req
	}
	conversation, err := db.CreateConversation(ctx, "proj_botsteam", "mobile submission")
	if err != nil {
		t.Fatal(err)
	}
	const receipt = "c8bf9c4536344450b7a69d6d80ded7de"
	url := "/api/tasks/task_mobile_" + receipt
	body := fmt.Sprintf(`{"project_id":"proj_botsteam","conversation_id":%q,"assigned_employee_id":"bot_frontend","channel":"project","mode":"direct","title":"mobile fixture","description":"original","client_submission_id":%q}`, conversation.ID, receipt)
	post := httptest.NewRecorder()
	srv.ServeHTTP(post, request("POST", "/api/tasks", strings.NewReader(body)))
	if post.Code != 201 || !strings.Contains(post.Body.String(), "task_mobile_"+receipt) {
		t.Fatalf("create %d %s", post.Code, post.Body)
	}
	duplicate := httptest.NewRecorder()
	srv.ServeHTTP(duplicate, request("POST", "/api/tasks", strings.NewReader(strings.Replace(body, "original", "other", 1))))
	if duplicate.Code < 400 {
		t.Fatal("duplicate dispatched")
	}
	get := httptest.NewRecorder()
	srv.ServeHTTP(get, request("GET", url, nil))
	if get.Code != 200 || !strings.Contains(get.Body.String(), `"description":"original"`) {
		t.Fatalf("receipt %d %s", get.Code, get.Body)
	}
}
