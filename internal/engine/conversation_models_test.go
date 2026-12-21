package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestConversationModelExecutionUsesTaskSnapshotNotLatestOverride(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "models.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.GetProject(ctx, "proj_botsteam")
	leader, _ := s.GetEmployee(ctx, p.LeaderEmployeeID)
	leader.ProviderID, leader.ModelID, leader.ThinkingLevel = "global", "global-model", "medium"
	if err = s.UpsertEmployee(ctx, leader); err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateConversation(ctx, p.ID, "model scope")
	if err != nil {
		t.Fatal(err)
	}
	prior := &core.Task{ID: "root-default", ProjectID: p.ID, ConversationID: c.ID, AssignedEmployeeID: leader.ID, Mode: core.ModeLeader, Title: "before override"}
	if err = s.CreateTask(ctx, prior); err != nil {
		t.Fatal(err)
	}
	selected := core.ModelSelection{ProviderID: "chat", ModelID: "chat-model", ThinkingLevel: "high"}
	if _, err = s.UpdateConversationModel(ctx, c.ID, p.ID, leader.ID, 0, &selected); err != nil {
		t.Fatal(err)
	}
	task := &core.Task{ID: "root-selected", ProjectID: p.ID, ConversationID: c.ID, AssignedEmployeeID: leader.ID, Mode: core.ModeLeader, Title: "fixture"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	changed := core.ModelSelection{ProviderID: "next-chat", ModelID: "next-model", ThinkingLevel: "off"}
	if _, err = s.UpdateConversationModel(ctx, c.ID, p.ID, leader.ID, 1, &changed); err != nil {
		t.Fatal(err)
	}
	e := &Engine{store: s}
	resolved, err := e.resolveTaskEmployeeModel(ctx, p, leader, task)
	if err != nil || resolved.ProviderID != selected.ProviderID || resolved.ModelID != selected.ModelID || resolved.ThinkingLevel != selected.ThinkingLevel {
		t.Fatalf("running root changed: %+v %v", resolved, err)
	}
	priorModel, err := e.resolveTaskEmployeeModel(ctx, p, leader, prior)
	if err != nil || priorModel.ModelID != "global-model" {
		t.Fatalf("a pre-existing default task followed the new override: %+v %v", priorModel, err)
	}
	if resolved.ID != leader.ID || resolved.Role != leader.Role || resolved.Instructions != leader.Instructions || resolved.AutoCompact != leader.AutoCompact || resolved.CompactThreshold != leader.CompactThreshold {
		t.Fatal("model override changed the Leader's identity or preferences")
	}
	if leader.ModelID != "global-model" {
		t.Fatal("input Bot mutated")
	}
	current, err := e.resolveConversationEmployeeModel(ctx, p, leader, c.ID)
	if err != nil || current.ModelID != changed.ModelID {
		t.Fatalf("idle context selection: %+v %v", current, err)
	}
	member, _ := s.GetEmployee(ctx, "bot_frontend")
	member.ProviderID, member.ModelID = "worker", "worker-model"
	if err = s.UpsertEmployee(ctx, member); err != nil {
		t.Fatal(err)
	}
	child := &core.Task{ID: "member", ProjectID: p.ID, ParentID: task.ID, ConversationID: c.ID, AssignedEmployeeID: member.ID, Mode: core.ModeDirect, Title: "member"}
	if err = s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	resolved, err = e.resolveTaskEmployeeModel(ctx, p, member, child)
	if err != nil || resolved.ModelID != member.ModelID || resolved.ProviderID != member.ProviderID {
		t.Fatalf("member inherited chat Leader override: %+v %v", resolved, err)
	}
	if _, err = s.UpdateConversationModel(ctx, c.ID, p.ID, leader.ID, 2, nil); err != nil {
		t.Fatal(err)
	}
	current, err = e.resolveConversationEmployeeModel(ctx, p, leader, c.ID)
	if err != nil || current.ModelID != "global-model" {
		t.Fatalf("reset: %+v %v", current, err)
	}
	resolved, err = e.resolveTaskEmployeeModel(ctx, p, leader, task)
	if err != nil || resolved.ModelID != selected.ModelID {
		t.Fatalf("reset changed old task snapshot: %+v %v", resolved, err)
	}
}

func TestConversationModelFreezesFastAndRechecksThinking(t *testing.T) {
	ctx := t.Context()
	e, s := offlineEngine(t, nil)
	if err := os.MkdirAll(e.opts.AgentDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.opts.AgentDir, "models.json"), []byte(`{"providers":{"a":{"api":"openai-responses","models":[{"id":"gpt-test","reasoning":true,"thinkingLevelMap":{"off":null,"high":null}}]},"b":{"api":"openai-responses","models":[{"id":"gpt-test","reasoning":false}]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetProject(ctx, "proj_botsteam")
	emp, _ := s.GetEmployee(ctx, p.LeaderEmployeeID)
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel, emp.FastMode = "a", "gpt-test", "high", true
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	resolved, err := e.ResolveEmployeeModel(ctx, p, emp)
	if err != nil || resolved.ThinkingLevel != "medium" {
		t.Fatal(resolved, err)
	}
	for _, tc := range []struct {
		provider string
		fast     *bool
		want     bool
		thinking string
	}{{"a", nil, true, "medium"}, {"a", new(false), false, "medium"}, {"b", nil, false, "off"}, {"b", new(true), true, "off"}} {
		c, err := s.CreateConversation(ctx, p.ID, "scope")
		if err != nil {
			t.Fatal(err)
		}
		selection := core.ModelSelection{ProviderID: tc.provider, ModelID: emp.ModelID, ThinkingLevel: "high", FastMode: tc.fast}
		if _, err = s.UpdateConversationModel(ctx, c.ID, p.ID, emp.ID, 0, &selection); err != nil {
			t.Fatal(err)
		}
		task := &core.Task{ID: core.NewID("task"), ProjectID: p.ID, ConversationID: c.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeLeader, Title: "snapshot"}
		if err = s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		later := *emp
		later.FastMode = !tc.want
		later.ProviderID = tc.provider
		got, err := e.resolveTaskEmployeeModel(ctx, p, &later, task)
		if err != nil || got.FastMode != tc.want || got.ThinkingLevel != tc.thinking {
			t.Fatalf("%+v: %+v %v", tc, got, err)
		}
		idle, err := e.resolveConversationEmployeeModel(ctx, p, emp, c.ID)
		if err != nil || idle.FastMode != tc.want || idle.ThinkingLevel != tc.thinking {
			t.Fatalf("idle %+v: %+v %v", tc, idle, err)
		}
	}
}
