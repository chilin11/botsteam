package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestPlanFirstControlPlane(t *testing.T) {
	ctx := t.Context()
	task := &core.Task{ID: "plan_root", ProjectID: "proj_botsteam", Title: "proposal", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, PlanFirst: true}
	s, _, _ := newNotificationFixture(t, func(db *store.Store) {
		notificationMust(t, db.CreateTask(ctx, task))
		notificationMust(t, db.CreateRun(ctx, &core.Run{ID: "propose", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}))
		notificationMust(t, db.Propose(ctx, task.ID, "propose", "p", `{"plan_id":"p"}`, `{"summary":"sensitive path","tasks":[{"key":"page"}]}`, `{}`, 1))
		notificationMust(t, db.FinishRun(ctx, "propose", core.RunAborted, 130, "yield"))
		notificationMust(t, db.AwaitPlan(ctx, task.ID, "propose", 1))
	})
	path := "/api/tasks/" + task.ID + "/plan"
	w := notifyLocal(s, "GET", path, "")
	var d store.Draft
	notificationMust(t, json.Unmarshal(w.Body.Bytes(), &d))
	if d.State != "awaiting_confirmation" || !strings.Contains(w.Body.String(), `"allowed_actions":["approve","revise","cancel"]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	inbox := notifyGet(t, s, "")
	if len(inbox.Pending) != 1 || inbox.Pending[0].ID != "q:"+d.ID || inbox.Pending[0].Kind != "question_pending" || inbox.Pending[0].ConversationID != task.ConversationID {
		t.Fatal(inbox)
	}
	for _, q := range []string{"/api/tasks/" + d.Root, "/api/tasks?project_id=" + task.ProjectID + "&conversation_id=" + task.ConversationID} {
		w = notifyLocal(s, "GET", q, "")
		if !strings.Contains(w.Body.String(), `"plan_state":"awaiting_confirmation"`) || !strings.Contains(w.Body.String(), `"phase":"awaiting_confirmation"`) {
			t.Fatal(w.Body.String())
		}
	}
	path += "/decision"
	x := store.PlanDecision{ID: d.ID, Revision: 1, Digest: d.Digest, RequestID: strings.Repeat("d", 32), Action: "cancel"}
	raw, _ := json.Marshal(x)
	if w = notifyLocal(s, "POST", path, string(raw)); w.Code != 403 {
		t.Fatal(w.Code)
	}
	send := func(body string, code int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "http://localhost:8099"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Authorization", "Bearer "+s.LoginToken())
		r.Header.Set("X-Botsteam-CSRF", s.security.csrf)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, bad := range []string{string(raw) + "{}", strings.Replace(string(raw), "{", `{"action":"approve",`, 1), strings.Replace(string(raw), "{", `{"tasks":[],`, 1)} {
		send(bad, 400)
	}
	first := send(string(raw), 200)
	if send(string(raw), 200) != first || notifyLocal(s, "GET", path+"/"+x.RequestID, "").Body.String() != first || len(notifyGet(t, s, "").Pending) != 0 {
		t.Fatal("receipt or notification")
	}
}
func TestPlanFirstClosedToolSet(t *testing.T) {
	for _, tool := range []string{"workflow_run", "delegate_task", "loop_create", "GenerateImages", "write", "edit", "bash", "plugin_call", "mcp__new", "Browser", "memory_save", "skill_save", "code_query", "codemode", "future_tool"} {
		for _, path := range []string{"file", "ssh-tool", "authorize", "tool", "validate-tool-arguments", "browser", "command-job"} {
			req := httptest.NewRequest("POST", "/api/runtime/"+path, strings.NewReader(`{"name":"`+tool+`","tool":"`+tool+`"}`))
			if allowPlanningRequest(httptest.NewRecorder(), req) {
				t.Fatal(tool, path)
			}
		}
	}
}
