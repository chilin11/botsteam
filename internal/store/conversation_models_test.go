package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestConversationModelsAreScopedFrozenAndPersistent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "models.db")
	s := open(t, path)
	defer func() { s.Close() }()
	global, err := s.GetEmployee(ctx, "bot_leader")
	if err != nil {
		t.Fatal(err)
	}
	global.ProviderID, global.ModelID = "fixture", "profile"
	if err := s.UpsertEmployee(ctx, global); err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateConversation(ctx, "proj_botsteam", "")
	if err != nil {
		t.Fatal(err)
	}
	first := core.ModelSelection{ProviderID: "fixture", ModelID: "first", ThinkingLevel: "high"}
	a, err = s.UpdateConversationModel(ctx, a.ID, a.ProjectID, global.ID, 0, &first)
	if err != nil || a.ModelRevision != 1 {
		t.Fatalf("save: %+v %v", a, err)
	}
	b, err := s.CreateConversation(ctx, a.ProjectID, "")
	if err != nil || b.ID == a.ID || len(b.ModelOverrides) != 0 {
		t.Fatalf("new chat inherited override: %+v %v", b, err)
	}
	create := func(id, conversation, parent, employee string) *core.Task {
		t.Helper()
		task := &core.Task{ID: id, ProjectID: a.ProjectID, ConversationID: conversation, ParentID: parent, AssignedEmployeeID: employee, Mode: core.ModeDirect, Title: "fixture"}
		if employee == global.ID {
			task.Mode = core.ModeLeader
		}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	root := create("first-root", a.ID, "", global.ID)
	create("member", a.ID, root.ID, "bot_frontend")
	create("other-chat", b.ID, "", global.ID)
	second := core.ModelSelection{ProviderID: "other-provider", ModelID: "second", ThinkingLevel: "off"}
	a, err = s.UpdateConversationModel(ctx, a.ID, a.ProjectID, global.ID, 1, &second)
	if err != nil {
		t.Fatal(err)
	}
	create("second-root", a.ID, "", global.ID)
	firstSnapshot, secondSnapshot := first, second
	firstSnapshot.FastMode, secondSnapshot.FastMode = new(bool), new(bool)
	for id, want := range map[string]*core.ModelSelection{"first-root": &firstSnapshot, "second-root": &secondSnapshot, "member": nil, "other-chat": nil} {
		got, err := s.TaskModelSelection(ctx, id)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: got %+v want %+v, %v", id, got, want, err)
		}
	}
	if _, err = s.UpdateConversationModel(ctx, a.ID, "wrong-project", global.ID, 2, nil); !errors.Is(err, store.ErrConversationNotFound) {
		t.Fatal(err)
	}
	if _, err = s.UpdateConversationModel(ctx, a.ID, a.ProjectID, global.ID, 1, nil); !errors.Is(err, store.ErrConversationModelRevision) {
		t.Fatal(err)
	}
	if _, err = s.UpdateConversationModel(ctx, a.ID, a.ProjectID, global.ID, 2, &core.ModelSelection{ModelID: "partial"}); !errors.Is(err, store.ErrInvalidModelSelection) {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, path)
	persisted, err := s.GetConversation(ctx, a.ID)
	if err != nil || persisted.ModelOverrides[global.ID] != second || persisted.ModelRevision != 2 {
		t.Fatalf("restart: %+v %v", persisted, err)
	}
	if got, err := s.TaskModelSelection(ctx, root.ID); err != nil || !reflect.DeepEqual(got, &firstSnapshot) {
		t.Fatalf("snapshot after restart: %+v %v", got, err)
	}
	unchanged, err := s.GetEmployee(ctx, global.ID)
	if err != nil || !reflect.DeepEqual(global, unchanged) {
		t.Fatal("global Bot configuration changed", err)
	}
	cleared, err := s.UpdateConversationModel(ctx, a.ID, a.ProjectID, global.ID, 2, nil)
	if err != nil || len(cleared.ModelOverrides) != 0 || cleared.ModelRevision != 3 {
		t.Fatalf("reset: %+v %v", cleared, err)
	}
	create("default-root", a.ID, "", global.ID)
	if got, err := s.TaskModelSelection(ctx, "default-root"); err != nil || got != nil {
		t.Fatalf("default: %+v %v", got, err)
	}
	if err = s.UpdateTaskStatus(ctx, "other-chat", core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	archived := true
	if _, err = s.UpdateConversation(ctx, b.ID, b.ProjectID, nil, &archived); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdateConversationModel(ctx, b.ID, b.ProjectID, global.ID, 0, &first); !errors.Is(err, store.ErrConversationModelReadOnly) {
		t.Fatal(err)
	}
}
