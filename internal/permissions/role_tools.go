package permissions

import (
	"botsteam/internal/core"
	"strings"
)

// Role tool groups control native tool availability, not the host OS account.
// Plugins/MCP retain their independent approvals; shell is not a file sandbox.
func (r Run) AllowsTool(name string) bool {
	if r.ReviewOnly && !ReviewTool(name) {
		return false
	}
	if r.ReadOnly && readOnlyBlockedTool(name) {
		return false
	}
	group := ""
	switch name {
	case "read", "write", "edit", "grep", "find", "ls", "code_query":
		group = "files"
	case "bash", "powershell", "task_wait", "task_stop":
		group = "shell"
	case "Browser", "BrowserPreview", "preview_file":
		group = "browser"
	case "computer_screenshot", "computer_action":
		group = "computer"
	case "team_list", "delegate_task", "delegate_tasks", "workflow_list", "workflow_run":
		group = "planning"
	}
	return group == "" || core.AllowsToolCapability(r.ToolCapabilities, group)
}

// ReviewTool is deliberately closed to new tools. code_query runs MCP-backed
// analysis that can download dependencies and write indexes.
func ReviewTool(name string) bool {
	switch name {
	case "read", "ls", "find", "grep", "task_result", "task_history", "memory_search", "skill_list", "skill_read":
		return true
	}
	return false
}

func readOnlyBlockedTool(name string) bool {
	if strings.HasPrefix(name, "mcp__") {
		return true
	}
	switch name {
	case "write", "edit", "bash", "powershell", "task_stop", "computer_action", "plugin_call", "plugin_list", "memory_save", "memory_forget", "skill_save", "tool_search", "list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource":
		return true
	}
	return false
}

func (r Run) AllowsPermission(capability string) bool {
	if r.ReviewOnly && capability != "file_read" {
		return false
	}
	if r.ReadOnly {
		switch capability {
		case "file_write", "shell", "sudo", "computer_control", "plugin_execute", "mcp_execute":
			return false
		}
	}
	group := ""
	switch capability {
	case "file_read", "file_write":
		group = "files"
	case "shell", "sudo":
		group = "shell"
	case "browser_read", "browser_observe", "browser_control":
		group = "browser"
	case "computer_observe", "computer_control":
		group = "computer"
	}
	return group == "" || core.AllowsToolCapability(r.ToolCapabilities, group)
}
