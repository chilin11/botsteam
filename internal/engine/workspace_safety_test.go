package engine

import (
	"os/exec"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestWorkspaceSafetyHistoricalWritersAndActiveJobs(t *testing.T) {
	ctx := t.Context()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := &Engine{store: s, jobs: map[string]*job{}}
	p, err := s.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	p.RootPath = root
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	check := func(conv, reason string, writers, active int) {
		t.Helper()
		v, err := e.CheckWorkspaceSafety(ctx, p.ID, conv)
		if err != nil || v.Reason != reason || v.SharedWriters != writers || v.ActiveSessions != active || v.SafeToRollback != (reason == "isolated_worktree") {
			t.Fatal(v, err)
		}
	}
	check("", "not_git_repository", 0, 0)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	git("init")
	git("commit", "--allow-empty", "-m", "base")
	check("", "shared_workspace_read_only_turn_diff", 0, 0)
	other, err := s.CreateConversation(ctx, p.ID, "other")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		task := &core.Task{ID: id, ProjectID: p.ID, ConversationID: other.ID, Channel: core.ChannelProject, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "write"}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		if err := s.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, "done", "", BuildHandoff(id, task.AssignedEmployeeID, "", "done", "", []string{"file.go"}, "", "", 1)); err != nil {
			t.Fatal(err)
		}
	}
	check("selected", "shared_directory_has_other_writers", 1, 0)
	check(other.ID, "shared_workspace_read_only_turn_diff", 0, 0)
	linked := filepath.Join(t.TempDir(), "linked")
	git("worktree", "add", "--detach", linked, "HEAD")
	p.RootPath = linked
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	check("selected", "isolated_worktree", 1, 0)
	if err := s.CreateTask(ctx, &core.Task{ID: "pending", ProjectID: p.ID, ConversationID: other.ID, Channel: core.ChannelProject, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "pending"}); err != nil {
		t.Fatal(err)
	}
	check("selected", "active_sessions_running", 1, 1)
	check(other.ID, "isolated_worktree", 0, 0)
	e.jobs["pending"] = &job{projectID: p.ID}
	check(other.ID, "active_sessions_running", 0, 1)
}
