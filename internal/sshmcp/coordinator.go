package sshmcp

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

//go:generate node generate_coordinator.mjs
//go:embed coordinator_tools.json
var catalogJSON []byte

const CoordinatorServerName = "botsteam-coordinator"

// MemberServerName serves every non-coordinator ACP Run the same BotsTeam
// knowledge tools a Pi Bot has: upstream delivery reads, long-term memory,
// saved skills and project history. One fixed catalog keeps agy's system
// prompt identical across Runs (prompt cache).
const MemberServerName = "botsteam-tools"
const DeliveryTool = "task_result"

type coordinatorCatalog struct{ member, readOnly bool }

func memberReadTool(name string) bool {
	switch name {
	case DeliveryTool, "task_history", "memory_list", "memory_search", "skill_list", "skill_read":
		return true
	}
	return false
}

// One generated declaration drives discovery, validation, settings and hooks.
// Role metadata is private to the host; only the MCP tool goes on the wire.
var coordinatorTools, memberTools, memberToolNames, coordinatorSchemas = loadCatalog()

func loadCatalog() ([]json.RawMessage, []json.RawMessage, []string, map[string]*argumentSchema) {
	var entries []struct {
		Role string
		Tool json.RawMessage
	}
	if err := json.Unmarshal(catalogJSON, &entries); err != nil {
		panic(err)
	}
	var all, members []json.RawMessage
	var names []string
	schemas := make(map[string]*argumentSchema, len(entries))
	for _, entry := range entries {
		var tool struct {
			Name        string
			InputSchema *argumentSchema
		}
		if json.Unmarshal(entry.Tool, &tool) != nil || tool.Name == "" || tool.InputSchema == nil || schemas[tool.Name] != nil {
			panic("invalid or duplicate MCP tool: " + tool.Name)
		}
		switch entry.Role {
		case "shared":
			members = append(members, entry.Tool)
			names = append(names, tool.Name)
		case "leader":
		default:
			panic("unknown MCP role for " + tool.Name)
		}
		all = append(all, entry.Tool)
		schemas[tool.Name] = tool.InputSchema
	}
	return all, members, names, schemas
}

// MemberToolNames lists the member catalog in its advertised order.
func MemberToolNames() []string { return slices.Clone(memberToolNames) }

func MemberTool(name string) bool { return slices.Contains(memberToolNames, name) }

func (c coordinatorCatalog) serverName() string {
	if c.member {
		return MemberServerName
	}
	return CoordinatorServerName
}
func (c coordinatorCatalog) tools() any {
	if c.member && c.readOnly {
		var tools []json.RawMessage
		for i, name := range memberToolNames {
			if memberReadTool(name) {
				tools = append(tools, memberTools[i])
			}
		}
		return tools
	}
	if c.member {
		return memberTools
	}
	return coordinatorTools
}

func CoordinatorToolNames() []string { return slices.Sorted(maps.Keys(coordinatorSchemas)) }

func CoordinatorTool(name string) bool { return coordinatorSchemas[name] != nil }

type argumentSchema struct {
	Type, Pattern                            string
	Properties                               map[string]*argumentSchema
	Required, Enum                           []string
	Items                                    *argumentSchema
	MinItems, MaxItems, MinLength, MaxLength int
	Minimum, Maximum                         *int64
}

// Match before dispatch, including exact field case and duplicate checks. The
// engine remains responsible for semantic validation, revision and authorization.
func (s *argumentSchema) accepts(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false
	}
	switch s.Type {
	case "object":
		keys := make([]string, 0, len(s.Properties))
		for key := range s.Properties {
			keys = append(keys, key)
		}
		fields, ok := objectFields(raw, keys...)
		if !ok {
			return false
		}
		for _, key := range s.Required {
			if fields[key] == nil {
				return false
			}
		}
		for key, field := range fields {
			if !s.Properties[key].accepts(field) {
				return false
			}
		}
		return true
	case "array":
		var values []json.RawMessage
		if json.Unmarshal(raw, &values) != nil || len(values) < s.MinItems || (s.MaxItems > 0 && len(values) > s.MaxItems) {
			return false
		}
		for _, v := range values {
			if !s.Items.accepts(v) {
				return false
			}
		}
		return true
	case "string":
		var v string
		if json.Unmarshal(raw, &v) != nil {
			return false
		}
		if s.Pattern != "" {
			if match, err := regexp.MatchString(s.Pattern, v); err != nil || !match {
				return false
			}
		}
		n := utf8.RuneCountInString(v)
		return n >= s.MinLength && (s.MaxLength == 0 || n <= s.MaxLength) && (s.Enum == nil || slices.Contains(s.Enum, v))
	case "integer":
		var n int64
		return json.Unmarshal(raw, &n) == nil && (s.Minimum == nil || n >= *s.Minimum) && (s.Maximum == nil || n <= *s.Maximum)
	case "boolean":
		return bytes.Equal(raw, []byte("true")) || bytes.Equal(raw, []byte("false"))
	}
	return false
}

func (c coordinatorCatalog) invoke(ctx context.Context, id json.RawMessage, name string, raw json.RawMessage, call toolCall) []byte {
	if c.member && (!MemberTool(name) || c.readOnly && !memberReadTool(name)) {
		return toolResult(id, true, "Unknown BotsTeam tool")
	}
	schema := coordinatorSchemas[name]
	if schema == nil {
		return toolResult(id, true, "Unknown coordinator tool")
	}
	if raw == nil {
		raw = json.RawMessage(`{}`)
	}
	if len(raw) > 32<<10 || !schema.accepts(raw) {
		if name == DeliveryTool {
			return toolResult(id, true, taskResultArguments)
		}
		if name == "memory_save" && len(raw) <= 32<<10 {
			// Preserve actionable diagnostics even when the generated schema
			// rejects these fields before a store call.
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &fields) == nil {
				if tier, ok := fields["pin_tier"]; ok && !schema.Properties["pin_tier"].accepts(tier) {
					return memoryProblem(id, "invalid_input", "invalid_pin_tier")
				}
				if summary, ok := fields["summary"]; ok && !schema.Properties["summary"].accepts(summary) {
					if len(summary) > 0 && summary[0] == '"' {
						return memoryProblem(id, "invalid_input", "summary_too_long")
					}
					return memoryProblem(id, "invalid_input", "summary_invalid")
				}
			}
		}
		return toolResult(id, true, "Invalid tool arguments; use its advertised schema")
	}
	if ctx.Err() != nil {
		return toolResult(id, true, "Coordinator call cancelled")
	}
	value, err := call(ctx, name, raw)
	if err != nil && (name == "memory_save" || name == "memory_forget") {
		var conflict interface{ MemoryConflictReason() string }
		if errors.As(err, &conflict) {
			switch reason := conflict.MemoryConflictReason(); reason {
			case "revision_mismatch", "core_limit", "employee_core_limit", "duplicate_target", "inactive":
				return memoryProblem(id, "conflict", reason)
			}
		}
		var input interface{ MemoryInputReason() string }
		if errors.As(err, &input) {
			switch reason := input.MemoryInputReason(); reason {
			case "summary_invalid", "summary_too_long", "summary_sync_required", "invalid_pin_tier", "invalid_pin_transition", "possible_credential", "invalid_scope", "invalid_request", "revision_pair_required":
				return memoryProblem(id, "invalid_input", reason)
			}
		}
	}
	if err != nil && c.member {
		return toolResult(id, true, memberProblem(err))
	}
	if err != nil {
		return toolResult(id, true, coordinatorProblem(name, err))
	}
	// Trusted RuntimeTool results include ordinary structs with time.Time and
	// RawMessage fields; preserve exactly the JSON shape of the native Pi tool.
	payload, err := json.Marshal(value)
	if err != nil || len(payload) > maxPayload {
		if name == DeliveryTool {
			return toolResult(id, true, "Result too large. Request reply_only=true from offset 0 and follow only positive next_reply_offset values.")
		}
		return toolResult(id, true, "Unsupported or oversized coordinator result")
	}
	return toolResult(id, false, string(payload))
}

// Only fixed reasons from the switches above, never err.Error() or input.
func memoryProblem(id json.RawMessage, code, reason string) []byte {
	problem := map[string]any{"ok": false, "code": code, "reason": reason}
	switch reason {
	case "summary_invalid":
		problem["hint"] = "Use one single-line sentence without semicolons (; or ；), or clear summary with an empty string."
	case "summary_too_long":
		problem["hint"] = "Shorten summary to at most 120 Unicode characters."
	case "revision_pair_required":
		problem["hint"] = "For new records omit replaces_id and expected_revision; edits require both and a positive revision."
	case "employee_core_limit":
		problem["hint"] = "Free a slot in that tier first; do not automatically evict another entry."
	case "summary_sync_required":
		problem["hint"] = "Update or clear the summary, or recheck it before setting summary_confirmed."
	}
	raw, _ := json.Marshal(problem)
	return toolResult(id, true, string(raw))
}

const taskResultArguments = "Use task_id (nonempty string), optional reply_only (boolean), reply_limit (integer 0–8000; 0 defaults to 6000), and nonnegative integer reply_offset and question_after_event_id. Only page with next_reply_offset > 0."

func taskResultProblem(s string) string {
	switch {
	case strings.Contains(s, "task not found;"):
		return "Use an exact task_id from this conversation, not a plan key or run ID."
	case strings.Contains(s, "reply_offset exceeds reply length"):
		return "reply_offset exceeds the saved text. Restart at 0 with reply_only=true; only use next_reply_offset > 0 from the preceding page, never estimate it."
	case strings.Contains(s, "invalid reply_offset"), strings.Contains(s, "invalid reply_limit"), strings.Contains(s, "invalid question_after_event_id"), strings.Contains(s, "task_id required"):
		return taskResultArguments
	case strings.Contains(s, "declared and completed upstream delivery"):
		return "Members may only read a declared and completed upstream sibling in this conversation. Use its exact dependency task_id; changing reply_only cannot grant access."
	case strings.Contains(s, "reply_only requires the project coordinator"):
		return "This task is not the project coordinator. Use only declared completed upstream deliveries."
	case strings.Contains(s, "reply_only requires the same conversation"):
		return "Only results from the same conversation are readable. Use a task_id from this chat."
	case strings.Contains(s, "reply metadata exceeds transport budget"):
		return "Reply metadata is too large to send. Use the task summary instead; do not retry this page."
	case strings.Contains(s, "cannot restore a persisted user decision"), strings.Contains(s, "user decision exceeds"):
		return "User decisions could not be restored. Use reply_only=true for the saved reply without decisions."
	}
	return ""
}

// Fixed diagnostics: never echo names, paths, driver errors or task contents.
// Engine validation sometimes wraps the reason with the model's task key.
func coordinatorProblem(tool string, err error) string {
	s := strings.ToLower(err.Error())
	if tool == DeliveryTool {
		if hint := taskResultProblem(s); hint != "" {
			return hint
		}
	}
	switch {
	case strings.Contains(s, "inactive or unauthorized"):
		return "This coordinator Run is inactive or has already delegated. End this turn; do not retry."
	case strings.Contains(s, "dispatch paused by user interruption"):
		return "The user stopped delegated work. Report settled outcomes only; do not take over or redispatch the interrupted work."
	case strings.Contains(s, "a member failed: finish the remaining scope directly"):
		return "A member failed. Use the takeover packet or task_result to finish the remaining scope yourself; do not redispatch it or change the member's model."
	case strings.Contains(s, "delegation budget"):
		return "Task delegation budget exhausted (32 children). Do not split or retry the assignment."
	case strings.Contains(s, "plan_id already exists"):
		return "This plan_id already identifies different work. Do not repeat it; use a new ID only for a revised plan."
	case strings.Contains(s, "dependency"), strings.Contains(s, "dependencies"), strings.Contains(s, "duplicate task key"):
		return "Invalid dependency graph. Use unique batch keys, no cycles, and only completed sibling task IDs for earlier deliveries."
	case strings.Contains(s, "local acp automatic review unsupported"):
		return "Local ACP automatic review unsupported: native tools cannot enforce read-only mode. Use Pi or SSH MCP for automatic review."
	case strings.Contains(s, "reviewer"):
		return "Invalid review assignment. Check team_list for an eligible reviewer and use reviewer_id with review=true."
	case strings.Contains(s, "read_only"):
		return "Invalid read_only assignment. A read_only task cannot require shell; use a non-read-only task for shell checks."
	case strings.Contains(s, "required tool group"), strings.Contains(s, "disabled"), strings.Contains(s, "recursive delegation"), strings.Contains(s, "eligible member"):
		return "The target cannot take this assignment. Check team_list for an enabled worker with the required capabilities."
	case strings.Contains(s, "not found"), strings.Contains(s, "does not exist"):
		switch tool {
		case "delegate_task", "delegate_tasks":
			return "Target not found. Use the exact eligible member ID from team_list."
		case "workflow_run":
			return "Workflow or member not found. Check workflow_list and team_list for current IDs."
		default:
			return "No visible record with that ID. Use an ID returned in this project's results."
		}
	case strings.Contains(s, "escalat"):
		return "Invalid escalation. Only one settled ESCALATION_REQUIRED sibling can be continued by a different eligible senior member."
	case strings.Contains(s, "revision"), strings.Contains(s, "memory changed"):
		return "Revision changed or is missing. Read the current record before updating."
	case strings.Contains(s, "another project"):
		return "The target is outside this project's scope. Access denied."
	case strings.Contains(s, "step key"), strings.Contains(s, "note of at most"):
		return "Unknown workflow step or invalid note. Check workflow_list and supply at most one bounded note per step."
	}
	return "Coordinator tool failed. Check the current task and tool constraints; do not retry unchanged."
}

// memberProblem: fixed diagnostics for the member catalog, same rule as above.
func memberProblem(err error) string {
	s := strings.ToLower(err.Error())
	if hint := taskResultProblem(s); hint != "" {
		return hint
	}
	switch {
	case strings.Contains(s, "inactive or unauthorized"):
		return "This Run is no longer active, or this tool is not available for this task. Do not retry."
	case strings.Contains(s, "revision"), strings.Contains(s, "memory changed"):
		return "Revision changed or is missing. Read the current record before updating."
	case strings.Contains(s, "not found"), strings.Contains(s, "does not exist"):
		return "No visible record with that ID or name. Use one returned in this project's results."
	case strings.Contains(s, "another project"):
		return "The target is outside this project's scope. Access denied."
	}
	return "BotsTeam tool failed. Check the arguments and the tool's constraints; do not retry unchanged."
}
