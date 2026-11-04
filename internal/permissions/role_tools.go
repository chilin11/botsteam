package permissions

import "botsteam/internal/core"

// Role tool groups control native tool availability, not the host OS account.
// Plugins/MCP retain their independent approvals; shell is not a file sandbox.
func (r Run) AllowsTool(name string) bool {
	group := ""
	switch name {
	case "read", "write", "edit", "grep", "find", "ls":
		group = "files"
	case "bash", "powershell":
		group = "shell"
	case "Browser", "BrowserPreview", "preview_file":
		group = "browser"
	case "computer_screenshot", "computer_action":
		group = "computer"
	case "team_list", "delegate_task", "delegate_tasks", "task_result", "workflow_list", "workflow_run":
		group = "planning"
	}
	return group == "" || core.AllowsToolCapability(r.ToolCapabilities, group)
}

func (r Run) AllowsPermission(capability string) bool {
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
