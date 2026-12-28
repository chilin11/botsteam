package permissions

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRoleToolGroupsAreIndependentAndFrozen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	broker := New(time.Second, nil)
	caps := []string{"browser"}
	token, cleanup := broker.Register(ctx, Run{RunID: "run", ToolCapabilities: caps})
	defer cleanup()
	caps[0] = "files"
	run, err := broker.Lookup(token)
	if err != nil {
		t.Fatal(err)
	}
	if !run.AllowsTool("Browser") || !run.AllowsTool("BrowserPreview") || run.AllowsTool("read") || run.AllowsTool("bash") || run.AllowsTool("computer_action") || run.AllowsTool("delegate_tasks") {
		t.Fatal("role groups leaked or changed with the original slice")
	}
	run.ToolCapabilities[0] = "files"
	run, _ = broker.Lookup(token)
	if !run.AllowsTool("Browser") {
		t.Fatal("Lookup exposed the broker snapshot")
	}
	if err := broker.Ask(ctx, run, "shell", "fixture", "disabled"); !errors.Is(err, ErrDenied) {
		t.Fatalf("disabled role requested approval: %v", err)
	}
	if len(broker.List("")) != 0 {
		t.Fatal("disabled tool created an approval")
	}
}

func TestRoleEmptyIsNotLegacyAndIndependentPermissionsRemain(t *testing.T) {
	for _, caps := range [][]string{nil, {}} {
		ctx, cancel := context.WithCancel(context.Background())
		broker := New(time.Second, nil)
		token, cleanup := broker.Register(ctx, Run{RunID: "run", ToolCapabilities: caps})
		run, err := broker.Lookup(token)
		if err != nil {
			t.Fatal(err)
		}
		if run.AllowsTool("write") != (caps == nil) || run.AllowsPermission("computer_control") != (caps == nil) {
			t.Fatal("empty selection became legacy all")
		}
		if !run.AllowsTool("memory_save") || !run.AllowsTool("todo_write") || !run.AllowsTool("task_result") || !run.AllowsPermission("mcp_execute") {
			t.Fatal("unrelated memory/checklist/MCP behavior changed")
		}
		cleanup()
		cancel()
	}
}

func TestCommandJobToolsRequireShellCapability(t *testing.T) {
	for _, tc := range []struct {
		name       string
		run        Run
		wait, stop bool
	}{
		{"files only", Run{ToolCapabilities: []string{"files"}}, false, false},
		{"shell", Run{ToolCapabilities: []string{"shell"}}, true, true},
		{"read-only shell", Run{ToolCapabilities: []string{"shell"}, ReadOnly: true}, true, false},
		{"read-only without shell", Run{ToolCapabilities: []string{"files"}, ReadOnly: true}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.run.AllowsTool("task_wait") != tc.wait || tc.run.AllowsTool("task_stop") != tc.stop {
				t.Fatal("wrong command job capabilities")
			}
		})
	}
}

func TestReadOnlyRunBlocksMutationsAndAllowsReadTools(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	broker := New(time.Second, nil)
	token, cleanup := broker.Register(ctx, Run{RunID: "ro-run", TaskID: "ro-task", ProjectID: "proj_botsteam", EmployeeID: "bot_backend_senior", ReadOnly: true})
	defer cleanup()
	run, err := broker.Lookup(token)
	if err != nil {
		t.Fatal(err)
	}
	if !run.ReadOnly {
		t.Fatal("ReadOnly flag not preserved by Lookup")
	}
	for _, allowed := range []string{"read", "grep", "find", "ls", "code_query", "memory_list", "memory_search", "task_history", "task_result", "skill_list", "skill_read", "todo_write", "ask_user", "web_search", "web_fetch", "Browser", "computer_screenshot"} {
		if !run.AllowsTool(allowed) {
			t.Fatalf("read-only run unexpectedly blocked %q", allowed)
		}
	}
	for _, blocked := range []string{"write", "edit", "bash", "powershell", "computer_action", "plugin_call", "plugin_list", "memory_save", "memory_forget", "skill_save", "tool_search", "list_mcp_resources", "list_mcp_resource_templates", "read_mcp_resource", "mcp__demo__mutate"} {
		if run.AllowsTool(blocked) {
			t.Fatalf("read-only run unexpectedly allowed %q", blocked)
		}
	}
	for _, cap := range []string{"file_write", "shell", "sudo", "computer_control", "plugin_execute", "mcp_execute"} {
		if run.AllowsPermission(cap) {
			t.Fatalf("read-only run allowed mutating capability %q", cap)
		}
		if err := broker.Ask(ctx, run, cap, "fixture", "blocked"); !errors.Is(err, ErrDenied) {
			t.Fatalf("read-only run requested approval for %q: %v", cap, err)
		}
	}
	for _, cap := range []string{"file_read", "network", "browser_observe", "browser_control", "computer_observe"} {
		if !run.AllowsPermission(cap) {
			t.Fatalf("read-only run blocked non-mutating capability %q", cap)
		}
	}
	if len(broker.List("")) != 0 {
		t.Fatal("read-only rejections created approval entries")
	}
}

func TestRoleToolRepoMap(t *testing.T) {
	root := t.TempDir()
	ctx := WithLocalPiRepoMap(t.Context(), root, "o200k_base")
	run := Run{Context: ctx, Root: root, ToolCapabilities: []string{"files"}}
	if !run.AllowsTool("repo_map") {
		t.Fatal("ordinary Pi denied")
	}
	for _, change := range []func(*Run){
		func(r *Run) { r.Context = t.Context() }, func(r *Run) { r.Context = WithLocalPiRepoMap(ctx, root, "unknown") }, func(r *Run) { r.Root = RemoteRootKey("a", "b") }, func(r *Run) { r.ReviewOnly = true }, func(r *Run) { r.ReadOnly = true }, func(r *Run) { r.ToolCapabilities = []string{} }, func(r *Run) { r.WorkspaceMissing = "missing" },
	} {
		r := run
		change(&r)
		if r.AllowsTool("repo_map") {
			t.Fatal("unexpected grant")
		}
	}
	run.ReadOnly = true
	for _, name := range []string{"write", "edit", "bash", "powershell", "plugin_call", "mcp__server__call", "tool_search"} {
		if run.AllowsTool(name) {
			t.Fatal(name)
		}
	}
}
