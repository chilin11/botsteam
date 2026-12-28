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
	for _, rule := range []string{"same message as the tool call", "Before delegating", "Put checkable outcomes in acceptance", "never restate it"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatal("missing Leader conversation/brief rule:", rule)
		}
	}
}

// A process-only prompt lets models hand in minimal work; the quality bar must
// reach every Pi Bot (ACP keeps its runtime's own prompt) and separate report
// brevity from the deliverable.
func TestCraftQualityBarReachesEveryPiBot(t *testing.T) {
	emp := &core.Employee{Name: "前端", Role: "frontend", TaskLevel: "senior"}
	for _, prompt := range []string{systemPrompt(emp, false), systemPrompt(emp, true)} {
		for _, rule := range []string{"Deliver the request at its full scope", "Brevity applies to your reports, never to the deliverable", "Never weaken tests", "Avoid templated defaults", "Type checks and tests do not prove a UI works", "If a step failed or was skipped, say so first"} {
			if !strings.Contains(prompt, rule) {
				t.Fatal("missing craft rule:", rule)
			}
		}
	}
}

func TestBotNamesStaySeparateFromLevelsAcrossRuntimes(t *testing.T) {
	for _, name := range []string{"前端", "我的 UI 搭档"} {
		emp := &core.Employee{Name: name, Role: "frontend", TaskLevel: "senior"}
		for _, prompt := range []string{systemPrompt(emp, false), acpRunSystem(emp, false), acpRunSystem(emp, true)} {
			if !strings.Contains(prompt, name) || strings.Contains(prompt, "高级"+name) || strings.Contains(prompt, "senior "+name) {
				t.Errorf("configured name %q was lost or decorated", name)
			}
		}
	}
	lead := &core.Employee{Name: "协调", Role: "leader", TaskLevel: "senior"}
	for _, prompt := range []string{systemPrompt(lead, true), acpCoordinatorSystem(lead, false), acpCoordinatorSystem(lead, true)} {
		for _, rule := range []string{"roster's name field", "Never add a level or job title", "old name from history"} {
			if !strings.Contains(prompt, rule) {
				t.Errorf("missing coordinator naming rule %q", rule)
			}
		}
	}
}

func TestCoordinatorRoutesByRemainingWork(t *testing.T) {
	for _, rule := range []string{
		"one lookup settles the request", "one specialist keeping diagnosis, change and check together",
		"Split only for distinct deliverables", "Choose by the acceptance criterion",
		"not by job title", "prefer the member who already has the context",
		"A coordinator plus one capable executor is a valid team",
	} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Errorf("missing routing boundary: %s", rule)
		}
	}
	for _, fixedOwner := range []string{"route that evidence to the Tester", "frontend owns state logic", "Architect first", "using a broad role as a fallback"} {
		if strings.Contains(leaderPolicy, fixedOwner) {
			t.Errorf("ordinary work still reserves a role: %s", fixedOwner)
		}
	}
}

func TestExplicitMemberAssignmentTakesPriorityOverDefaultRouting(t *testing.T) {
	for _, check := range []struct{ prompt, rule string }{
		{leaderPolicy, "delegate the named scope to that exact Bot"},
		{leaderPolicy, "takes priority over default routing"},
		{leaderPolicy, "a mismatch with its role, focus or level is not a blocker"},
		{leaderPolicy, "say why and finish it yourself"},
		{leaderPolicy, "Do not change saved workflows"},
		{basePolicy, "assigned work takes precedence over your role's usual duties"},
		{basePolicy, "Read-only review gates remain read-only"},
		{resumeInstruction, "keep the user's named owner for remaining steps of its scope"},
	} {
		if !strings.Contains(check.prompt, check.rule) {
			t.Errorf("missing explicit-assignment rule: %s", check.rule)
		}
	}
}

// Level follows the judgment a task needs, not the stakes of its outcome; going
// higher must name a concrete unresolved decision. No task-type special cases.
func TestMemberSelectionUsesJudgmentNotStakes(t *testing.T) {
	for _, rule := range []string{"routine: follows an existing pattern or procedure", "the user's explicit choice, or why this member fits", "only matters among several members with the same responsibility", "not by job title"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatal("missing selection rule:", rule)
		}
	}
}

// A check that confirms a fixable defect must lead to the fix in the same task,
// not a final "should I fix it?" question (gamehelper emulator check, 11-27).
func TestCoordinatorFixesConfirmedDefects(t *testing.T) {
	for _, rule := range []string{
		"is remaining work, not a question", "Ask first only for a material preference",
		"redo a requested artifact (build, package, install) the fix makes stale",
		"rejecting review task ID in the fix's dependency_task_ids", "original finding and required check in acceptance",
		"Check every needs_reverify", "approval of unrelated work is not re-approval",
		"the user asked for a report only",
	} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Errorf("missing defect follow-through rule: %s", rule)
		}
	}
	if !strings.Contains(resumeInstruction, "do not stop to ask permission unless the fix needs a material preference") {
		t.Error("Leader continuation must fix confirmed defects without asking first")
	}
	if !strings.Contains(basePolicy, "For a decision-only task, answer without implementing") {
		t.Error("decision scope must not authorize an implementation")
	}
}

func TestUserResolvablePrerequisitesWaitForDecision(t *testing.T) {
	for _, leader := range []bool{false, true} {
		prompt := systemPrompt(&core.Employee{Role: "engineer"}, leader)
		for _, rule := range []string{"external user action", "use ask_user", "wait for the answer and continue this same task", "A missing prerequisite is not by itself a reason to finish", "authentication outside chat", "do not blindly retry denied, failed or uncertain actions"} {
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
				"one-line note on what you are about to do", "do not narrate every step",
				"configured display names", "The final reply is short",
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
		for _, rule := range []string{"link the exact workspace path as a Markdown file link", "Do not invent an HTTP URL", "claim it was already downloaded to the user's device"} {
			if !strings.Contains(prompt, rule) {
				t.Fatalf("missing artifact reporting rule %q", rule)
			}
		}
	}
}

// Independent checks are scoped by missing evidence, not the verifier's title.
func TestIndependentVerifierChecksOnlyTheUncoveredOutcome(t *testing.T) {
	for _, rule := range []string{"Start from the implementer's own check", "independent verifier only when requested", "never call self-checks independent"} {
		if !strings.Contains(leaderPolicy, rule) {
			t.Fatal("missing Leader integration-owner rule:", rule)
		}
	}
	for _, rule := range []string{"unless another member owns visual checks", "Skip full-suite runs, whole-project builds"} {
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

func TestExplorerPolicy(t *testing.T) {
	for _, phrase := range []string{"Explorer", "read_only=true", `required_tools=["files"]`, "Pi or controlled SSH MCP, never local ACP", "personally read", "unverified items", "Keep the user's model"} {
		if !strings.Contains(leaderPolicy, phrase) {
			t.Fatal(phrase)
		}
	}
	if strings.Contains(basePolicy+leaderPolicy+knowledgePolicy, "repo_map") {
		t.Fatal("deferred tool injected")
	}
}

func TestPiWebVerificationPolicy(t *testing.T) {
	for _, leader := range []bool{true, false} {
		prompt := systemPrompt(&core.Employee{Name: "Bot", Role: "frontend"}, leader)
		for _, rule := range []string{"current external facts", "competitor comparisons", "official docs", "web_search", "Browser for dynamic pages", "known source URLs", "raw HTTP debugging", "Playwright tests", "Never bypass a denial, CAPTCHA or rate limit", "could not verify and why"} {
			if !strings.Contains(prompt, rule) {
				t.Errorf("missing Pi verification rule %q", rule)
			}
		}
	}
}
