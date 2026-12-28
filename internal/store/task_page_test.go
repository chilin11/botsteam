package store

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"botsteam/internal/core"
)

func TestTaskPageKeysetsAndScope(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := t.Context()
	const project = "proj_botsteam"
	scope := TaskPageScope{ProjectID: project, ConversationID: "thread"}
	add := func(id, parent, conv, channel, bot string) {
		historySQL(t, s, `INSERT INTO tasks(id,project_id,conversation_id,parent_id,title,channel,assigned_employee_id,mode,created_at,updated_at,status) VALUES(?,?,?,?, 'work',?,?,'direct',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'completed')`, id, project, conv, parent, channel, bot)
	}
	for _, id := range []string{"c", "b", "d", "a", "e"} {
		add(id, "", "thread", "project", "bot_frontend")
	}
	add("f", "c", "thread", "project", "bot_reviewer")
	add("g", "f", "thread", "project", "bot_frontend")
	add("other", "g", "other", "project", "bot_frontend")
	add("cross", "other", "thread", "project", "bot_frontend")
	add("cycle", "cycle", "thread", "project", "bot_frontend")
	add("old", "", "", "project", "bot_frontend")
	add("dm", "", "", "direct", "bot_frontend")
	add("dm2", "", "", "direct", "bot_reviewer")
	historySQL(t, s, `UPDATE tasks SET created_at='2026-01-01 12:00:00',status=CASE WHEN id='a' THEN 'running' ELSE status END,mode=CASE WHEN id='a' THEN 'leader' ELSE mode END`)
	for _, tc := range []struct {
		opt           TaskPageOptions
		want          string
		ordinal       int
		before, after bool
	}{
		{TaskPageOptions{TailRoots: 2}, "de", 4, true, false},
		{TaskPageOptions{TailRoots: 2, BeforeRootID: "d"}, "bcfg", 2, true, true},
		{TaskPageOptions{TailRoots: 2, AfterRootID: "b"}, "cdfg", 3, true, true},
		{TaskPageOptions{TailRoots: 3, AroundTaskID: "g"}, "bcdfg", 2, true, true},
		{TaskPageOptions{TailRoots: 3, AroundTaskID: "e"}, "cdefg", 3, true, false},
		{TaskPageOptions{TailRoots: 3, AroundTaskID: "a"}, "abcfg", 1, false, true},
		{TaskPageOptions{TailRoots: 1, BeforeRootID: "a"}, "", 0, false, true},
		{TaskPageOptions{TailRoots: 1, AfterRootID: "e"}, "", 0, true, false},
	} {
		page, err := s.ListConversationTaskPage(ctx, scope, tc.opt)
		if err != nil {
			t.Fatal(tc, err)
		}
		got := ""
		for _, task := range page.Tasks {
			got += task.ID
		}
		p := page.Page
		if got != tc.want || p.FirstOrdinal != tc.ordinal || p.HasBefore != tc.before || p.HasAfter != tc.after || tc.opt.AroundTaskID == "g" && p.AnchorRootID != "c" || page.Scope.LatestRootID != "e" || page.Scope.TotalRoots != 5 || !page.Scope.HasTeamHistory || !reflect.DeepEqual(page.Scope.ActiveTaskIDs, []string{"a"}) {
			t.Fatal(tc, got, p, page.Scope)
		}
	}
	for _, id := range []string{"cross", "other", "cycle", "dm", "old", "missing"} {
		if _, err := s.ListConversationTaskPage(ctx, scope, TaskPageOptions{TailRoots: 2, AroundTaskID: id}); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(id, err)
		}
	}
	for employee, id := range map[string]string{"": "old", "bot_frontend": "dm", "bot_reviewer": "dm2"} {
		page, err := s.ListConversationTaskPage(ctx, TaskPageScope{ProjectID: project, DirectEmployeeID: employee}, TaskPageOptions{TailRoots: 2})
		if err != nil || len(page.Tasks) != 1 || page.Tasks[0].ID != id {
			t.Fatal(page, err)
		}
	}
}

func TestTaskPageBudget(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := t.Context()
	scope := TaskPageScope{ProjectID: "proj_botsteam"}
	historySQL(t, s, `WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i<2000)
 INSERT INTO tasks(id,project_id,title,assigned_employee_id,mode,parent_id,created_at,updated_at) SELECT printf('r%04d',i),'proj_botsteam','test','bot_frontend','direct',CASE WHEN i=0 OR i=2000 THEN '' ELSE 'r0000' END,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM n`)
	page, err := s.ListConversationTaskPage(ctx, scope, TaskPageOptions{TailRoots: 2})
	if err != nil || len(page.Tasks) != 1 || page.Page.FirstOrdinal != 2 || !page.Page.HasBefore {
		t.Fatal(err, page)
	}
	page, err = s.ListConversationTaskPage(ctx, scope, TaskPageOptions{TailRoots: 1, BeforeRootID: "r2000"})
	if err != nil || len(page.Tasks) != 2000 {
		t.Fatal(err)
	}
	historySQL(t, s, `UPDATE tasks SET parent_id='r0000' WHERE id='r2000'`)
	if _, err = s.ListConversationTaskPage(ctx, scope, TaskPageOptions{TailRoots: 2}); !errors.Is(err, ErrTurnTooLarge) {
		t.Fatal(err)
	}
	historySQL(t, s, `DELETE FROM tasks WHERE id NOT IN ('r0000','r2000')`)
	historySQL(t, s, `UPDATE tasks SET parent_id='',description=?`, strings.Repeat("<", 750000))
	page, err = s.ListConversationTaskPage(ctx, scope, TaskPageOptions{TailRoots: 2})
	if err != nil || len(page.Tasks) != 1 || page.Page.FirstOrdinal != 2 || page.Page.RootCount != 1 {
		t.Fatal(err)
	}
	historySQL(t, s, `UPDATE tasks SET parent_id='r0000' WHERE id='r2000'`)
	if _, err = s.ListConversationTaskPage(ctx, scope, TaskPageOptions{TailRoots: 2}); !errors.Is(err, ErrTurnTooLarge) {
		t.Fatal(err)
	}
}

func TestTaskPageLoopAndCleanup(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := t.Context()
	a, err := s.CreateAttachment(ctx, core.AttachmentScope{ProjectID: "proj_botsteam", Channel: core.ChannelProject}, "note.txt", []byte("test"))
	if err != nil {
		t.Fatal(err)
	}
	root := attachmentTask(a.ID)
	root.Loop = &core.LoopConfig{Criteria: "pass", MaxRounds: 3}
	if err := s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	child := attachmentTask()
	child.ParentID = root.ID
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InterruptControl(ctx, child.ID, "", "stop"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, &core.Run{ID: "cleanup-run", TaskID: child.ID, EmployeeID: child.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
		t.Fatal(err)
	}
	historySQL(t, s, `INSERT INTO remote_executions(run_id,task_id,project_id,authority_id,epoch,state,workspace_json,updated_at) VALUES('cleanup-run',?,?,'a','e','unknown','{}',CURRENT_TIMESTAMP)`, child.ID, root.ProjectID)
	page, err := s.ListConversationTaskPage(ctx, TaskPageScope{ProjectID: root.ProjectID, ConversationID: root.ConversationID}, TaskPageOptions{TailRoots: 1})
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.ListConversationTasks(ctx, root.ProjectID, root.ConversationID)
	if err != nil || len(page.Tasks[0].Attachments) != 1 || !reflect.DeepEqual(page.Tasks, all) || !page.Scope.HasTeamHistory || len(page.Scope.CleanupTaskIDs) != 2 {
		t.Fatal(page, err)
	}
	activity, err := s.ListConversationsWithActivity(ctx, root.ProjectID, false)
	if err != nil || len(activity) != 1 || activity[0].CleanupCount != 2 || activity[0].RunningCount != 0 || activity[0].ActiveCount != 2 {
		t.Fatal(activity, err)
	}
}

func TestTaskPageLegacyIndex(t *testing.T) {
	s, path := attachmentStore(t)
	historySQL(t, s, `DROP INDEX ix_tasks_activity; DROP INDEX ix_tasks_direct_activity; DROP INDEX ix_tasks_root_page; DROP INDEX ix_tasks_conversation; ALTER TABLE tasks DROP COLUMN conversation_id; ALTER TABLE tasks DROP COLUMN channel`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		historyCount(t, db, `SELECT count(*) FROM pragma_index_list('tasks') WHERE name='ix_tasks_root_page' AND partial=1`, 1)
		var version int
		if err := db.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 2 {
			t.Fatal(version, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTaskPageConcurrentReadersAndWriter(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := t.Context()
	root := attachmentTask()
	if err := s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	scope := TaskPageScope{ProjectID: root.ProjectID, ConversationID: root.ConversationID}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 12 {
				p, err := s.ListConversationTaskPage(ctx, scope, TaskPageOptions{TailRoots: 5})
				if err != nil {
					t.Error(err)
					return
				}
				if len(p.Tasks) != min(5, p.Scope.TotalRoots) || p.Page.FirstOrdinal+p.Page.RootCount != p.Scope.TotalRoots+1 || p.Page.LastRootID != p.Scope.LatestRootID || len(p.Scope.ActiveTaskIDs) != p.Scope.TotalRoots {
					t.Error(p.Page, p.Scope)
					return
				}
			}
		})
	}
	for range 12 {
		next := attachmentTask()
		next.ConversationID = root.ConversationID
		if err := s.CreateTask(ctx, next); err != nil {
			t.Error(err)
			break
		}
	}
	wg.Wait()
}
