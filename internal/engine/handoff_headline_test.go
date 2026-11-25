package engine

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReplyHeadline(t *testing.T) {
	for _, tc := range []struct{ name, reply, want string }{
		{"plain first line", "已加 max_rows 校验，超限返回 422。\n\n## 改动\n- api/orders.go", "已加 max_rows 校验，超限返回 422。"},
		{"leading blank lines and inline markup", "\n\n  **Added** the `max_rows` check to [orders](api/orders.go).\nDetails…", "Added the max_rows check to orders."},
		{"list marker", "- Fixed the race in the run pump.\n", "Fixed the race in the run pump."},
		{"review verdict then sentence", "APPROVE\nNo defects in the delivered changes.\n- checks: none", "No defects in the delivered changes."},
		{"bold verdict", "**CHANGES_REQUESTED**\n\nOrders page ignores the 422 error.", "Orders page ignores the 422 error."},
		{"verdict with reason on the same line", "CHANGES_REQUESTED: the migration drops data.", "the migration drops data."},
		{"escalation", "ESCALATION_REQUIRED: cannot decide the lock order between store and engine.\nTried…", "cannot decide the lock order between store and engine."},
		{"heading is not a conclusion", "# Summary\nDone.", ""},
		{"lead-in is not a conclusion", "Here is what I changed:\n- a.go", ""},
		{"code fence", "```go\nx := 1\n```", ""},
		{"table", "| file | change |\n|---|---|", ""},
		{"empty", "  \n\n", ""},
		{"identifiers keep underscores", "Renamed __init__ handling in loader.py.", "Renamed __init__ handling in loader.py."},
	} {
		if got := replyHeadline(tc.reply); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
	long := replyHeadline(strings.Repeat("长", 300))
	if utf8.RuneCountInString(long) != headlineMax || !strings.HasSuffix(long, "…") {
		t.Fatalf("long headline not bounded: %d runes", utf8.RuneCountInString(long))
	}
}

// The prompt contract that makes headlines reliable: members open with one
// plain sentence, the review gate puts it after the verdict, and the Leader
// does not recap members the team chat already shows.
func TestHeadlinePolicyContract(t *testing.T) {
	for _, rule := range []string{
		"Your final reply has two readers",
		"first plain sentence in the user's language (no Markdown, heading or label; at most 120 characters) is all the main chat shows",
		"Everything after it is the handoff for the coordinator and dependent steps",
		"after ESCALATION_REQUIRED: that sentence names the unresolved decision on the same line; after a review verdict line it goes on the next line",
	} {
		if !strings.Contains(basePolicy, rule) {
			t.Fatalf("member policy lost %q", rule)
		}
	}
	if !strings.Contains(reviewGateBrief, "first line exactly APPROVE or CHANGES_REQUESTED; second line one plain sentence with the overall finding") {
		t.Fatal("review gate lost its headline line")
	}
	if !strings.Contains(leaderPolicy, "Do not recap members one by one, repeat their conclusions or list every changed file; keep it to a few short lines") {
		t.Fatal("leader policy lost the no-recap rule")
	}
	if strings.Contains(basePolicy+leaderPolicy, "team block") {
		t.Fatal("policy must describe the stable contract, not a UI component")
	}
}
