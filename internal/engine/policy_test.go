package engine

import (
	"strings"
	"testing"

	"botsteam/internal/core"
)

// The cacheable system prefix must be identical for every Bot and run; only the
// trailing role section may differ, and only with the Bot's own configuration.
func TestSystemPromptHasConstantPrefixAndRoleLast(t *testing.T) {
	a := systemPrompt(&core.Employee{Name: "A", Role: "frontend", TaskLevel: "junior", Instructions: "ROLE_A"}, false)
	b := systemPrompt(&core.Employee{Name: "B", Role: "backend", TaskLevel: "senior", Instructions: "ROLE_B"}, false)
	lead := systemPrompt(&core.Employee{Name: "L", Role: "leader", TaskLevel: "principal", Instructions: "ROLE_L"}, true)
	shared := basePolicy + knowledgePolicy
	if !strings.HasPrefix(a, shared+"=== Your role ===\n") || !strings.HasPrefix(b, shared+"=== Your role ===\n") {
		t.Fatal("worker system must be the shared constant policy followed by the role section")
	}
	if !strings.HasPrefix(lead, shared+leaderPolicy+"=== Your role ===\n") || strings.Contains(a, "=== Team Leader ===") {
		t.Fatal("leader policy must sit between the shared policy and the role, and only for the Leader")
	}
	if !strings.HasSuffix(a, "ROLE_A\n") || strings.Count(a, "Selected role:") != 1 {
		t.Fatal("role section must be last and appear once")
	}
	for _, fixed := range []string{basePolicy, knowledgePolicy, leaderPolicy, resumeInstruction, newTurnInstruction, memberTurnInstruction, reviewGateBrief} {
		if strings.Contains(fixed, "%") {
			t.Fatal("fixed policy must not contain format verbs or per-run placeholders")
		}
	}
	for _, rule := range []string{"same message as the tool call", "before delegating", "Put checkable outcomes in acceptance", "Never restate it"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatal("missing Leader conversation/brief rule:", rule)
		}
	}
}
