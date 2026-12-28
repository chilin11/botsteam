package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestForkProjectionOwnsAttachmentsAfterSourceDeletion(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.MigrateFork(); err != nil {
		t.Fatal(err)
	}
	const pid, employee = "proj_botsteam", "bot_frontend"
	src, err := s.CreateConversation(ctx, pid, "Original")
	if err != nil {
		t.Fatal(err)
	}
	scope := core.AttachmentScope{ProjectID: pid, ConversationID: src.ID, Channel: core.ChannelProject, EmployeeID: employee}
	original, err := s.CreateAttachment(ctx, scope, "fixture.txt", []byte("immutable attachment contents"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateAttachment(ctx, scope, "draft.txt", []byte("not sent")); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "task_source", ProjectID: pid, ConversationID: src.ID, Channel: core.ChannelProject, AssignedEmployeeID: employee, Mode: core.ModeDirect, Title: "Original question", AttachmentIDs: []string{original.ID}}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	run := &core.Run{ID: "run_source", TaskID: task.ID, EmployeeID: employee, Status: core.RunRunning}
	if err = s.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RecordEvent(ctx, task.ID, run.ID, "permission_allowed", "approval-should-not-copy"); err != nil {
		t.Fatal(err)
	}
	witness := ForkAnchor{Directory: "c-source", SessionID: "bt-source", Digest: strings.Repeat("a", 64)}
	event, err := s.RecordForkAssistantEnd(ctx, task.ID, run.ID, `{"index":1}`, witness)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.InspectFork(ctx, task.ID, event.ID, "busy"); !errors.Is(err, ErrForkBusy) {
		t.Fatal("running source not rejected", err)
	}
	if err = s.FinalizeTaskWithReply(ctx, task.ID, run.ID, core.TaskCompleted, core.RunSettled, "final after anchor", "", nil, "final after anchor"); err != nil {
		t.Fatal(err)
	}
	later := &core.Task{ID: "task_later", ProjectID: pid, ConversationID: src.ID, Mode: core.ModeDirect, AssignedEmployeeID: employee, Title: "queued later"}
	if err = s.CreateTask(ctx, later); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.InspectFork(ctx, task.ID, event.ID, "busy"); !errors.Is(err, ErrForkBusy) {
		t.Fatal("queued source not rejected", err)
	}
	if err = s.UpdateTaskStatus(ctx, later.ID, core.TaskCancelled); err != nil {
		t.Fatal(err)
	}
	in := ForkCommit{SourceTaskID: task.ID, EventID: event.ID, RequestID: "key", ConversationID: "conv_fork_fixture", SourceAnchor: witness, EntryID: "abc12345", Body: "anchor reply", SeedDirectory: "c-fork", SeedSessionID: "bt-fork", SeedSHA256: strings.Repeat("b", 64), Model: &core.ModelSelection{ProviderID: "removed-provider", ModelID: "removed-model"}}
	result, err := s.CommitFork(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CommitFork(ctx, in); err != nil {
		t.Fatal("same request returned error", err)
	}
	var id string
	if err = s.db.QueryRow(`SELECT id FROM tasks WHERE conversation_id=?`, result.ConversationID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if id == task.ID {
		t.Fatal("reused source task identity")
	}
	branch, err := s.GetTask(ctx, id)
	if err != nil || len(branch.Attachments) != 1 || branch.Attachments[0].ID == original.ID {
		t.Fatalf("unexpected attachment copy: %+v %v", branch, err)
	}
	mobile, err := s.ReadMobileSync(ctx, MobileScope{ProjectID: pid, Channel: core.ChannelProject, ConversationID: result.ConversationID}, MobileSyncOptions{})
	if err != nil || len(mobile.Tasks) != 1 || mobile.Tasks[0].ID != id || len(mobile.Tasks[0].Attachments) != 1 || len(mobile.Events[id]) != 3 || len(mobile.Events[task.ID]) != 0 {
		t.Fatalf("mobile fork scope: %+v %v", mobile, err)
	}
	root, err := s.attachmentRoot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = s.DeleteHistory(ctx, pid, src.ID); err != nil {
		t.Fatal(err)
	}
	// Simulate source blob reclamation as well as the authorization row deletion.
	if err = root.Remove(original.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ReadAttachment(ctx, original.ID, pid); !errors.Is(err, ErrAttachmentNotFound) {
		t.Fatal("source attachment authorization survived", err)
	}
	_, got, err := s.ReadAttachment(ctx, branch.Attachments[0].ID, pid)
	if err != nil || string(got) != "immutable attachment contents" {
		t.Fatal("branch lost its own attachment blob", err)
	}
	if old, err := s.GetLatestRunByTask(ctx, id); err != nil || old != nil {
		t.Fatal("copied executed Run", err)
	}
	events, err := s.ListConversationEvents(ctx, pid, result.ConversationID, 0, 20)
	if err != nil || len(events) != 3 {
		t.Fatal("unexpected copied execution or missing reply", events, err)
	}
	if events[1].Payload != "anchor reply" {
		t.Fatal("wrong projected body", events[1])
	}
	conv, err := s.GetConversation(ctx, result.ConversationID)
	if err != nil || conv.ModelOverrides[employee].ModelID != "removed-model" || conv.ModelOverrides[employee].ThinkingLevel != "" {
		t.Fatal("lost anchor model selection", err)
	}
	newAnchor, _, err := s.InspectFork(ctx, id, events[2].ID, "branch-of-branch")
	if err != nil || newAnchor.Anchor.SessionID != in.SeedSessionID {
		t.Fatal("projected reply did not keep native locator", err)
	}
}

func TestForkRejectsTeamAndUnwitnessedLegacyBoundary(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.MigrateFork(); err != nil {
		t.Fatal(err)
	}
	for _, team := range []bool{false, true} {
		conv, err := s.CreateConversation(ctx, "proj_botsteam", "Chat")
		if err != nil {
			t.Fatal(err)
		}
		task := &core.Task{ID: core.NewID("task"), ProjectID: "proj_botsteam", ConversationID: conv.ID, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Title: "Source"}
		if err = s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		run := &core.Run{ID: core.NewID("run"), TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}
		if err = s.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		end, err := s.RecordEvent(ctx, task.ID, run.ID, "assistant_message_end", `{"index":1}`)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.FinalizeTask(ctx, task.ID, run.ID, core.TaskCompleted, core.RunSettled, "done", "", nil); err != nil {
			t.Fatal(err)
		}
		expected := ErrForkContext
		if team {
			start := &core.Task{ID: core.NewID("task"), ProjectID: task.ProjectID, ConversationID: conv.ID, Mode: core.ModeLeader, AssignedEmployeeID: "bot_leader", Title: "Earlier team turn"}
			if err = s.CreateTask(ctx, start); err != nil {
				t.Fatal(err)
			}
			if err = s.UpdateTaskStatus(ctx, start.ID, core.TaskCompleted); err != nil {
				t.Fatal(err)
			}
			expected = ErrForkNotSingle
		}
		if _, _, err = s.InspectFork(ctx, task.ID, end.ID, "legacy"); !errors.Is(err, expected) {
			t.Fatalf("team=%t: %v", team, err)
		}
	}
}
