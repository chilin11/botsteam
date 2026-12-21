package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestTaskPageHTTP(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	ctx := t.Context()
	const project = "proj_botsteam"
	add := func(id, parent, conv, channel string) *core.Task {
		task := &core.Task{ID: id, ParentID: parent, ProjectID: project, ConversationID: conv, Title: id, Description: strings.Repeat("text", 256), AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: channel}
		notificationMust(t, db.CreateTask(ctx, task))
		return task
	}
	root := add("root-000", "", "", core.ChannelProject)
	add("child", root.ID, "", core.ChannelProject)
	add("grandchild", "child", "", core.ChannelProject)
	for i := 1; i < 150; i++ {
		add(fmt.Sprintf("root-%03d", i), "", root.ConversationID, core.ChannelProject)
	}
	add("private", "", "", core.ChannelDirect)
	get := func(query string, code int) []byte {
		t.Helper()
		w := notifyLocal(s, "GET", "/api/tasks?"+query, "")
		if w.Code != code {
			t.Fatalf("%s: %d want %d: %.300s", query, w.Code, code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	q := "conversation_id=" + root.ConversationID
	var legacy []core.Task
	notificationMust(t, json.Unmarshal(get("conversation_id=", 200), &legacy))
	if len(legacy) != 153 {
		t.Fatal(len(legacy))
	}
	start := time.Now()
	full := get(q, 200)
	fullTime := time.Since(start)
	notificationMust(t, json.Unmarshal(full, &legacy))
	if len(legacy) != 152 {
		t.Fatal(len(legacy))
	}
	start = time.Now()
	tail := get(q+"&tail_roots=20", 200)
	tailTime := time.Since(start)
	t.Logf("150 roots: full %d bytes (%v); tail 20 %d bytes (%v)", len(full), fullTime, len(tail), tailTime)
	var page store.ConversationTaskPage
	notificationMust(t, json.Unmarshal(tail, &page))
	if len(page.Tasks) != 20 || page.Page.FirstOrdinal != 131 || page.Page.FirstRootID != "root-130" || page.Page.LastRootID != "root-149" || page.Page.RootCount != 20 || !page.Page.HasBefore || page.Page.HasAfter || page.Scope.TotalRoots != 150 || len(page.Scope.ActiveTaskIDs) != 152 || page.Scope.CleanupTaskIDs == nil {
		t.Fatal(page.Page, page.Scope)
	}
	notificationMust(t, json.Unmarshal(get(q+"&tail_roots=1&around_task_id=grandchild", 200), &page))
	if page.Page.AnchorRootID != root.ID || len(page.Tasks) != 3 || page.Page.FirstOrdinal != 1 || page.Tasks[2].Control == nil {
		t.Fatal(page.Page)
	}
	notificationMust(t, json.Unmarshal(get("conversation_id=&direct_employee_id=bot_frontend&tail_roots=100", 200), &page))
	if len(page.Tasks) != 1 || page.Tasks[0].ID != "private" {
		t.Fatal(page.Page)
	}
	notificationMust(t, json.Unmarshal(get("conversation_id=&tail_roots=20", 200), &page))
	if page.Tasks == nil || len(page.Tasks) != 0 || page.Page.FirstOrdinal != 0 || page.Scope.TotalRoots != 0 {
		t.Fatal(page.Page)
	}
	for _, query := range []string{"tail_roots=2", q + "&tail_roots=%zz", q + "&tail_roots=0", q + "&tail_roots=101", q + "&tail_roots=1.5", q + "&tail_roots=1&tail_roots=2", q + "&before_root_id=a", q + "&tail_roots=1&after_root_id=", q + "&tail_roots=1&after_root_id=a&around_task_id=b", q + "&tail_roots=1&direct_employee_id=bot_leader", q + "&tail_roots=1&conversation_id=", "tail_roots=2&conversation_id=&direct_employee_id="} {
		get(query, 400)
	}
	for _, suffix := range []string{"before_root_id=child", "after_root_id=grandchild", "around_task_id=private", "around_task_id=missing", "project_id=elsewhere&around_task_id=child"} {
		get(q+"&tail_roots=1&"+suffix, 404)
	}
	for _, extra := range []string{"", "&include_activity=1"} {
		w := notifyLocal(s, "GET", "/api/conversations?project_id="+project+extra, "")
		var rows []map[string]any
		notificationMust(t, json.Unmarshal(w.Body.Bytes(), &rows))
		if w.Code != 200 || len(rows) != 1 {
			t.Fatal(w.Code, rows)
		}
		if extra == "" {
			if rows[0]["running_count"] != nil || rows[0]["cleanup_count"] != nil {
				t.Fatal(rows)
			}
		} else if rows[0]["running_count"] != float64(152) || rows[0]["cleanup_count"] != float64(0) {
			t.Fatal(rows)
		}
	}
}

func TestTaskPageHTTPTooLarge(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	parent, conv := "", ""
	for i := 0; i < 6; i++ {
		task := &core.Task{ID: fmt.Sprintf("huge-%d", i), ProjectID: "proj_botsteam", Title: "large", ParentID: parent, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Description: strings.Repeat("<", 256<<10)}
		notificationMust(t, db.CreateTask(t.Context(), task))
		if i == 0 {
			parent = task.ID
			conv = task.ConversationID
		}
	}
	w := notifyLocal(s, "GET", "/api/tasks?conversation_id="+conv+"&tail_roots=1", "")
	var body map[string]string
	if w.Code != 422 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "turn_too_large" || body["error"] == "" {
		t.Fatal(w.Code, w.Body.Len())
	}
}

func TestActionableOutsideRecentLimit(t *testing.T) {
	ctx := t.Context()
	const project = "proj_botsteam"
	plan := &core.Task{ID: "old-plan", ProjectID: project, Title: "plan", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, PlanFirst: true}
	s, db, _ := newNotificationFixture(t, func(db *store.Store) {
		notificationMust(t, db.CreateTask(ctx, plan))
		notificationMust(t, db.CreateRun(ctx, &core.Run{ID: "propose", TaskID: plan.ID, EmployeeID: plan.AssignedEmployeeID, Status: core.RunRunning}))
		notificationMust(t, db.Propose(ctx, plan.ID, "propose", "p", `{"plan_id":"p"}`, `{"tasks":[{"key":"page"}]}`, `{}`, 1))
		notificationMust(t, db.FinishRun(ctx, "propose", core.RunAborted, 130, "yield"))
		notificationMust(t, db.AwaitPlan(ctx, plan.ID, "propose", 1))
	})
	for i := 1; i < 60; i++ {
		id := fmt.Sprintf("recent-%02d", i)
		c, err := db.CreateConversation(ctx, project, id)
		notificationMust(t, err)
		task := &core.Task{ID: id, ProjectID: project, ConversationID: c.ID, Title: id, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}
		notificationMust(t, db.CreateTask(ctx, task))
		if i == 1 || i == 58 {
			notificationMust(t, db.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, "ok", "", &core.HandoffContract{SourceEmployeeID: task.AssignedEmployeeID, ChangedFiles: []string{"app.go"}}))
		} else {
			notificationMust(t, db.UpdateTaskStatus(ctx, id, core.TaskFailed))
		}
	}
	w := notifyLocal(s, "GET", "/api/tasks?conversation_id="+plan.ConversationID+"&tail_roots=1", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"phase":"awaiting_confirmation"`) || !strings.Contains(w.Body.String(), `"plan_state":"awaiting_confirmation"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	get := func(suffix string) []store.RecentStatus {
		w := notifyLocal(s, "GET", "/api/conversations/recent?include_status=1"+suffix, "")
		var rows []store.RecentStatus
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return rows
	}
	if rows := get(""); len(rows) != 50 || rows[49].TaskID != "recent-10" {
		t.Fatal(rows)
	}
	rows := get("&actionable=1")
	if len(rows) != 1 || rows[0].TaskID != plan.ID || rows[0].Status != "needs_attention" || rows[0].AttentionType != "question" || rows[0].NotificationID == "" {
		t.Fatal(rows)
	}
}
