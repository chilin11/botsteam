package engine

import "strings"

// A failed tool can return private data instead of an exception. Persist only
// fixed categories; neither exception text nor model-supplied field names.
func toolFailureCode(tool, msg string) string {
	if strings.HasPrefix(tool, "memory_") {
		switch {
		case strings.HasPrefix(msg, "invalid_input: revision_pair_required."):
			return "revision_pair_required"
		case strings.HasPrefix(msg, "invalid_input: "):
			return "invalid_arguments"
		case strings.HasPrefix(msg, "conflict: "):
			return "conflict"
		case strings.HasPrefix(msg, "denied: "):
			return "permission_denied"
		}
		return "unclassified"
	}
	switch msg {
	case "permission denied", "Permission denied", "tool category is disabled for this role", "Tool disabled for read-only review gate", "Tool disabled during planning":
		return "permission_denied"
	case "an exact regular project file is required", "allowed project file required", "protected or non-local path", "symbolic links are not exposed by the file API", "application data is protected", "use the exact project-relative or absolute file path", "BrowserPreview requires one allowed relative project path", "preview requires an existing regular project file <=8 MiB", "invalid search request: path does not exist", "cannot read regular UTF-8 file (512 KiB maximum)":
		return "file_unavailable"
	case "file changed during operation; inspect before retrying", "file changed since edit snapshot; inspect before retrying", "project root changed":
		return "conflict"
	case "Run log unavailable", "run log unavailable":
		return "log_unavailable"
	case "only a declared and completed upstream delivery can be read here", "reply_only requires the same conversation", "reply_only requires the project coordinator", "cannot inspect task from another project":
		return "task_scope"
	case "task not found; use an exact task_id from this conversation, not a plan key or run ID":
		return "task_not_found"
	case "Browser input contains fields for another action", "tool arguments exceed 32KB", "tool arguments must be an object", "task_id required", "invalid question_after_event_id", "invalid reply_offset or reply_limit (maximum 8000 characters)", "invalid search arguments", "invalid web search arguments", "web search requires a public query of 1–300 characters and a limit of 1–8", "An explicit file path is required", "At least one edit is required":
		return "invalid_arguments"
	case "search timed out; narrow path, glob or pattern", "BrowserPreview navigation timed out; completion unknown", "context deadline exceeded":
		return "timeout"
	case "context canceled", "BrowserPreview navigation canceled; completion unknown":
		return "cancelled"
	case "BrowserPreview navigation: Browser host could not complete the action; no successful operation is confirmed", "BrowserPreview navigation unconfirmed: missing successful navigation acknowledgement", "BrowserPreview navigation unconfirmed: invalid command or host response":
		return "preview_unconfirmed"
	case "Browser host is not online; open the Electron app and retry", "BrowserPreview dispatch: Browser host is not online; open the Electron app and retry":
		return "browser_offline"
	}
	switch {
	case strings.HasPrefix(msg, "invalid_arguments (offset_only_for_logs)"), strings.HasPrefix(msg, "invalid_arguments (filters_only_for_files)"):
		return "search_options"
	case strings.HasPrefix(msg, "invalid_arguments ("), strings.HasPrefix(msg, "invalid search request:"), strings.HasPrefix(msg, "Validation failed for tool "):
		return "invalid_arguments"
	case strings.HasPrefix(msg, "reply_offset exceeds reply length"):
		return "invalid_offset"
	case strings.HasPrefix(msg, "ENOENT:"), strings.HasPrefix(msg, "Offset ") && strings.Contains(msg, "beyond end of file"):
		return "file_unavailable"
	case strings.HasPrefix(msg, "Could not find the exact text"), strings.HasPrefix(msg, "Found ") && strings.Contains(msg, " occurrences of the text"):
		return "edit_mismatch"
	}
	if tool == "web_search" || tool == "web_fetch" {
		switch {
		case strings.HasPrefix(msg, "web_fetch requires"):
			return "invalid_arguments"
		case strings.Contains(msg, "is rate limiting "):
			return "rate_limited"
		case strings.Contains(msg, "API key"), strings.Contains(msg, "Settings > Providers"):
			return "search_config"
		case strings.HasSuffix(msg, "request timed out"):
			return "timeout"
		case strings.HasSuffix(msg, "request canceled"):
			return "cancelled"
		case strings.HasSuffix(msg, "network transport failed"):
			return "network"
		case strings.HasPrefix(msg, "Keenable could not read"), strings.HasSuffix(msg, "temporarily unavailable"), strings.HasSuffix(msg, "invalid search response"):
			return "search_provider"
		}
	}
	if tool == "codemode" {
		switch {
		case strings.Contains(msg, "SyntaxError:"), strings.Contains(msg, "ReferenceError:"), strings.Contains(msg, "TypeError:"):
			return "script_error"
		case strings.Contains(msg, "cannot run inside codemode"), strings.Contains(msg, "is not enabled for this Bot"):
			return "script_restricted"
		}
		return "script_failed"
	}
	if (tool == "delegate_tasks" || tool == "delegate_task") && (strings.Contains(msg, "dependency") || strings.Contains(msg, "dependencies")) {
		return "invalid_dependency"
	}
	if tool == "apply_patch" {
		switch {
		case strings.Contains(msg, "version"), strings.Contains(msg, "changed"), strings.Contains(msg, "conflict"):
			return "conflict"
		case strings.Contains(msg, "patch"), strings.Contains(msg, "hunk"), strings.Contains(msg, "invalid"):
			return "invalid_arguments"
		}
	}
	if tool == "code_query" || tool == "code_context" || tool == "read_batch" || tool == "git_inspect" || tool == "test_impact" {
		switch {
		case strings.Contains(msg, "unavailable"), strings.Contains(msg, "not supported"):
			return "tool_unavailable"
		case strings.Contains(msg, "invalid"), strings.Contains(msg, "unsupported"):
			return "invalid_arguments"
		}
	}
	return "unclassified"
}
