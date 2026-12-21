package permissions

import (
	"testing"
	"time"
)

func TestReviewOnlyClosedCatalog(t *testing.T) {
	b := New(time.Second, nil)
	token, stop := b.Register(t.Context(), Run{ReviewOnly: true, RunID: "gate", TaskID: "t", ProjectID: "p", MCPServers: []string{"demo"}})
	defer stop()
	r, err := b.Lookup(token)
	if err != nil || !r.ReadOnly || !r.ReviewOnly || len(r.MCPServers) != 0 {
		t.Fatal(err)
	}
	for _, name := range []string{"read", "ls", "find", "grep", "task_result", "task_history", "memory_list", "memory_search", "skill_list", "skill_read"} {
		if !r.AllowsTool(name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"write", "edit", "bash", "powershell", "task_wait", "task_stop", "skill_save", "memory_save", "memory_forget", "plugin_call", "plugin_list", "mcp__demo__tool", "tool_search", "Browser", "BrowserPreview", "preview_file", "computer_action", "computer_screenshot", "GenerateImages", "codemode", "code_query", "loop_create", "loop_stop", "delegate_task", "delegate_tasks", "workflow_run", "future_tool"} {
		if r.AllowsTool(name) {
			t.Fatal(name)
		}
	}
	for _, cap := range []string{"file_write", "shell", "sudo", "plugin_execute", "mcp_execute", "computer_control", "computer_observe", "browser_control", "network", "future_permission"} {
		if r.AllowsPermission(cap) {
			t.Fatal(cap)
		}
	}
	if !r.AllowsPermission("file_read") {
		t.Fatal("file read blocked")
	}
	r.ToolCapabilities = []string{"review"}
	if r.AllowsTool("read") || r.AllowsPermission("file_read") {
		t.Fatal("role bypass")
	}
}
