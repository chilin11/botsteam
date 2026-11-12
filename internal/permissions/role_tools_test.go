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
