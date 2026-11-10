package api_test

import (
	"botsteam/internal/core"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDirectStopAPIConversationScope(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "mixed"}[mixed], func(t *testing.T) {
			srv, db, request := setupTestServer(t)
			defer db.Close()
			ctx := context.Background()
			a := &core.Task{ID: "api-stop-a", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", ConversationID: "single-api", Channel: core.ChannelProject, Mode: core.ModeDirect, Title: "A"}
			conv, err := db.CreateConversation(ctx, a.ProjectID, "single-api")
			if err != nil {
				t.Fatal(err)
			}
			a.ConversationID = conv.ID
			b := *a
			b.ID = "api-stop-b"
			b.AssignedEmployeeID = "bot_reviewer"
			if mixed {
				b.Mode = core.ModeLeader
			}
			for _, task := range []*core.Task{a, &b} {
				if err := db.CreateTask(ctx, task); err != nil {
					t.Fatal(err)
				}
			}
			w := httptest.NewRecorder()
			body, _ := json.Marshal(map[string]string{"project_id": a.ProjectID, "assigned_employee_id": a.AssignedEmployeeID, "conversation_id": a.ConversationID})
			srv.ServeHTTP(w, request("POST", "/api/direct/stop", strings.NewReader(string(body))))
			want := 200
			if mixed {
				want = 409
			}
			if w.Code != want {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			var response struct {
				OK  bool     `json:"ok"`
				IDs []string `json:"task_ids"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.OK == mixed || (!mixed && len(response.IDs) != 2) {
				t.Fatalf("response %+v", response)
			}
			for _, id := range []string{a.ID, b.ID} {
				c, _ := db.TaskControl(ctx, id)
				if c.UserInterrupted == mixed {
					t.Fatalf("control %s %+v", id, c)
				}
			}
		})
	}
}
