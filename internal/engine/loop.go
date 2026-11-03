package engine

import "strings"

// Only an exact final line is a status. Missing or malformed markers never
// count as success and consume the bounded round budget.
func loopStatus(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		text = strings.TrimSpace(text[i+1:])
	}
	switch text {
	case "LOOP_STATUS: COMPLETE":
		return "COMPLETE"
	case "LOOP_STATUS: CONTINUE":
		return "CONTINUE"
	case "LOOP_STATUS: BLOCKED":
		return "BLOCKED"
	default:
		return ""
	}
}
