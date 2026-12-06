package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

const recentPath = "/api/conversations/recent"

func TestRecentConversationWireContract(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	get := func(path string) string {
		t.Helper()
		w := serve(srv, request("GET", path, nil))
		if w.Code != 200 {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	if body := get(recentPath); body != "[]" {
		t.Fatalf("empty: %s", body)
	}
	ctx := context.Background()
	const p, bot = "proj_botsteam", "bot_frontend"
	thread := &core.Task{ID: "first", ProjectID: p, Title: "project request", AssignedEmployeeID: bot, Mode: core.ModeDirect}
	if err := db.CreateTask(ctx, thread); err != nil {
		t.Fatal(err)
	}
	direct, err := db.ResolveDirectorylessProject(ctx, bot)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateTask(ctx, &core.Task{ID: "second", ProjectID: direct.ID, Title: "private prompt", AssignedEmployeeID: bot, Mode: core.ModeDirect, Channel: core.ChannelDirect}); err != nil {
		t.Fatal(err)
	}
	before := get(recentPath)
	var rows []map[string]string
	if err := json.Unmarshal([]byte(before), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("wrong array: %s, %v", before, err)
	}
	d, c := rows[0], rows[1]
	if len(d) != 7 || d["project_id"] != direct.ID || d["project_name"] != direct.Name || d["channel"] != "direct" || d["employee_id"] != bot || d["conversation_id"] != "" || d["title"] != direct.Name {
		t.Fatalf("wrong direct: %v", d)
	}
	if len(c) != 6 || c["project_id"] != p || c["project_name"] == "" || c["channel"] != "project" || c["conversation_id"] != thread.ConversationID || c["title"] != thread.Title {
		t.Fatalf("wrong project: %v", c)
	}
	for _, r := range rows {
		if _, err := time.Parse(time.RFC3339Nano, r["activity_at"]); err != nil {
			t.Fatal(err)
		}
	}
	get("/api/conversations/" + thread.ConversationID + "?project_id=" + p)
	if after := get(recentPath); after != before {
		t.Fatalf("read-only open changed reply: %s -> %s", before, after)
	}
}

func TestRecentConversationRemoteAccess(t *testing.T) {
	srv, m, _ := remoteFixture(t)
	view := enableRemote(t, m)
	if w := serve(srv, remoteRequest("GET", recentPath, "")); w.Code != 401 {
		t.Fatalf("unpaired read: %d", w.Code)
	}
	cookie, _ := loginRemote(t, srv, view.Token)
	r := remoteRequest("GET", recentPath, "")
	r.AddCookie(cookie)
	if w := serve(srv, r); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("remote session: %d %s", w.Code, w.Body.String())
	}
}
