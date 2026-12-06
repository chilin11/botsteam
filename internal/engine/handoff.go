package engine

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
)

// headlineMax bounds handoff.headline (runes); the store rejects longer values.
const headlineMax = 120

var (
	headlineImage   = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	headlineLink    = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	headlineMarker  = regexp.MustCompile(`^(?:[-*+•]\s+(?:\[[ xX]\]\s+)?|>\s?|\d+[.)]\s+)`)
	headlineVerdict = regexp.MustCompile(`^(APPROVE|CHANGES_REQUESTED)\b[\s:：.\-–—]*`)
)

// replyHeadline derives the one-sentence conclusion the team chat shows for a
// member. The operating policy asks members to open their final reply with it;
// a leading ESCALATION_REQUIRED: marker or review verdict comes first and the
// sentence follows it. Anything that is not a plain sentence (a heading, code,
// a table or a lead-in ending in a colon) yields "" so the UI falls back to the
// reply itself instead of showing a fragment.
func replyHeadline(reply string) string {
	var lines []string
	for _, line := range strings.Split(reply, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
			if len(lines) == 2 {
				break
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	candidate := lines[0]
	next := func() string {
		if len(lines) > 1 {
			return lines[1]
		}
		return ""
	}
	if rest, ok := strings.CutPrefix(candidate, escalationRequiredPrefix); ok {
		if candidate = strings.TrimSpace(rest); candidate == "" {
			candidate = next()
		}
	} else if bare := strings.Trim(candidate, "*_` "); headlineVerdict.MatchString(bare) {
		if candidate = strings.TrimSpace(headlineVerdict.ReplaceAllString(bare, "")); candidate == "" {
			candidate = next()
		}
	}
	return plainHeadline(candidate)
}

func plainHeadline(line string) string {
	if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") || strings.HasPrefix(line, "|") || strings.HasPrefix(line, "<") {
		return ""
	}
	line = headlineMarker.ReplaceAllString(line, "")
	line = headlineImage.ReplaceAllString(line, "")
	line = headlineLink.ReplaceAllString(line, "$1")
	line = strings.NewReplacer("**", "", "~~", "", "`", "").Replace(line)
	line = strings.Join(strings.Fields(line), " ")
	if line == "" || strings.HasSuffix(line, ":") || strings.HasSuffix(line, "：") {
		return ""
	}
	if utf8.RuneCountInString(line) > headlineMax {
		runes := []rune(line)
		line = strings.TrimSpace(string(runes[:headlineMax-1])) + "…"
	}
	return line
}

// BuildHandoff extracts or builds a versioned HandoffContract from a completed task's summary.
func BuildHandoff(taskID, employeeID, commitSHA, summary, apiSpec string, changedFiles []string, testEvidence, unresolved string, revision int) *core.HandoffContract {
	if revision <= 0 {
		revision = 1
	}
	return &core.HandoffContract{
		SourceTaskID:     taskID,
		SourceEmployeeID: employeeID,
		CommitSHA:        commitSHA,
		Summary:          summary,
		APISpec:          apiSpec,
		ChangedFiles:     changedFiles,
		TestEvidence:     testEvidence,
		UnresolvedIssues: unresolved,
		Revision:         revision,
		CreatedAt:        time.Now().UTC(),
	}
}
