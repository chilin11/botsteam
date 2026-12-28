package permissions

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
)

// Role tool groups control native tool availability, not the host OS account.
// Plugins/MCP retain their independent approvals; shell is not a file sandbox.
func (r Run) AllowsTool(name string) bool {
	if r.IsSideChat() {
		return name == "read" && r.sideChat.read
	}
	if r.ReviewOnly && !ReviewTool(name) {
		return false
	}
	if r.ReadOnly && readOnlyBlockedTool(name) {
		return false
	}
	group := ""
	switch name {
	case "repo_map":
		if r.ReadOnly || r.WorkspaceMissing != "" || r.Context == nil || r.Context.Err() != nil || IsRemoteRootKey(r.Root) {
			return false
		}
		grant, ok := r.Context.Value(repoMapKey{}).(repoMapGrant)
		return ok && grant.identity != nil && grant.root == r.Root && core.AllowsToolCapability(r.ToolCapabilities, "files")
	case "read_batch", "code_context", "test_impact", "git_inspect", "apply_patch":
		if r.WorkspaceMissing != "" {
			return false
		}
		group = "files"
	case "read", "write", "edit", "grep", "find", "ls", "code_query":
		group = "files"
	case "bash", "powershell", "task_wait", "task_stop", "preview_service":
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
	case "read", "ls", "find", "grep", "task_result", "task_history", "memory_list", "memory_search", "skill_list", "skill_read":
		return true
	}
	return false
}

func readOnlyBlockedTool(name string) bool {
	if strings.HasPrefix(name, "mcp__") {
		return true
	}
	switch name {
	case "write", "edit", "apply_patch", "git_inspect", "bash", "powershell", "task_stop", "preview_service", "computer_action", "plugin_call", "plugin_list", "memory_save", "memory_forget", "skill_save", "tool_search", "list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource":
		return true
	}
	return false
}

func (r Run) AllowsPermission(capability string) bool {
	if r.IsSideChat() {
		return capability == "file_read" && r.sideChat.read
	}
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

type repoMapKey struct{}
type repoMapGrant struct {
	root     string
	identity os.FileInfo
}

// WithLocalPiRepoMap is called only by the host for opted-in ordinary local Pi
// runs. The verified tokenizer name must never come from tool arguments.
func WithLocalPiRepoMap(ctx context.Context, root, encoding string) context.Context {
	grant := repoMapGrant{}
	if (encoding == "cl100k_base" || encoding == "o200k_base") && filepath.IsAbs(root) {
		if st, err := os.Lstat(root); err == nil && st.IsDir() {
			grant = repoMapGrant{root, st}
		}
	}
	return context.WithValue(ctx, repoMapKey{}, grant)
}

func (r Run) RepoMapRootMatches(st os.FileInfo) bool {
	return r.AllowsTool("repo_map") && st != nil && os.SameFile(st, r.Context.Value(repoMapKey{}).(repoMapGrant).identity)
}
