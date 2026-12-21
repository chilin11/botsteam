package api_test

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"encoding/json"
	"fmt"
	"testing"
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
