package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestNotificationBatchSharedLoopAndCycle(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := t.Context()
	root := attachmentTask()
	if err := s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	historySQL(t, s, `INSERT INTO loop_jobs(id,project_id,conversation_id,config_json,status,attention_task_id,next_run_at,created_at,updated_at,revision) VALUES('loop',?,?,'{}','paused',?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,1)`, root.ProjectID, root.ConversationID, root.ID)
	historySQL(t, s, `INSERT INTO loop_job_runs VALUES('loop',?,1)`, root.ID)
	historySQL(t, s, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1100)
 INSERT INTO tasks(id,project_id,conversation_id,parent_id,title,assigned_employee_id,mode,created_at,updated_at)
 SELECT 'member-'||i,?,?,CASE WHEN i=1 THEN 'member-1' WHEN i=2 THEN ? ELSE 'member-2' END,'work','bot_frontend','direct',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM n`, root.ProjectID, root.ConversationID, root.ID)
	ids := map[string]bool{"missing": true}
	for i := 1; i <= 1100; i++ {
		ids[fmt.Sprintf("member-%d", i)] = true
	}
	targets, waiting, err := s.NotificationTargets(ctx, ids)
	if err != nil || len(targets) != 1100 || len(waiting) != 1 || waiting[0].TaskID != root.ID {
		t.Fatal(len(targets), waiting, err)
	}
	for id, target := range targets {
		if target.TaskID != id || target.ConversationID != root.ConversationID || (id == "member-1") != (target.LoopID == "") {
			t.Fatalf("wrong lineage: %+v", target)
		}
	}
}

func TestRecentActivityBackfillAndChanges(t *testing.T) {
	s, path := attachmentStore(t)
	ctx := t.Context()
	root := attachmentTask()
	if err := s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, &core.Run{ID: "activity-run", TaskID: root.ID, EmployeeID: root.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
		t.Fatal(err)
	}
	historySQL(t, s, `UPDATE tasks SET created_at='2020-01-01 00:00:00',updated_at='2021-01-01 00:00:00'; UPDATE runs SET started_at='2022-01-01 00:00:00',finished_at='2023-01-01 00:00:00'; UPDATE tasks SET activity_at=''`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(year int, status string) {
		t.Helper()
		rows, err := s.RecentWithStatus(ctx)
		if err != nil || len(rows) != 1 || rows[0].ActivityAt.Year() != year || rows[0].Status != status {
			t.Fatal(rows, err)
		}
	}
	check(2023, "running")
	historySQL(t, s, `INSERT INTO steer_messages(id,task_id,message,status,created_at,updated_at) VALUES('steer',?,'test','queued','2024-01-01 00:00:00',CURRENT_TIMESTAMP)`, root.ID)
	check(2024, "running")
	historySQL(t, s, `DELETE FROM steer_messages; UPDATE runs SET finished_at=NULL; UPDATE tasks SET status='interrupted'`)
	check(2022, "failed")
	historySQL(t, s, `DELETE FROM runs; UPDATE tasks SET status='completed'`)
	check(2021, "idle")
}

func TestEncodedPageMatchesBudgetAfterOverlay(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := t.Context()
	scope := TaskPageScope{ProjectID: "proj_botsteam", ConversationID: "chat"}
	historySQL(t, s, `INSERT INTO tasks(id,project_id,conversation_id,title,assigned_employee_id,mode,created_at,updated_at)
 SELECT value,'proj_botsteam','chat','<title>','bot_frontend','direct',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM json_each('["a","b","c","d"]')`)
	for _, opt := range []TaskPageOptions{{TailRoots: 4}, {TailRoots: 3, AroundTaskID: "b"}, {TailRoots: 3, AfterRootID: "a"}, {TailRoots: 1, BeforeRootID: "a"}} {
		p, err := s.ListConversationTaskPage(ctx, scope, opt)
		if err != nil {
			t.Fatal(err)
		}
		apply := func(tasks []core.Task, _, _ map[string]string) {
			for i := range tasks {
				tasks[i].Phase = strings.Repeat("<", 500000)
			}
		}
		apply(p.Tasks, nil, nil)
		if err := p.FitBudget(); err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := json.NewEncoder(&want).Encode(p); err != nil {
			t.Fatal(err)
		}
		got, err := s.EncodeConversationTaskPage(ctx, scope, opt, apply)
		if err != nil || len(got) > maxPageBytes || !bytes.Equal(got, want.Bytes()) {
			t.Fatal(opt, len(got), want.Len(), err)
		}
	}
	_, err := s.EncodeConversationTaskPage(ctx, scope, TaskPageOptions{TailRoots: 1}, func(tasks []core.Task, _, _ map[string]string) {
		tasks[0].Phase = strings.Repeat("&", maxPageBytes/6+1)
	})
	if !errors.Is(err, ErrTurnTooLarge) {
		t.Fatal(err)
	}
}
