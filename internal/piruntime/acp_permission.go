package piruntime

// ACPPermissionHint maps host-side denial codes to safe user-facing text.
// Do not return raw authorization response bodies, tool arguments or paths.
func ACPPermissionHint(code string) string {
	switch code {
	case "path":
		return "BotsTeam blocked a file outside the permitted workspace or a protected path."
	case "symlink":
		return "BotsTeam blocked a symbolic link. Use a regular file inside the project workspace."
	case "disabled":
		return "BotsTeam denied this tool because its category is disabled for the Bot."
	case "denied":
		return "BotsTeam did not approve the tool. Check the project's permission mode and this run's approvals."
	case "not_once":
		return "Antigravity did not offer one-time permission for this tool; BotsTeam did not grant permanent access."
	case "unavailable":
		return "BotsTeam could not verify this tool's permission. Check the runtime connection."
	}
	return ""
}
