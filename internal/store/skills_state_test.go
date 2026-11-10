package store

import (
	"context"
	"testing"

	"botsteam/internal/core"
)

func TestSkillSaveRequiresCurrentRevisionAndNeverClobbers(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	current := &core.Skill{ProjectID: "proj_botsteam", EmployeeID: "bot_backend_senior", Name: "cas-workflow", Description: "Safe reusable steps", Body: "original", Active: true}
	if err := s.SaveSkill(ctx, current); err != nil {
		t.Fatal(err)
	}
	stale := *current
	current.Body = "newer content"
	if err := s.SaveSkill(ctx, current); err != nil {
		t.Fatal(err)
	}
	stale.Body = "stale overwrite"
	if err := s.SaveSkill(ctx, &stale); err == nil {
		t.Fatal("stale revision overwrote the latest skill")
	}
	duplicate := &core.Skill{ProjectID: current.ProjectID, EmployeeID: current.EmployeeID, Name: current.Name, Description: "duplicate", Body: "duplicate overwrite", Active: true}
	if err := s.SaveSkill(ctx, duplicate); err == nil {
		t.Fatal("create-only duplicate overwrote existing skill")
	}
	got, err := s.GetSkill(ctx, current.ProjectID, current.EmployeeID, current.ID)
	if err != nil || got == nil || got.Body != "newer content" || got.Revision != 2 {
		t.Fatalf("current skill damaged: %+v %v", got, err)
	}
	first, err := s.GetSkillRevision(ctx, current.ID, 1)
	if err != nil || first.Body != "original" {
		t.Fatalf("original revision damaged: %+v %v", first, err)
	}
}
