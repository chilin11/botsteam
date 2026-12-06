package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestSidebarActivityUsesDurableWorkInBothScopes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "sidebar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	at := func(minute int) time.Time { return time.Date(2024, 1, 1, 0, minute, 0, 0, time.UTC) }
	const p = "proj_botsteam"
	historySQL(t, s, `UPDATE projects SET created_at=?,updated_at=?`, at(0), at(0))
	historySQL(t, s, `INSERT INTO projects(id,name,root_path,created_at,updated_at) VALUES('other','Other','/',?,?)`, at(0), at(0))
	for _, id := range []string{"b", "a"} {
		historySQL(t, s, `INSERT INTO conversations(id,project_id,created_at,updated_at) VALUES(?,?,?,?)`, id, p, at(0), at(0))
	}
	check := func(project, chat string) {
		t.Helper()
		ps, err := s.ListProjects(ctx)
		if err != nil || len(ps) < 2 || ps[0].ID != project {
			t.Fatalf("projects: want %q first, got %+v (%v)", project, ps, err)
		}
		cs, err := s.ListConversations(ctx, p, false)
		if err != nil || len(cs) < 2 || cs[0].ID != chat {
			t.Fatalf("chats: want %q first, got %+v (%v)", chat, cs, err)
		}
	}
	check("other", "a") // identical activity/creation: ID ascending, not insertion order
	for i, row := range [][4]string{{"root", p, "a", ""}, {"child", p, "a", "root"}, {"newer", p, "b", ""}, {"other-task", "other", "", ""}} {
		historySQL(t, s, `INSERT INTO tasks(id,project_id,conversation_id,parent_id,title,assigned_employee_id,mode,status,created_at,updated_at) VALUES(?,?,?,?,'test','bot_leader','direct','running',?,?)`, row[0], row[1], row[2], row[3], at(i+1), at(i+1))
	}
	check("other", "b")
	// Old work finishes after the other task was created (the SpeedPlay case).
	if err := s.FinalizeTask(ctx, "child", "", core.TaskCompleted, core.RunSettled, "done", "", nil); err != nil {
		t.Fatal(err)
	}
	check(p, "a")
	// Later settings, telemetry, unchanged task status, and repeated reads are not work.
	future := time.Now().UTC().Add(time.Hour)
	historySQL(t, s, `UPDATE projects SET updated_at=? WHERE id='other'`, future)
	historySQL(t, s, `UPDATE conversations SET updated_at=? WHERE id='b'`, future)
	historySQL(t, s, `INSERT INTO events(task_id,type,created_at) VALUES('other-task','context_usage',?)`, future)
	if err := s.UpdateTaskStatus(ctx, "newer", core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	check(p, "a")
	check(p, "a")
	// A real run and then a user steer advance the same clock; receipt updates do not.
	historySQL(t, s, `INSERT INTO runs(id,task_id,employee_id,model_id,thinking_level,status,input_prompt,started_at) VALUES('r','other-task','bot_leader','test','off','running','',?)`, future)
	check("other", "a")
	historySQL(t, s, `INSERT INTO steer_messages(id,task_id,message,status,created_at,updated_at) VALUES('m','newer','continue','queued',?,?)`, future.Add(time.Minute), future.Add(3*time.Minute))
	check(p, "b")
	historySQL(t, s, `UPDATE runs SET finished_at=? WHERE id='r'`, future.Add(2*time.Minute))
	check("other", "b")
	// New empty chats have real creation times; reused/renamed drafts do not gain another.
	historySQL(t, s, `INSERT INTO conversations(id,project_id,created_at,updated_at) VALUES('empty',?,?,?)`, p, future.Add(4*time.Minute), future.Add(4*time.Minute))
	check(p, "empty")
}
