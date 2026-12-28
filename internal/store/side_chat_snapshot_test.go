package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestSideChatSnapshotProjectAndDirect(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	const pid = "proj_botsteam"
	c, err := s.CreateConversation(ctx, pid, "project")
	if err != nil {
		t.Fatal(err)
	}
	scope := core.SideChatScope{ProjectID: pid, Channel: core.ChannelProject, ConversationID: c.ID}
	for i := 0; i < 14; i++ {
		id := fmt.Sprintf("round-%02d", i)
		if err = s.CreateTask(ctx, &core.Task{ID: id, ProjectID: pid, ConversationID: c.ID, AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: id, Description: "full " + id}); err != nil {
			t.Fatal(err)
		}
		if err = s.FinalizeTaskWithReply(ctx, id, "", core.TaskCompleted, core.RunSettled, "private summary", "", nil, "answer "+id); err != nil {
			t.Fatal(err)
		}
	}
	for _, task := range []*core.Task{
		{ID: "live", ProjectID: pid, ConversationID: c.ID, AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader, Title: "live", Description: "check password=hidden"},
		{ID: "member", ParentID: "live", ProjectID: pid, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "member"},
		{ID: "dm", ProjectID: pid, Channel: core.ChannelDirect, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "dm"},
		{ID: "other", ProjectID: pid, Channel: core.ChannelDirect, AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Title: "other"},
	} {
		if err = s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.UpdateTaskStatus(ctx, "live", core.TaskRunning); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateRun(ctx, &core.Run{ID: "active", TaskID: "live", EmployeeID: "bot_leader", Status: core.RunStarting}); err != nil {
		t.Fatal(err)
	}
	for _, ev := range [][3]string{
		{"old", "text_delta", "old attempt"}, {"active", "thinking_delta", "thinking"}, {"active", "tool_execution_end", "output"},
		{"active", "permission_requested", "command"}, {"active", "permission_allowed", "grant"}, {"active", "credential_provided", "secret"},
		{"active", "text_delta", "working pass"}, {"active", "text_delta", "word=hidden"},
	} {
		if _, err = s.RecordEvent(ctx, "live", ev[0], ev[1], ev[2]); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.FinalizeTaskWithReply(ctx, "dm", "", core.TaskCompleted, core.RunSettled, "summary", "", nil, "dm answer"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`PRAGMA query_only=ON`); err != nil {
		t.Fatal(err)
	}
	got, err := s.SideChatSnapshot(ctx, scope)
	if err != nil || got.AsOf.IsZero() || !got.Running || got.TotalTurns != 15 || got.OmittedTurns != 3 || len(got.Turns) != 12 {
		t.Fatalf("snapshot: %+v %v", got, err)
	}
	if first := got.Turns[0]; first.Request != "full round-03" || first.FinalReply != "answer round-03" || first.Unconfirmed {
		t.Fatal(first)
	}
	if last := got.Turns[11]; last.TaskID != "live" || !last.Unconfirmed || last.FinalReply != "" || last.Request != "check password=[redacted]" || last.Progress != "working password=[redacted]" {
		t.Fatal(last)
	}
	direct := core.SideChatScope{ProjectID: pid, Channel: core.ChannelDirect, EmployeeID: "bot_frontend"}
	got, err = s.SideChatSnapshot(ctx, direct)
	if err != nil || got.Running || got.TotalTurns != 1 || got.OmittedTurns != 0 || len(got.Turns) != 1 || got.Turns[0].Request != "dm" || got.Turns[0].FinalReply != "dm answer" {
		t.Fatal(got, err)
	}
	for _, bad := range []core.SideChatScope{
		{ProjectID: pid, Channel: core.ChannelProject}, {ProjectID: pid, Channel: core.ChannelProject, ConversationID: "missing"},
		{ProjectID: pid, Channel: core.ChannelDirect}, {ProjectID: pid, Channel: core.ChannelDirect, ConversationID: c.ID, EmployeeID: direct.EmployeeID},
	} {
		if _, err = s.SideChatSnapshot(ctx, bad); !errors.Is(err, ErrConversationNotFound) {
			t.Fatal(bad, err)
		}
	}
}

func TestSideChatSnapshotPrivacy(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "private", "proj_botsteam", "bot_frontend")
	scope := core.SideChatScope{ProjectID: task.ProjectID, Channel: core.ChannelProject, ConversationID: task.ConversationID}
	for revision := int64(1); revision <= 2; revision++ {
		if _, err := s.SetProjectMemoryPolicy(ctx, scope.ProjectID, MemoryOff, revision-1); err != nil {
			t.Fatal(err)
		}
		got, err := s.SideChatSnapshot(ctx, scope)
		if err != nil || !got.HistoryDisabled || got.PolicyRevision != revision || !got.Running || got.TotalTurns != 1 || got.OmittedTurns != 1 || len(got.Turns) != 0 {
			t.Fatal(got, err)
		}
	}
	if _, err := s.db.Exec(`PRAGMA ignore_check_constraints=ON; UPDATE project_memory_policy SET revision=0; PRAGMA ignore_check_constraints=OFF`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SideChatSnapshot(ctx, scope); !errors.Is(err, ErrInvalidMemoryPolicy) || len(got.Turns) != 0 {
		t.Fatal(got, err)
	}
}

func TestSideChatSnapshotFork(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	if err := s.MigrateFork(); err != nil {
		t.Fatal(err)
	}
	task := memoryTask(t, s, "task_source", "proj_botsteam", "bot_frontend")
	run := &core.Run{ID: "run_source", TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}
	if err := s.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	anchor := ForkAnchor{Directory: "c-source", SessionID: "bt-source", Digest: strings.Repeat("a", 64)}
	event, err := s.RecordForkAssistantEnd(ctx, task.ID, run.ID, `{"index":1}`, anchor)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.FinalizeTaskWithReply(ctx, task.ID, run.ID, core.TaskCompleted, core.RunSettled, "summary", "", nil, "source only"); err != nil {
		t.Fatal(err)
	}
	fork, err := s.CommitFork(ctx, ForkCommit{SourceTaskID: task.ID, EventID: event.ID, RequestID: "key", ConversationID: "conv_fork_fixture", SourceAnchor: anchor, EntryID: "abc12345", Body: "anchor reply", SeedDirectory: "c-fork", SeedSessionID: "bt-fork", SeedSHA256: strings.Repeat("b", 64)})
	if err != nil {
		t.Fatal(err)
	}
	scope := core.SideChatScope{ProjectID: task.ProjectID, Channel: core.ChannelProject, ConversationID: fork.ConversationID}
	got, err := s.SideChatSnapshot(ctx, scope)
	if err != nil || len(got.Turns) != 1 || got.Turns[0].TaskID == task.ID || got.Turns[0].FinalReply != "" || got.Turns[0].Progress != "" {
		t.Fatal(got, err)
	}
	scope.ConversationID = task.ConversationID
	got, err = s.SideChatSnapshot(ctx, scope)
	if err != nil || len(got.Turns) != 1 || got.Turns[0].FinalReply != "source only" {
		t.Fatal(got, err)
	}
}

func TestSideChatNoFallbackToCapturedReply(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "retry", "proj_botsteam", "bot_frontend")
	if _, err := s.RecordEvent(ctx, task.ID, "old", "task_completed", `{"reply":"obsolete"}`); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskStatus(ctx, task.ID, core.TaskFailed); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordEvent(ctx, task.ID, "latest", "task_failed", `{"captured_reply":"unconfirmed","summary":"diagnostic"}`); err != nil {
		t.Fatal(err)
	}
	scope := core.SideChatScope{ProjectID: task.ProjectID, Channel: core.ChannelProject, ConversationID: task.ConversationID}
	got, err := s.SideChatSnapshot(ctx, scope)
	if err != nil || len(got.Turns) != 1 || got.Turns[0].FinalReply != "" || got.Turns[0].Progress != "" || got.Running {
		t.Fatal(got, err)
	}
}
