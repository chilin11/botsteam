package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestSkillCatalogAndExplicitInvocationReachThePrompt(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	e := &Engine{store: s}
	project, _ := s.GetProject(ctx, "proj_botsteam")
	project.RootPath = t.TempDir()
	emp, _ := s.GetEmployee(ctx, "bot_frontend")
	plain := &core.Task{ID: "t-plain", ProjectID: project.ID, Title: "hello", Description: "hello"}
	// No custom skills: no catalog at all (Agent Skills: omit an empty list).
	p, _, _, err := e.assemble(ctx, plain, project, emp, project.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.full, "available_skills") || p.skills.sha != "" {
		t.Fatalf("empty catalog must be omitted: %s", p.full)
	}
	skill := &core.Skill{ProjectID: project.ID, Name: "release-check", Description: "Pre-release checklist", Body: "STEP-ONE then STEP-TWO", Active: true}
	if err = s.SaveSkill(ctx, skill); err != nil {
		t.Fatal(err)
	}
	p, _, _, err = e.assemble(ctx, plain, project, emp, project.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.full, `"available_skills":[{`) || !strings.Contains(p.full, "release-check") || strings.Contains(p.full, "STEP-ONE") {
		t.Fatalf("catalog must list names/descriptions only: %s", p.full)
	}
	invoke := &core.Task{ID: "t-invoke", ProjectID: project.ID, Title: "/release-check v2", Description: "/release-check v2 today"}
	p, _, _, err = e.assemble(ctx, invoke, project, emp, project.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.full, `"invoked_skill"`) || !strings.Contains(p.full, "STEP-ONE then STEP-TWO") {
		t.Fatalf("explicit /skill must carry its instructions: %s", p.full)
	}
	unknown := &core.Task{ID: "t-unknown", ProjectID: project.ID, Title: "/nope", Description: "/nope"}
	if p2, _, _, _ := e.assemble(ctx, unknown, project, emp, project.RootPath); strings.Contains(p2.full, "invoked_skill") {
		t.Fatal("unknown /name must not invoke anything")
	}
	// Continuing turns resend the catalog only when it changed, and always the invocation.
	same := newTurnPrompt(invoke, p, nil, "", nil, sessionMarker{SkillsSHA: p.skills.sha})
	if strings.Contains(same, "available_skills") || !strings.Contains(same, "STEP-ONE") {
		t.Fatalf("unchanged catalog resent or invocation lost: %s", same)
	}
	if changed := newTurnPrompt(plain, p, nil, "", nil, sessionMarker{SkillsSHA: "old"}); !strings.Contains(changed, `"available_skills":[{`) {
		t.Fatalf("changed catalog not resent: %s", changed)
	}
	if err = s.DeleteSkill(ctx, skill.ID, skill.Revision); err != nil {
		t.Fatal(err)
	}
	p, _, _, _ = e.assemble(ctx, plain, project, emp, project.RootPath)
	revoked := newTurnPrompt(plain, p, nil, "", nil, sessionMarker{SkillsSHA: "old"})
	if !strings.Contains(revoked, `"available_skills":[]`) || !strings.Contains(revoked, "No custom skills") {
		t.Fatalf("removed catalog must be revoked: %s", revoked)
	}
}
