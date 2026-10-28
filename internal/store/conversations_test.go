package store_test

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func open(t *testing.T, path string) *store.Store {
	t.Helper()
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// An older binary wrote tasks without conversation_id. Reopening groups that history
// into one default conversation without touching existing columns or user_version.
func TestLegacyTasksBackfillIntoOneConversation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	s := open(t, path)
	s.Close()
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	insert := `INSERT INTO tasks(id,project_id,parent_id,title,description,assigned_employee_id,mode,status,result_summary,result_commit_sha,created_at,updated_at,channel) VALUES(?,?,?,?,?,?,?,?,?,'',?,?,?)`
	for i, row := range [][]any{
		{"r1", "proj_botsteam", "", "做一个登录功能", "做一个登录功能：后端+前端", "bot_leader", "leader", "completed", "done", base, base.Add(time.Hour), "project"},
		{"c1", "proj_botsteam", "r1", "页面", "", "bot_frontend", "direct", "completed", "ok", base.Add(time.Minute), base.Add(time.Minute), "project"},
		{"r2", "proj_botsteam", "", "加记住我", "加记住我", "bot_leader", "leader", "completed", "done2", base.Add(2 * time.Hour), base.Add(3 * time.Hour), "project"},
		{"d1", "proj_botsteam", "", "单聊", "单聊", "bot_frontend", "direct", "completed", "", base, base, "direct"},
	} {
		if _, err = raw.Exec(insert, row...); err != nil {
			t.Fatal(i, err)
		}
	}
	before := map[string]string{}
	rows, _ := raw.Query(`SELECT id,title||status||result_summary||created_at||updated_at FROM tasks`)
	for rows.Next() {
		var id, v string
		rows.Scan(&id, &v)
		before[id] = v
	}
	rows.Close()
	raw.Close()

	s = open(t, path)
	defer s.Close()
	list, err := s.ListConversations(ctx, "proj_botsteam", false)
	if err != nil || len(list) != 1 {
		t.Fatalf("want one default conversation, got %+v %v", list, err)
	}
	conv := list[0]
	if conv.Title != "做一个登录功能" || conv.TitleSource != core.TitleSourceDefault || conv.TurnCount != 2 || !conv.CreatedAt.Equal(base) || !conv.UpdatedAt.Equal(base.Add(3*time.Hour)) {
		t.Fatalf("default conversation wrong: %+v", conv)
	}
	for id, want := range map[string]string{"r1": conv.ID, "c1": conv.ID, "r2": conv.ID, "d1": ""} {
		task, _ := s.GetTask(ctx, id)
		if task.ConversationID != want {
			t.Fatalf("%s conversation=%q want %q", id, task.ConversationID, want)
		}
	}
	raw, _ = sql.Open("sqlite3", path)
	defer raw.Close()
	rows, _ = raw.Query(`SELECT id,title||status||result_summary||created_at||updated_at FROM tasks`)
	for rows.Next() {
		var id, v string
		rows.Scan(&id, &v)
		if before[id] != v {
			t.Fatalf("backfill rewrote existing columns of %s", id)
		}
	}
	rows.Close()
	var version int
	raw.QueryRow(`PRAGMA user_version`).Scan(&version)
	if version != 2 {
		t.Fatalf("schema version bumped to %d; an older binary could no longer open the database", version)
	}
}

func TestConversationBindingTitlesInheritanceAndArchive(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "c.db"))
	defer s.Close()
	a, err := s.CreateConversation(ctx, "proj_botsteam", "")
	if err != nil {
		t.Fatal(err)
	}
	again, _ := s.CreateConversation(ctx, "proj_botsteam", "")
	if again.ID != a.ID {
		t.Fatal("an empty conversation should be reused, not duplicated")
	}
	root := &core.Task{ID: "root-a", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "  实现   支付接口  ", ConversationID: a.ID}
	if err = s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetConversation(ctx, a.ID); got.Title != "实现 支付接口" || got.TurnCount != 1 || got.ActiveCount != 1 {
		t.Fatalf("first message did not title the conversation: %+v", got)
	}
	child := &core.Task{ID: "child-a", ProjectID: "proj_botsteam", ParentID: root.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "页面", ConversationID: "spoofed"}
	if err = s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(ctx, child.ID); got.ConversationID != a.ID {
		t.Fatal("member must inherit the Leader's conversation", got.ConversationID)
	}
	title := "支付 v2"
	if _, err = s.UpdateConversation(ctx, a.ID, "proj_botsteam", &title, nil); err != nil {
		t.Fatal(err)
	}
	next := &core.Task{ID: "root-a2", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "另一个请求", ConversationID: a.ID}
	if err = s.CreateTask(ctx, next); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetConversation(ctx, a.ID); got.Title != "支付 v2" || got.TitleSource != core.TitleSourceManual {
		t.Fatal("a manual title was overwritten", got.Title)
	}
	yes := true
	if _, err = s.UpdateConversation(ctx, a.ID, "proj_botsteam", nil, &yes); err == nil {
		t.Fatal("archived a conversation with live work")
	}
	b, _ := s.CreateConversation(ctx, "proj_botsteam", "")
	if _, err = s.UpdateConversation(ctx, b.ID, "proj_botsteam", nil, &yes); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateTask(ctx, &core.Task{ID: "to-archived", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "x", ConversationID: b.ID}); err == nil {
		t.Fatal("sent into an archived conversation")
	}
	if err = s.CreateTask(ctx, &core.Task{ID: "foreign", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "x", ConversationID: "conv_missing"}); err == nil {
		t.Fatal("bound to an unknown conversation")
	}
	direct := &core.Task{ID: "dm", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "单聊", ConversationID: a.ID}
	if err = s.CreateTask(ctx, direct); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(ctx, "dm"); got.ConversationID != "" {
		t.Fatal("direct chats are per Bot, not project conversations")
	}
	if active, _ := s.ListConversations(ctx, "proj_botsteam", false); len(active) != 1 || active[0].ID != a.ID {
		t.Fatalf("archived conversation still listed: %+v", active)
	}
	if archived, _ := s.ListConversations(ctx, "proj_botsteam", true); len(archived) != 1 || archived[0].ID != b.ID {
		t.Fatalf("archived list wrong: %+v", archived)
	}
}

func TestHistoryPrefersCurrentConversationAtEqualRelevance(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "h.db"))
	defer s.Close()
	a, _ := s.CreateConversation(ctx, "proj_botsteam", "A")
	b, _ := s.CreateConversation(ctx, "proj_botsteam", "B")
	mk := func(id, conv string) {
		if err := s.CreateTask(ctx, &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "支付回调", ConversationID: conv}); err != nil {
			t.Fatal(err)
		}
		if err := s.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, "支付回调已实现", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	mk("in-a", a.ID)
	time.Sleep(5 * time.Millisecond)
	mk("in-b", b.ID) // newer, but in another conversation
	current := &core.Task{ID: "current", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "继续", ConversationID: a.ID}
	if err := s.CreateTask(ctx, current); err != nil {
		t.Fatal(err)
	}
	got, err := s.SearchTaskHistory(ctx, "proj_botsteam", current.ID, "支付回调")
	if err != nil || len(got) != 2 || got[0].TaskID != "in-a" {
		t.Fatalf("same-conversation result should rank first at equal relevance: %+v %v", got, err)
	}
}
