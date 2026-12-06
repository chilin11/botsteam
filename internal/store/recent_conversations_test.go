package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestRecentConversationScopesAndActivity(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "recent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	const p, bot = "proj_botsteam", "bot_frontend"
	d, err := s.ResolveDirectorylessProject(ctx, bot)
	if err != nil {
		t.Fatal(err)
	}
	at := func(i int) time.Time { return time.Date(2025, 1, 1, 0, i, 0, 123456789, time.UTC) }
	conversation := func(id string) {
		historySQL(t, s, `INSERT INTO conversations(id,project_id,title,created_at,updated_at) VALUES(?,?,?,?,?)`, id, p, id, at(0), at(99))
	}
	task := func(id, project, conv, parent, channel, employee string, minute int) {
		historySQL(t, s, `INSERT INTO tasks(id,project_id,conversation_id,parent_id,title,channel,assigned_employee_id,mode,created_at,updated_at) VALUES(?,?,?,?,'work',?,?,'direct',?,?)`, id, project, conv, parent, channel, employee, at(0), at(minute))
	}
	for _, id := range []string{"b", "a", "loop", "archive", "empty", "only-child"} {
		conversation(id)
	}
	task("root-a", p, "a", "", "project", bot, 1)
	task("another-a", p, "a", "", "project", "bot_leader", 1)
	task("member", p, "a", "root-a", "project", "bot_reviewer", 2)
	task("root-b", p, "b", "", "project", bot, 2)
	task("archived-work", p, "archive", "", "project", bot, 80)
	historySQL(t, s, `UPDATE conversations SET archived=1 WHERE id='archive'`)
	task("scheduled", p, "loop", "", "project", bot, 81)
	historySQL(t, s, `INSERT INTO loop_jobs(id,project_id,conversation_id,config_json,status,next_run_at,created_at,updated_at,revision) VALUES('job',?,'loop','{}','completed',?,?,?,1)`, p, at(0), at(0), at(0))
	task("orphan", p, "only-child", "absent", "project", bot, 82)
	task("mismatched-project", d.ID, "b", "", "project", bot, 83)
	task("not-direct-root", p, "", "root-a", "direct", bot, 84)
	task("wrong-directoryless-owner", d.ID, "", "", "direct", "bot_leader", 85)
	task("dm1", d.ID, "", "", "direct", bot, 3)
	task("dm2", d.ID, "", "", "direct", bot, 4)
	task("same-bot-other-project", p, "", "", "direct", bot, 5)
	task("second-bot", p, "", "", "direct", "bot_leader", 6)

	// Same employee, two projects; two employees, one project. Project-mode
	// single-Bot turns and members remain a single conversation, not directs.
	type want struct {
		key    string
		minute int
	}
	a, b := want{p + "/a", 2}, want{p + "/b", 2}
	dm, other, leader := want{d.ID + "/" + bot, 4}, want{p + "/" + bot, 5}, want{p + "/bot_leader", 6}
	check := func(wants ...want) {
		t.Helper()
		rows, err := s.RecentConversations(ctx)
		if err != nil || len(rows) != len(wants) {
			t.Fatalf("rows = %+v, %v; want %+v", rows, err, wants)
		}
		for i, r := range rows {
			key := r.ProjectID + "/" + r.ConversationID + r.EmployeeID
			if key != wants[i].key || !r.ActivityAt.Equal(at(wants[i].minute)) || r.Title == "" || r.ProjectName == "" || (r.Channel == "project") != (r.ConversationID != "" && r.EmployeeID == "") {
				t.Fatalf("row %d = %+v; want %+v", i, r, wants[i])
			}
		}
	}
	check(leader, other, dm, a, b)
	historySQL(t, s, `INSERT INTO runs(id,task_id,employee_id,model_id,thinking_level,status,input_prompt,started_at,finished_at) VALUES('run','member',?,'model','off','settled','',?,?)`, bot, at(3), at(7))
	a.minute = 7
	check(a, leader, other, dm, b)
	historySQL(t, s, `INSERT INTO steer_messages(id,task_id,message,status,created_at,updated_at) VALUES('steer','dm1','go','queued',?,?)`, at(8), at(77))
	dm.minute = 8
	check(dm, a, leader, other, b)

	// Opening an older chat and fetching it again must not change recency.
	if _, err := s.GetConversation(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListConversationTasks(ctx, p, "b"); err != nil {
		t.Fatal(err)
	}
	check(dm, a, leader, other, b)
	for i := 0; i < 52; i++ {
		id := fmt.Sprintf("extra-%02d", i)
		conversation(id)
		task(id, p, id, "", "project", bot, 9)
	}
	rows, err := s.RecentConversations(ctx)
	if err != nil || len(rows) != 50 || rows[0].ConversationID != "extra-00" || rows[49].ConversationID != "extra-49" {
		t.Fatalf("global top 50 / stable ties: %+v, %v", rows, err)
	}
}
