package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"botsteam/internal/core"
)

func directStore(t *testing.T) (*Store, *core.Project, *core.Project) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	p, err := s.ResolveDirectorylessProject(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	target := &core.Project{ID: "real_target", Name: "Real", RootPath: t.TempDir(), Mode: core.ModeLeader, LeaderEmployeeID: "bot_leader", DefaultEmployeeID: "bot_backend_senior"}
	if err = s.UpsertProject(ctx, target); err != nil {
		t.Fatal(err)
	}
	return s, p, target
}

func directTask(t *testing.T, s *Store, projectID, employeeID string, status core.TaskStatus) *core.Task {
	t.Helper()
	ctx := context.Background()
	task := &core.Task{ID: core.NewID("task"), ProjectID: projectID, AssignedEmployeeID: employeeID, Title: "Chat history", Description: "Keep all fields", Mode: core.ModeDirect, Channel: core.ChannelDirect}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if status != core.TaskPending {
		if err := s.UpdateTaskStatus(ctx, task.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	task, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestDirectorylessAttachPreservesHistoryAndOwnership(t *testing.T) {
	s, source, target := directStore(t)
	ctx := context.Background()
	var tasks []*core.Task
	for _, status := range []core.TaskStatus{core.TaskCompleted, core.TaskFailed, core.TaskCancelled, core.TaskInterrupted} {
		tasks = append(tasks, directTask(t, s, source.ID, source.DefaultEmployeeID, status))
	}
	first := tasks[0]
	run := &core.Run{ID: core.NewID("run"), TaskID: first.ID, EmployeeID: first.AssignedEmployeeID, ModelID: "unchanged-model", ThinkingLevel: "high", Status: core.RunSettled, InputPrompt: "immutable input"}
	if err := s.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(ctx, run.ID, core.RunSettled, 0, ""); err != nil {
		t.Fatal(err)
	}
	runBefore, _ := s.GetLatestRunByTask(ctx, first.ID)
	event, err := s.RecordEvent(ctx, first.ID, run.ID, "test_history", "original")
	if err != nil {
		t.Fatal(err)
	}
	handoff := &core.HandoffContract{SourceTaskID: first.ID, SourceEmployeeID: first.AssignedEmployeeID, Summary: "Original result", ChangedFiles: []string{"preserve.txt"}}
	if err = s.SaveHandoff(ctx, handoff); err != nil {
		t.Fatal(err)
	}
	first, _ = s.GetTask(ctx, first.ID)
	tasks[0] = first
	memory := &core.MemoryEntry{ID: core.NewID("mem"), ProjectID: source.ID, EmployeeID: first.AssignedEmployeeID, Scope: core.ScopeEmployee, Kind: "experience", Title: "Chat finding", Content: "Keep the chat finding", Verification: core.VerificationRecorded, Source: "bot", SourceTaskID: first.ID}
	if err = s.SaveMemory(ctx, memory); err != nil {
		t.Fatal(err)
	}
	projectMemory := &core.MemoryEntry{ID: core.NewID("mem"), ProjectID: source.ID, Scope: core.ScopeProject, Kind: "fact", Title: "Private fact", Content: "Keep project ownership", Verification: core.VerificationCandidate}
	if err = s.SaveMemory(ctx, projectMemory); err != nil {
		t.Fatal(err)
	}
	// Active legacy project facts must never become public just by attaching.
	if _, err = s.AttachDirectorylessChat(ctx, first.AssignedEmployeeID, target.ID); !errors.Is(err, ErrDirectConflict) {
		t.Fatalf("private project fact was published: %v", err)
	}
	unchanged, _ := s.GetTask(ctx, first.ID)
	if unchanged.ProjectID != source.ID {
		t.Fatal("rejected attach partially moved history")
	}
	if _, err = s.ReviewMemory(ctx, projectMemory.ID, source.ID, projectMemory.Revision, core.VerificationStale, "explicit user archive"); err != nil {
		t.Fatal(err)
	}
	projectMemory, _ = s.GetMemory(ctx, projectMemory.ID)
	skill := &core.Skill{ProjectID: source.ID, EmployeeID: first.AssignedEmployeeID, Name: "chat-skill", Description: "Chat documentation", Body: "Keep this document", Active: true}
	if err = s.SaveSkill(ctx, skill); err != nil {
		t.Fatal(err)
	}
	otherProject, err := s.ResolveDirectorylessProject(ctx, "bot_backend_senior")
	if err != nil {
		t.Fatal(err)
	}
	otherBot := directTask(t, s, otherProject.ID, otherProject.DefaultEmployeeID, core.TaskCompleted)
	legacy := directTask(t, s, target.ID, first.AssignedEmployeeID, core.TaskCompleted)
	originalConvo, err := s.CreateConversation(ctx, target.ID, "Existing conversation")
	if err != nil {
		t.Fatal(err)
	}
	attached, err := s.AttachDirectorylessChat(ctx, first.AssignedEmployeeID, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if attached.ProjectID != target.ID || attached.EmployeeID != first.AssignedEmployeeID || attached.ConversationID == "" || attached.ConversationID == originalConvo.ID {
		t.Fatalf("attachment: %+v", attached)
	}
	for _, before := range tasks {
		after, err := s.GetTask(ctx, before.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := *before
		want.ProjectID, want.Channel, want.ConversationID = target.ID, core.ChannelProject, attached.ConversationID
		if !reflect.DeepEqual(after, &want) {
			t.Fatalf("task changed beyond ownership: before=%+v after=%+v", before, after)
		}
	}
	runAfter, _ := s.GetLatestRunByTask(ctx, first.ID)
	if !reflect.DeepEqual(runBefore, runAfter) {
		t.Fatal("run/model changed")
	}
	events, err := s.ListEventsForProject(ctx, target.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.ID == event.ID && e.TaskID == first.ID && e.RunID == run.ID && e.Payload == "original" {
			found = true
		}
	}
	if !found {
		t.Fatal("moved events lost")
	}
	for _, m := range []*core.MemoryEntry{memory, projectMemory} {
		after, err := s.GetMemory(ctx, m.ID)
		if err != nil || after.ProjectID != source.ID || after.ConversationID != m.ConversationID || after.Scope != m.Scope || after.EmployeeID != m.EmployeeID || after.Revision != m.Revision {
			t.Fatalf("memory ownership: %+v %v", after, err)
		}
	}
	afterSkill, err := s.GetSkill(ctx, target.ID, skill.EmployeeID, skill.ID)
	if err != nil || afterSkill == nil || afterSkill.ID != skill.ID || afterSkill.Revision != skill.Revision {
		t.Fatalf("skill lost: %+v %v", afterSkill, err)
	}
	for _, m := range []*core.MemoryEntry{memory, projectMemory} {
		revision, err := s.GetMemoryRevision(ctx, m.ID, m.Revision)
		if err != nil || revision.ProjectID != source.ID || revision.ConversationID != m.ConversationID || revision.Scope != m.Scope || revision.Content != m.Content {
			t.Fatalf("memory revision lost ownership/content: %+v %v", revision, err)
		}
	}
	// Source-task relocation must not break management of preserved experience.
	if _, err = s.ReviewMemory(ctx, memory.ID, source.ID, memory.Revision, core.VerificationStale, "archive after attach"); err != nil {
		t.Fatalf("preserved memory became unmanageable: %v", err)
	}
	skillRevision, err := s.GetSkillRevision(ctx, skill.ID, skill.Revision)
	if err != nil || skillRevision.ProjectID != target.ID || skillRevision.EmployeeID != skill.EmployeeID || skillRevision.Body != skill.Body {
		t.Fatalf("skill revision lost ownership/content: %+v %v", skillRevision, err)
	}
	for _, before := range []*core.Task{otherBot, legacy} {
		after, _ := s.GetTask(ctx, before.ID)
		if !reflect.DeepEqual(before, after) {
			t.Fatal("other Bot or legacy direct history moved")
		}
	}
	afterTarget, _ := s.GetProject(ctx, target.ID)
	if !reflect.DeepEqual(target, afterTarget) {
		t.Fatal("target project settings/root changed")
	}
	afterSource, _ := s.GetProject(ctx, source.ID)
	if !core.IsDirectorylessProject(afterSource) || core.DirectorylessSessionGeneration(afterSource) == core.DirectorylessSessionGeneration(source) {
		t.Fatal("source session not reset")
	}
	remaining, _ := s.ListTasksByProject(ctx, source.ID)
	if len(remaining) != 0 {
		t.Fatal("source retained moved tasks")
	}
}

func TestDirectorylessAttachAtomicRejectionAndEmptyConversation(t *testing.T) {
	for _, status := range []core.TaskStatus{core.TaskPending, core.TaskRunning} {
		t.Run(string(status), func(t *testing.T) {
			s, source, target := directStore(t)
			task := directTask(t, s, source.ID, source.DefaultEmployeeID, status)
			if _, err := s.AttachDirectorylessChat(context.Background(), source.DefaultEmployeeID, target.ID); !errors.Is(err, ErrDirectActive) {
				t.Fatalf("active accepted: %v", err)
			}
			after, _ := s.GetTask(context.Background(), task.ID)
			p, _ := s.GetProject(context.Background(), source.ID)
			convs, _ := s.ListConversations(context.Background(), target.ID, false)
			if !reflect.DeepEqual(task, after) || !reflect.DeepEqual(source, p) || len(convs) != 0 {
				t.Fatal("active rejection mutated state")
			}
		})
	}
	t.Run("rollback after ownership writes", func(t *testing.T) {
		s, source, target := directStore(t)
		task := directTask(t, s, source.ID, source.DefaultEmployeeID, core.TaskCompleted)
		if _, err := s.db.Exec(`CREATE TRIGGER fail_attach BEFORE UPDATE OF settings_json ON projects BEGIN SELECT RAISE(ABORT,'injected failure'); END`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AttachDirectorylessChat(context.Background(), source.DefaultEmployeeID, target.ID); err == nil {
			t.Fatal("injected failure ignored")
		}
		after, _ := s.GetTask(context.Background(), task.ID)
		convs, _ := s.ListConversations(context.Background(), target.ID, false)
		if !reflect.DeepEqual(task, after) || len(convs) != 0 {
			t.Fatal("transaction did not roll back")
		}
	})
	t.Run("empty chat always creates new conversation", func(t *testing.T) {
		s, source, target := directStore(t)
		existing, _ := s.CreateConversation(context.Background(), target.ID, "")
		attached, err := s.AttachDirectorylessChat(context.Background(), source.DefaultEmployeeID, target.ID)
		if err != nil || attached.ConversationID == existing.ID {
			t.Fatalf("empty chat not attached independently: %+v %v", attached, err)
		}
		c, _ := s.GetConversation(context.Background(), attached.ConversationID)
		if c == nil || c.ProjectID != target.ID || c.TurnCount != 0 {
			t.Fatalf("empty conversation: %+v", c)
		}
	})
	t.Run("skill collision does not overwrite", func(t *testing.T) {
		s, source, target := directStore(t)
		for _, id := range []string{source.ID, target.ID} {
			if err := s.SaveSkill(context.Background(), &core.Skill{ProjectID: id, EmployeeID: source.DefaultEmployeeID, Name: "collision", Description: "Keep both", Body: "Private content", Active: true}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.AttachDirectorylessChat(context.Background(), source.DefaultEmployeeID, target.ID); !errors.Is(err, ErrDirectConflict) {
			t.Fatalf("collision accepted: %v", err)
		}
		convs, _ := s.ListConversations(context.Background(), target.ID, false)
		if len(convs) != 0 {
			t.Fatal("collision partially migrated")
		}
	})
}

func TestDirectorylessStoreRejectsInvalidSubmissions(t *testing.T) {
	s, source, _ := directStore(t)
	for _, change := range []func(*core.Task){
		func(task *core.Task) { task.Mode = core.ModeLeader },
		func(task *core.Task) { task.Channel = core.ChannelProject },
		func(task *core.Task) { task.AssignedEmployeeID = "bot_backend_senior" },
		func(task *core.Task) { task.ConversationID = "foreign" },
	} {
		task := &core.Task{ID: core.NewID("task"), ProjectID: source.ID, AssignedEmployeeID: source.DefaultEmployeeID, Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "Invalid"}
		change(task)
		if err := s.CreateTask(context.Background(), task); err == nil {
			t.Fatalf("invalid directoryless task persisted: %+v", task)
		}
	}
	rows, _ := s.ListTasksByProject(context.Background(), source.ID)
	if len(rows) != 0 {
		t.Fatal("rejected submissions partially persisted")
	}
}
