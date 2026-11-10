package engine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestRuntimeSkillUpdatesRequireRevisionAndPreserveDisabledState(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	save := func(name, body string, revision int) (any, error) {
		args := map[string]any{"name": name, "description": "Reusable fixture workflow", "body": body}
		if revision > 0 {
			args["expected_revision"] = revision
		}
		raw, _ := json.Marshal(args)
		return e.RuntimeTool(ctx, task.ID, "skill_save", raw)
	}
	result, err := save("versioned-workflow", "original", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := result.(map[string]any)["id"].(string)
	if _, err := save("versioned-workflow", "duplicate", 0); !errors.Is(err, store.ErrSkillConflict) {
		t.Fatalf("same name without revision was accepted: %v", err)
	}
	if _, err := save("versioned-workflow", "newer", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := save("versioned-workflow", "stale", 1); !errors.Is(err, store.ErrSkillConflict) {
		t.Fatalf("stale revision was accepted: %v", err)
	}
	got, err := s.GetSkill(ctx, task.ProjectID, task.AssignedEmployeeID, id)
	if err != nil || got.Body != "newer" || got.Revision != 2 {
		t.Fatalf("runtime CAS failed: %+v %v", got, err)
	}
	// The legitimate internal management path can explicitly disable a skill.
	got.Active = false
	if err := s.SaveSkill(ctx, got); err != nil {
		t.Fatal(err)
	}
	result, err = save("versioned-workflow", "updated but still disabled", got.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if result.(map[string]any)["active"] != false {
		t.Fatal("runtime save re-enabled disabled skill")
	}
	raw, _ := json.Marshal(map[string]any{"id": id})
	if _, err := e.RuntimeTool(ctx, task.ID, "skill_read", raw); err == nil {
		t.Fatal("disabled skill became readable")
	}
	if listed, err := s.SearchSkills(ctx, task.ProjectID, task.AssignedEmployeeID, "versioned"); err != nil || len(listed) != 0 {
		t.Fatalf("disabled skill became discoverable: %+v %v", listed, err)
	}
	foreign := &core.Skill{ProjectID: task.ProjectID, EmployeeID: "bot_frontend", Name: "foreign-workflow", Description: "foreign fixture", Body: "foreign body", Active: true}
	if err := s.SaveSkill(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(map[string]any{"id": foreign.ID})
	if _, err := e.RuntimeTool(ctx, task.ID, "skill_read", raw); err == nil {
		t.Fatal("new management detail weakened runtime owner checks")
	}
	spoof := json.RawMessage(`{"name":"spoof","description":"fixture","body":"fixture","employee_id":"bot_frontend"}`)
	if _, err := e.RuntimeTool(ctx, task.ID, "skill_save", spoof); err == nil {
		t.Fatal("runtime accepted spoofed owner")
	}
}
