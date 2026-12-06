package engine

import (
	"strings"
	"testing"

	"botsteam/internal/store"
)

// ACP gets Pi's skill catalog on a fresh native session or when it changed,
// and an explicitly invoked /skill every time.
func TestACPSkillsBriefFollowsCatalogChanges(t *testing.T) {
	skills := skillContext{catalog: []store.SkillMetadata{{ID: "s1", Name: "release-notes", Description: "Write release notes"}}, note: skillCatalogNote, sha: "abc"}
	fresh := acpSkillsBrief(skills, sessionPlan{kind: sessionFresh}, false)
	if !strings.Contains(fresh, "release-notes") || !strings.Contains(fresh, "skill_read") {
		t.Fatalf("fresh session lacks catalog: %q", fresh)
	}
	same := sessionPlan{kind: sessionNewTurn}
	same.marker.SkillsSHA = "abc"
	if got := acpSkillsBrief(skills, same, false); got != "" {
		t.Fatalf("unchanged catalog resent: %q", got)
	}
	changed := same
	changed.marker.SkillsSHA = "old"
	if got := acpSkillsBrief(skills, changed, false); !strings.Contains(got, "release-notes") {
		t.Fatalf("changed catalog not resent: %q", got)
	}
	if got := acpSkillsBrief(skillContext{}, same, false); !strings.Contains(got, "No custom skills") {
		t.Fatalf("removed catalog not revoked: %q", got)
	}
	if acpSkillsBrief(skills, sessionPlan{kind: sessionFresh}, true) != "" {
		t.Fatal("coordinator packet already carries the catalog")
	}
	skills.invoked = &invokedSkill{Name: "release-notes", Instructions: "Use the changelog", Note: skillInvokedNote}
	if got := acpSkillsBrief(skills, same, false); !strings.Contains(got, "Use the changelog") || strings.Contains(got, "Available skills") {
		t.Fatalf("invoked skill = %q", got)
	}
}
