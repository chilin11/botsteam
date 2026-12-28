package store

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestRecentRunningIndexMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recent.db")
	for pass := 0; pass < 2; pass++ {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		for name, query := range map[string]string{
			"ix_tasks_active":        `SELECT id FROM tasks WHERE status IN ('pending','running')`,
			"ix_command_jobs_active": `SELECT task_id FROM command_jobs WHERE state IN ('foreground','background')`,
		} {
			var detail string
			var id, parent, unused int
			if err := s.db.QueryRow("EXPLAIN QUERY PLAN "+query).Scan(&id, &parent, &unused, &detail); err != nil {
				t.Error(err)
			} else if !strings.Contains(detail, name) {
				t.Errorf("startup %d: expected %s, got %s", pass, name, detail)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecentRunningCandidates(t *testing.T) {
	s, p, target := directStore(t)
	ctx := t.Context()
	directTask(t, s, p.ID, p.DefaultEmployeeID, core.TaskPending)
	directTask(t, s, target.ID, "bot_backend_senior", core.TaskFailed)
	root := &core.Task{ID: "root", ProjectID: target.ID, AssignedEmployeeID: "bot_leader", Title: "team", Mode: core.ModeLeader}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.CreateTask(ctx, root))
	child := &core.Task{ID: "child", ParentID: root.ID, ProjectID: target.ID, ConversationID: root.ConversationID, AssignedEmployeeID: "bot_frontend", Title: "member", Mode: core.ModeDirect}
	must(s.CreateTask(ctx, child))
	must(s.UpdateTaskStatus(ctx, root.ID, core.TaskCompleted))
	check := func(n int) {
		t.Helper()
		all, err := s.ActionableCandidates(ctx)
		must(err)
		want := all[:0]
		for _, r := range all {
			if r.Status == "running" {
				want = append(want, r)
			}
		}
		got, err := s.RunningCandidates(ctx)
		must(err)
		if len(got) != n || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v want %+v", got, want)
		}
	}
	check(2)
	must(s.CreateRun(ctx, &core.Run{ID: "r", TaskID: child.ID, EmployeeID: child.AssignedEmployeeID, Status: core.RunRunning}))
	must(s.ReserveCommandJob(ctx, CommandJob{ID: "j", TaskID: child.ID, RunID: "r", ToolCallID: "tool", Owner: CommandJobOwner{ProjectID: target.ID, EmployeeID: child.AssignedEmployeeID, SessionKey: "chat"}}))
	check(2)
	must(s.UpdateTaskStatus(ctx, child.ID, core.TaskCompleted))
	check(2)
	_, err := s.db.Exec(`UPDATE command_jobs SET state='background' WHERE id='j'`)
	must(err)
	check(2)
	_, err = s.db.Exec(`UPDATE command_jobs SET state='exited' WHERE id='j'`)
	must(err)
	check(1)
}
