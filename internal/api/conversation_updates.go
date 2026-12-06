package api

import "strings"

// Project rail, shared workspace and inbox invalidations. Per-token output,
// reasoning and tool arguments from other conversations never reach the wire.
func invalidatesProjectView(kind string) bool {
	return strings.HasPrefix(kind, "task_") || strings.HasPrefix(kind, "permission_") || strings.HasPrefix(kind, "question_") || strings.HasPrefix(kind, "remote_") || kind == "team_plan" || kind == "run_starting" || kind == "dispatch_paused" || kind == "tool_execution_end"
}
