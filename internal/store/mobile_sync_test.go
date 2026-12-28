package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"botsteam/internal/core"
)

func mobileFixture(t *testing.T) (*Store, MobileScope, *core.Task) {
	t.Helper()
	s, _ := attachmentStore(t)
	task := attachmentTask()
	if err := s.CreateTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	return s, MobileScope{ProjectID: task.ProjectID, ConversationID: task.ConversationID, Channel: task.Channel}, task
}
func TestMobileSnapshotPinsAndScope(t *testing.T) {
	s, m, root := mobileFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	historySQL(t, s, `UPDATE tasks SET created_at='2020-01-01 00:00:00',status='completed';`)
	historySQL(t, s, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<120)
 INSERT INTO tasks(id,project_id,conversation_id,title,assigned_employee_id,mode,created_at,updated_at,status)
 SELECT printf('r%03d',i),?,?,'work','bot_frontend','direct',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'completed' FROM n`, m.ProjectID, m.ConversationID)
	for id, parent := range map[string]string{"work": root.ID, "remote": "r001", "job": "r002"} {
		child := attachmentTask()
		child.ID = id
		child.ParentID = parent
		child.ConversationID = m.ConversationID
		historySQL(t, s, `UPDATE tasks SET status='running' WHERE id=?`, parent)
		must(s.CreateTask(ctx, child))
		historySQL(t, s, `UPDATE tasks SET status='completed' WHERE id=?`, parent)
		if id == "work" {
			continue
		}
		must(s.CreateRun(ctx, &core.Run{ID: id, TaskID: id, EmployeeID: child.AssignedEmployeeID, Status: core.RunRunning}))
		must(s.UpdateTaskStatus(ctx, id, core.TaskCompleted))
	}
	historySQL(t, s, `INSERT INTO remote_executions(run_id,task_id,project_id,authority_id,epoch,state,workspace_json,updated_at) VALUES('remote','remote',?,'a','e','unknown','{}',CURRENT_TIMESTAMP)`, m.ProjectID)
	must(s.ReserveCommandJob(ctx, CommandJob{ID: "command", TaskID: "job", RunID: "job", ToolCallID: "tool", Owner: CommandJobOwner{ProjectID: m.ProjectID, EmployeeID: "bot_frontend", SessionKey: "chat"}}))
	historySQL(t, s, `UPDATE command_jobs SET state='background'`)
	historySQL(t, s, `INSERT INTO task_plan_drafts(root_task_id,revision,draft_id,state,created_at,updated_at) VALUES('r003',1,'draft','awaiting_confirmation',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
	historySQL(t, s, `INSERT INTO loop_jobs(id,project_id,conversation_id,config_json,status,attention_task_id,next_run_at,created_at,updated_at,revision) VALUES('loop',?,?,'{}','paused','r004',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,1)`, m.ProjectID, m.ConversationID)
	other := directTask(t, s, m.ProjectID, "bot_frontend", core.TaskPending)
	_, err := s.RecordEvent(ctx, "work", "r", "text_delta", "inside")
	must(err)
	outside, err := s.RecordEvent(ctx, other.ID, "r", "text_delta", "outside")
	must(err)
	snap, err := s.ReadMobileSync(ctx, m, MobileSyncOptions{RefreshRootIDs: []string{"r005"}, Pending: map[string][]string{"r006": {"approval"}, "r007": {"question"}}})
	must(err)
	if len(snap.Window) != 20 || snap.Window[0] != "r120" || snap.Scope.TotalRoots != 121 || snap.ThroughEventID != outside.ID || len(snap.Events) != 1 || len(snap.Events[root.ID]) != 1 || snap.Plans["r003"] != "awaiting_confirmation" || snap.Cleanup["r001"] != "waiting_cleanup" || snap.Cleanup["remote"] != "cleanup_unknown" {
		t.Fatal(snap)
	}
	for id, reason := range map[string]string{root.ID: "active", "r001": "cleanup", "r002": "command", "r003": "plan", "r004": "loop", "r005": "refresh", "r006": "approval", "r007": "question"} {
		if !slices.Contains(snap.Roots[id].Reasons, reason) || snap.RootByTask[id] != id {
			t.Fatal(id, snap.Required)
		}
	}
	for _, opt := range []MobileSyncOptions{{RefreshRootIDs: []string{other.ID}}, {RefreshRootIDs: []string{"work"}}, {TaskPageOptions: TaskPageOptions{AroundTaskID: other.ID}}} {
		if _, err := s.ReadMobileSync(ctx, m, opt); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(opt, err)
		}
	}
}
func TestMobileSnapshotConcurrentHighWater(t *testing.T) {
	s, m, task := mobileFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if s.db.Stats().MaxOpenConnections != 1 {
		t.Fatal("single connection required")
	}
	done := make(chan error, 1)
	go func() {
		for range 80 {
			if _, err := s.RecordEvent(ctx, task.ID, "r", "text_delta", "a"); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := 0; i <= 25; i++ {
		if i == 25 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		snap, err := s.ReadMobileSync(ctx, m, MobileSyncOptions{})
		if err != nil {
			t.Fatal(err)
		}
		events := snap.OrderedEvents(task.ID)
		if len(events) > 0 && events[len(events)-1].ID != snap.ThroughEventID || i == 25 && len(events) < 80 {
			t.Fatal(len(events), snap.ThroughEventID)
		}
	}
}
func TestMobileHistoryIdentityAndRollback(t *testing.T) {
	s, path := attachmentStore(t)
	ctx := t.Context()
	first, err := s.MobileHistory(ctx)
	if err != nil || first.ServerInstanceID == "" || first.HistoryEpoch == "" {
		t.Fatal(first, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now, err := s.MobileHistory(ctx)
	if err != nil || first.ServerInstanceID != now.ServerInstanceID || first.HistoryEpoch == now.HistoryEpoch {
		t.Fatal(first, now, err)
	}
	p, err := s.ResolveDirectorylessProject(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	task := directTask(t, s, p.ID, p.DefaultEmployeeID, core.TaskCompleted)
	historySQL(t, s, `CREATE TRIGGER fail_mobile BEFORE UPDATE OF value ON app_settings WHEN OLD.key='mobile.history' BEGIN SELECT raise(ABORT,'blocked');END`)
	if _, err = s.AttachDirectorylessChat(ctx, p.DefaultEmployeeID, "proj_botsteam"); err == nil {
		t.Fatal("commit without invalidation")
	}
	if h, err := s.MobileHistory(ctx); err != nil || h != now {
		t.Fatal(h, err)
	}
	current, err := s.GetTask(ctx, task.ID)
	if err != nil || current.ProjectID != p.ID {
		t.Fatal(current, err)
	}
	historySQL(t, s, `DROP TRIGGER fail_mobile`)
	if _, err = s.AttachDirectorylessChat(ctx, p.DefaultEmployeeID, "proj_botsteam"); err != nil {
		t.Fatal(err)
	}
	if h, err := s.MobileHistory(ctx); err != nil || h.HistoryEpoch == now.HistoryEpoch {
		t.Fatal(h, err)
	}
}

func TestMobileHistoryPruneAndRelink(t *testing.T) {
	ctx := t.Context()
	s, _ := storageFixture(t)
	epoch := func() string {
		t.Helper()
		h, err := s.MobileHistory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return h.HistoryEpoch
	}
	old := time.Now().UTC().Add(-32 * 24 * time.Hour)
	storageTask(t, s, "root", "", "completed", old)
	storageExec(t, s, insertEventSQL, "root", "root", "tool_execution_end", storageOutput(), old)
	before := epoch()
	if res, err := s.PruneStorage(ctx); err != nil || res.PrunedCount != 1 || epoch() == before {
		t.Fatal(res, err)
	}
	before = epoch()
	if _, err := s.PruneStorage(ctx); err != nil || epoch() != before {
		t.Fatal("no-op prune reset", err)
	}
	source := relinkTestProject("proj_mobile_relink", t.TempDir())
	source.RootPath = relinkTestLocal(t, source, source.RootPath, 0).Target.RootPath
	if err := s.UpsertProject(ctx, &source); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RelinkProject(ctx, relinkTestLocal(t, source, t.TempDir(), 0)); err != nil || epoch() == before {
		t.Fatal("relink epoch", err)
	}
}

func TestMobileTaskCountBudget(t *testing.T) {
	s, m, root := mobileFixture(t)
	ctx := t.Context()
	historySQL(t, s, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<2000)
 INSERT INTO tasks(id,project_id,conversation_id,parent_id,title,assigned_employee_id,mode,status,created_at,updated_at)
 SELECT 'child-'||i,?,?,?,'task','bot_frontend','direct','completed',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM n`, m.ProjectID, m.ConversationID, root.ID)
	if _, err := s.ReadMobileSync(ctx, m, MobileSyncOptions{}); !errors.Is(err, ErrTurnTooLarge) {
		t.Fatal(err)
	}
	historySQL(t, s, `UPDATE tasks SET parent_id='',status='pending' WHERE id='child-2000'`)
	var over *MobileWindowError
	if _, err := s.ReadMobileSync(ctx, m, MobileSyncOptions{}); !errors.As(err, &over) || len(over.Roots) != 2 {
		t.Fatal(err)
	}
}
