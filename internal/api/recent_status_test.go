package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestRecentStatus(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := t.Context()
	id := "recent-turn"
	task := &core.Task{ID: id, ProjectID: "proj_botsteam", Title: id, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		w := serve(srv, request("GET", recentPath+"?include_status=1", nil))
		var rows []store.RecentStatus
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].TaskID != id || rows[0].Status != want {
			t.Fatal(want, w.Code, w.Body.String())
		}
	}
	check("running")
	if err := db.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, "done", "", &core.HandoffContract{SourceEmployeeID: task.AssignedEmployeeID, ChangedFiles: []string{"source.go"}}); err != nil {
		t.Fatal(err)
	}
	check("idle")
	id = "failed-turn"
	failed := &core.Task{ID: id, ProjectID: task.ProjectID, ConversationID: task.ConversationID, Title: id, Mode: core.ModeDirect, AssignedEmployeeID: task.AssignedEmployeeID}
	if err := db.CreateTask(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateTaskStatus(ctx, id, core.TaskFailed); err != nil {
		t.Fatal(err)
	}
	check("failed")
}

func TestRecentStatusSidebarBeyondFifty(t *testing.T) {
	s, db, request := setupTestServer(t)
	defer db.Close()
	ctx := t.Context()
	const project = "proj_botsteam"
	for i := 0; i < 54; i++ {
		id := fmt.Sprintf("sidebar-%02d", i)
		c, err := db.CreateConversation(ctx, project, id)
		if err != nil {
			t.Fatal(err)
		}
		task := &core.Task{ID: id, ProjectID: project, ConversationID: c.ID, Title: id, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
		if err = db.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		if err = db.UpdateTaskStatus(ctx, id, core.TaskFailed); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			archived := true
			if _, err = db.UpdateConversation(ctx, c.ID, project, nil, &archived); err != nil {
				t.Fatal(err)
			}
		}
	}
	get := func(q string) []store.RecentStatus {
		t.Helper()
		w := serve(s, request("GET", recentPath+"?include_status=1"+q, nil))
		var rows []store.RecentStatus
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return rows
	}
	first := get("")
	rows := get("&sidebar_project_id=" + project)
	if len(first) != 50 || len(rows) != 53 || len(get("&sidebar_project_id=other")) != 50 || len(get("&actionable=1&sidebar_project_id="+project)) != 0 {
		t.Fatal(len(first), len(rows))
	}
	for i, row := range rows {
		if row.TaskID != fmt.Sprintf("sidebar-%02d", 53-i) || row.Status != "failed" || (i < 50 && first[i].TaskID != row.TaskID) {
			t.Fatal(i, row)
		}
	}
}

func TestRecentRunningGlobal(t *testing.T) {
	ctx := t.Context()
	const project = "proj_botsteam"
	s, db, request := setupTestServer(t)
	defer db.Close()
	s.ConfigureServices(api.Services{Permissions: permissions.New(10*time.Second, nil)})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	plan := &core.Task{ID: "plan", ProjectID: project, Title: "plan", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, PlanFirst: true}
	must(db.CreateTask(ctx, plan))
	must(db.CreateRun(ctx, &core.Run{ID: "propose", TaskID: plan.ID, EmployeeID: plan.AssignedEmployeeID, Status: core.RunRunning}))
	must(db.Propose(ctx, plan.ID, "propose", "p", `{"plan_id":"p"}`, `{"tasks":[{"key":"page"}]}`, `{}`, 1))
	must(db.FinishRun(ctx, "propose", core.RunAborted, 130, "yield"))
	must(db.AwaitPlan(ctx, plan.ID, "propose", 1))
	get := func(q string) []store.RecentStatus {
		t.Helper()
		w := serve(s, request("GET", recentPath+"?include_status=1"+q, nil))
		var rows []store.RecentStatus
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || rows == nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return rows
	}
	if rows := get("&running=1"); len(rows) != 0 {
		t.Fatal(rows)
	}
	for i := 0; i < 52; i++ {
		id := fmt.Sprintf("live-%02d", i)
		c, err := db.CreateConversation(ctx, project, id)
		must(err)
		must(db.CreateTask(ctx, &core.Task{ID: id, ProjectID: project, ConversationID: c.ID, Title: id, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}))
	}
	rows := get("&running=1&sidebar_project_id=other")
	if len(rows) != 52 || len(get("")) != 50 || len(get("&actionable=1")) != 1 {
		t.Fatal(len(rows))
	}
	for i, r := range rows {
		if r.Status != "running" || r.TaskID != fmt.Sprintf("live-%02d", 51-i) {
			t.Fatal(i, r)
		}
	}
}
