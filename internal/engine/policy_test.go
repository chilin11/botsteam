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
	if !strings.HasPrefix(lead, shared+leaderPolicy+"=== Your role ===\n") || strings.Contains(a, "=== Team coordination ===") {
		t.Fatal("leader policy must sit between the shared policy and the role, and only for the Leader")
	}
	if !strings.HasSuffix(a, "ROLE_A\n") || strings.Count(a, "Selected role:") != 1 {
		t.Fatal("role section must be last and appear once")
	}
	if strings.Contains(lead, "Team Leader") || !strings.Contains(lead, "Selected role: L\nFunction: coordinator") {
		t.Fatal("routing keys must not set the public title")
	}
	if !strings.Contains(systemPrompt(&core.Employee{Name: "Leader", Role: "backend"}, false), "Selected role: Leader\nFunction: backend") {
		t.Fatal("an explicitly configured display name was rewritten")
	}
	for _, fixed := range []string{basePolicy, knowledgePolicy, leaderPolicy, resumeInstruction, newTurnInstruction, memberTurnInstruction, reviewGateBrief} {
		if strings.Contains(fixed, "%") {
			t.Fatal("fixed policy must not contain format verbs or per-run placeholders")
		}
	}
	for _, rule := range []string{"same message as the tool call", "before delegating", "Put checkable outcomes in acceptance", "Never restate it", "general-purpose worker. Do everyday and small work yourself", "it must buy parallelism, specialty or focus"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatal("missing Leader conversation/brief rule:", rule)
		}
	}
}

// Level follows the judgment a task needs, not the stakes of its outcome; going
// higher must name a concrete unresolved decision. No task-type special cases.
func TestMemberSelectionUsesJudgmentNotStakes(t *testing.T) {
	for _, rule := range []string{"routine: follows an existing contract, pattern or procedure, even builds or releases", "naming the responsibility it matches", "matters only among several members with the same responsibility", "Custom members with a specific focus beat the default ones"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatal("missing selection rule:", rule)
		}
	}
}

func TestUserResolvablePrerequisitesWaitForDecision(t *testing.T) {
	for _, leader := range []bool{false, true} {
		prompt := systemPrompt(&core.Employee{Role: "engineer"}, leader)
		for _, rule := range []string{"external user action", "use ask_user", "wait for the answer and continue this same task", "A missing prerequisite is not by itself a reason to finish", "authentication outside chat", "Do not blindly retry denied, failed or uncertain actions"} {
			if !strings.Contains(prompt, rule) {
				t.Fatal("missing user-resolvable blocker rule:", rule)
			}
		}
		if strings.Contains(prompt, "stop and report it instead") {
			t.Fatal("prerequisite rule must not override the interactive decision path")
		}
	}
	if !strings.Contains(resumeInstruction, "use ask_user and wait in this same task") {
		t.Fatal("Leader continuation must keep user-resolvable blockers interactive")
	}
}

func TestVisibleProgressPolicyAppliesToEveryBot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		role   string
		leader bool
	}{
		{"leader", "leader", true},
		{"member", "backend", false},
		{"direct", "engineer", false},
		{"reviewer", "reviewer", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompt := systemPrompt(&core.Employee{Name: tc.name, Role: tc.role}, tc.leader)
			for _, rule := range []string{
				"Before your first tool call", "same assistant message as that tool call",
				"opening and delivery are normally enough", "No checkpoint for tool batches",
				"each distinct update its own paragraph", "configured display names",
				"The final response is compact",
			} {
				if !strings.Contains(prompt, rule) {
					t.Fatalf("missing shared progress rule %q", rule)
				}
			}
			if strings.Contains(prompt, "If one phase spans several tool batches") {
				t.Fatal("tool batch count must not trigger extra narration")
			}
		})
	}
}

func TestArtifactReportingUsesDirectWorkspaceLinks(t *testing.T) {
	for _, leader := range []bool{false, true} {
		prompt := systemPrompt(&core.Employee{Role: "engineer"}, leader)
		for _, rule := range []string{"include a Markdown file link to the exact workspace artifact path", "Do not provide only an scp command", "or invent an HTTP download URL", "do not claim a file has already been downloaded to the user's device"} {
			if !strings.Contains(prompt, rule) {
				t.Fatalf("missing artifact reporting rule %q", rule)
			}
		}
	}
}

// With a pipeline, one qa task owns end-to-end and browser checks; every other
// member checks only its own files instead of repeating global/visual checks.
func TestQAOwnsIntegrationChecksSoMembersTestOnlyTheirPart(t *testing.T) {
	for _, rule := range []string{"Choose verification by the uncovered acceptance criterion", "If that covers the outcome, do not add qa", "exact gap and expected observation", "do not call self-checks independent", "a qa check that needs the implementation (below) is the one exception"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatal("missing Leader integration-owner rule:", rule)
		}
	}
	for _, rule := range []string{"leave browser and visual checks to that owner", "no browser, end-to-end or whole-project checks"} {
		if !strings.Contains(basePolicy, rule) {
			t.Fatal("missing member check-scope rule:", rule)
		}
	}
}

// Review comes after tests: it checks that evidence covers acceptance and risky
// paths and asks for a missing check instead of running a test sweep itself.
func TestReviewGateAuditsEvidenceCoverage(t *testing.T) {
	for _, rule := range []string{"including a qa delivery when present", "covers the acceptance criteria and the risky paths", "return CHANGES_REQUESTED naming the missing check instead of running a test sweep yourself"} {
		if !strings.Contains(reviewGateBrief, rule) {
			t.Fatal("missing review evidence rule:", rule)
		}
	}
}
