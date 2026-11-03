package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
)

func historyFixture(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "history.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	historySQL(t, s, `INSERT INTO projects(id,name,root_path,created_at,updated_at) VALUES('other','Other','/not-touched',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
	for _, row := range [][3]string{{"a", "proj_botsteam", "A"}, {"b", "proj_botsteam", "B"}, {"c", "other", "C"}} {
		historySQL(t, s, `INSERT INTO conversations(id,project_id,title,created_at,updated_at) VALUES(?,?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, row[0], row[1], row[2])
	}
	for _, row := range [][4]string{{"root", "proj_botsteam", "a", ""}, {"legacy-child", "proj_botsteam", "", "root"}, {"keep", "proj_botsteam", "b", ""}, {"other-task", "other", "c", ""}} {
		historySQL(t, s, `INSERT INTO tasks(id,project_id,conversation_id,parent_id,title,assigned_employee_id,mode,status,created_at,updated_at) VALUES(?,?,?,?,?,'bot_leader','direct','completed',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, row[0], row[1], row[2], row[3], row[0])
	}
	historySQL(t, s, `INSERT INTO runs(id,task_id,employee_id,model_id,thinking_level,status,input_prompt,started_at,finished_at) VALUES('run','root','bot_leader','offline','off','settled','test',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
	historySQL(t, s, `INSERT INTO events(task_id,run_id,type,created_at) VALUES('root','run','task_completed',CURRENT_TIMESTAMP),('','run','run_settled',CURRENT_TIMESTAMP),('keep','','task_completed',CURRENT_TIMESTAMP)`)
	historySQL(t, s, `INSERT INTO handoffs(task_id,source_employee_id,summary,created_at) VALUES('root','bot_leader','done',CURRENT_TIMESTAMP)`)
	historySQL(t, s, `INSERT INTO handoff_revisions VALUES('root',1,'{}')`)
	historySQL(t, s, `INSERT INTO task_controls(task_id) VALUES('root')`)
	historySQL(t, s, `INSERT INTO task_loops VALUES('root','done',3)`)
	historySQL(t, s, `INSERT INTO task_workspaces VALUES('root','{}')`)
	historySQL(t, s, `INSERT INTO remote_executions(run_id,task_id,project_id,authority_id,epoch,state,workspace_json,updated_at) VALUES('run','root','proj_botsteam','shared-host','epoch','cleaned','{}',CURRENT_TIMESTAMP)`)
	historySQL(t, s, `INSERT INTO ssh_profiles VALUES('shared-host',1,'{}')`)
	for _, row := range [][3]string{{"private", "task", "root"}, {"project-knowledge", "project", ""}, {"employee-knowledge", "employee", ""}} {
		historySQL(t, s, `INSERT INTO memories(id,project_id,employee_id,scope,task_id,kind,title,content,created_at,updated_at) VALUES(?,'proj_botsteam','bot_leader',?,?,'lesson','test','test',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, row[0], row[1], row[2])
		historySQL(t, s, `INSERT INTO memory_revisions VALUES(?,1,'{}')`, row[0])
	}
	historySQL(t, s, `INSERT INTO skills VALUES('project-skill','proj_botsteam','bot_leader','test','test','test',1,1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`)
	historySQL(t, s, `INSERT INTO skill_revisions VALUES('project-skill',1,'{}')`)
	return s, path
}

func historySQL(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(query, args...); err != nil {
		t.Fatalf("fixture/query %s: %v", query, err)
	}
}
func historyCount(t *testing.T, s *Store, query string, want int) {
	t.Helper()
	var count int
	if err := s.db.QueryRow(query).Scan(&count); err != nil || count != want {
		t.Fatalf("%s: count=%d want=%d err=%v", query, count, want, err)
	}
}

func TestDeleteHistoryScopeAndRelatedRecords(t *testing.T) {
	s, _ := historyFixture(t)
	ctx := context.Background()
	if err := s.DeleteHistory(ctx, "other", "a"); !errors.Is(err, ErrHistoryNotFound) {
		t.Fatalf("cross-project: %v", err)
	}
	if err := s.DeleteHistory(ctx, "direct_bot", "a"); !errors.Is(err, ErrHistoryNotFound) {
		t.Fatalf("directoryless: %v", err)
	}
	if err := s.DeleteHistory(ctx, "proj_botsteam", "a"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"runs", "remote_executions", "handoffs", "handoff_revisions", "task_controls", "task_workspaces", "task_loops"} {
		historyCount(t, s, "SELECT count(*) FROM "+table, 0)
	}
	historyCount(t, s, `SELECT count(*) FROM tasks WHERE id IN ('root','legacy-child')`, 0)
	historyCount(t, s, `SELECT count(*) FROM tasks WHERE id IN ('keep','other-task')`, 2)
	historyCount(t, s, `SELECT count(*) FROM events`, 1)
	historyCount(t, s, `SELECT count(*) FROM memories WHERE id='private'`, 0)
	historyCount(t, s, `SELECT count(*) FROM memory_revisions WHERE memory_id='private'`, 0)
	historyCount(t, s, `SELECT count(*) FROM memories WHERE id IN ('project-knowledge','employee-knowledge')`, 2)
	historyCount(t, s, `SELECT count(*) FROM skills WHERE id='project-skill'`, 1)
	if err := s.DeleteHistory(ctx, "proj_botsteam", "a"); !errors.Is(err, ErrHistoryNotFound) {
		t.Fatalf("duplicate delete: %v", err)
	}
	if err := s.DeleteHistory(ctx, "proj_botsteam", ""); err != nil {
		t.Fatal(err)
	}
	historyCount(t, s, `SELECT count(*) FROM skills WHERE id='project-skill'`, 0)
	historyCount(t, s, `SELECT count(*) FROM skill_revisions`, 0)
	historyCount(t, s, `SELECT count(*) FROM memories WHERE id='project-knowledge'`, 0)
	historyCount(t, s, `SELECT count(*) FROM memory_revisions WHERE memory_id='project-knowledge'`, 0)
	historyCount(t, s, `SELECT count(*) FROM memories WHERE id='employee-knowledge'`, 1)
	historyCount(t, s, `SELECT count(*) FROM memory_revisions WHERE memory_id='employee-knowledge'`, 1)
	historyCount(t, s, `SELECT count(*) FROM projects WHERE id='other'`, 1)
	historyCount(t, s, `SELECT count(*) FROM tasks WHERE id='other-task'`, 1)
	historyCount(t, s, `SELECT count(*) FROM ssh_profiles WHERE id='shared-host'`, 1)
	historyCount(t, s, `SELECT count(*) FROM pragma_foreign_key_check`, 0)
}

func TestDeleteHistoryRejectsUnsettledWork(t *testing.T) {
	for _, mutation := range []string{
		`UPDATE tasks SET status='pending' WHERE id='legacy-child'`,
		`UPDATE tasks SET status='running' WHERE id='root'`,
		`UPDATE runs SET finished_at=NULL`,
		`UPDATE remote_executions SET state='starting'`,
		`UPDATE remote_executions SET state='unknown'`,
	} {
		t.Run(mutation, func(t *testing.T) {
			s, _ := historyFixture(t)
			historySQL(t, s, mutation)
			if err := s.DeleteHistory(context.Background(), "proj_botsteam", "a"); !errors.Is(err, ErrHistoryBusy) {
				t.Fatalf("busy: %v", err)
			}
			historyCount(t, s, `SELECT count(*) FROM tasks WHERE id='root'`, 1)
			historyCount(t, s, `SELECT count(*) FROM events`, 3)
		})
	}
}

func TestDeleteHistoryRollbackAndNoProjectResurrection(t *testing.T) {
	s, path := historyFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	file := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(file, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	project.RootPath = root
	if err := s.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	historySQL(t, s, `CREATE TRIGGER fail_history_delete BEFORE DELETE ON projects BEGIN SELECT RAISE(ABORT,'injected failure'); END`)
	if err := s.DeleteHistory(ctx, project.ID, ""); err == nil {
		t.Fatal("expected rollback")
	}
	historyCount(t, s, `SELECT count(*) FROM tasks`, 4)
	historyCount(t, s, `SELECT count(*) FROM memory_revisions WHERE memory_id='private'`, 1)
	historyCount(t, s, `SELECT count(*) FROM deleted_projects`, 0)
	historySQL(t, s, `DROP TRIGGER fail_history_delete`)
	if err := s.DeleteHistory(ctx, project.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertProject(ctx, project); !errors.Is(err, ErrHistoryNotFound) {
		t.Fatalf("stale update: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	historyCount(t, reopened, `SELECT count(*) FROM projects WHERE id='proj_botsteam'`, 0)
	historyCount(t, reopened, `SELECT count(*) FROM memories WHERE scope='project' AND project_id='proj_botsteam'`, 0)
	if data, err := os.ReadFile(file); err != nil || string(data) != "unchanged" {
		t.Fatalf("project file changed: %q %v", data, err)
	}
	// Reopening a folder is allowed, but it must be a new identity.
	project.ID = "reopened"
	project.Mode = core.ModeDirect
	if err := reopened.UpsertProject(ctx, project); err != nil {
		t.Fatal(err)
	}
}
