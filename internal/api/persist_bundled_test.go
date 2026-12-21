package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestBundledPersistTeam(t *testing.T) {
	f := newScheduledFixture(t, func(body scheduledModelRequest, n int) scheduledReply {
		system, user, _ := body.text()
		if !strings.Contains(system, "=== Team coordination ===") {
			if strings.Contains(user, "[BotsTeam Persistent mode") {
				t.Error("child inherited the coordinator's checkpoint")
			}
			return scheduledReply{Text: "checked child scope"}
		}
		if n == 1 {
			return scheduledReply{Tool: "delegate_task", Args: map[string]any{"assigned_employee_id": "bot_frontend", "title": "Child marker", "description": "fixture child", "assessment": map[string]any{"work_class": "routine", "selection_reason": "fixture"}}}
		}
		if strings.Contains(user, "checkpoint 2/12") {
			raw, _ := json.Marshal(body)
			if !strings.Contains(string(raw), "verify original goal") || !strings.Contains(string(raw), "one more check") {
				t.Error("continued without the original goal or checkpoint history")
			}
			return scheduledReply{Text: "verified both checks\n<!-- PERSIST: COMPLETE -->"}
		}
		if strings.Contains(user, "Delegated work has settled") && strings.Contains(user, "checkpoint 1/12") {
			return scheduledReply{Text: "one more check\n<!-- PERSIST: CONTINUE -->"}
		}
		return scheduledReply{Text: "delegating"}
	})
	r := httptest.NewRequest("POST", "http://localhost/api/tasks", strings.NewReader(`{"project_id":"proj_botsteam","mode":"leader","title":"verify original goal","description":"verify original goal","persist":true}`))
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("Authorization", "Bearer "+f.server.LoginToken())
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	var task core.Task
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &task) != nil || !task.Persist {
		t.Fatalf("submit: %d %s", w.Code, w.Body.String())
	}
	for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		root, err := f.db.GetTask(f.ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !store.Terminal(root.Status) {
			continue
		}
		if root.Status != core.TaskCompleted || root.ResultSummary != "verified both checks" {
			t.Fatalf("team outcome: %+v", root)
		}
		children, err := f.db.ListSubtasks(f.ctx, task.ID)
		if err != nil || len(children) != 1 || children[0].Persist || children[0].Status != core.TaskCompleted {
			t.Fatalf("unexpected children: %+v %v", children, err)
		}
		return
	}
	t.Fatal("team did not settle")
}
