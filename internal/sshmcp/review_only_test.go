package sshmcp

import (
	"context"
	"encoding/json"
	"testing"
)

func TestReviewMemberMCPHidesAndDeniesWrites(t *testing.T) {
	c := coordinatorCatalog{member: true, readOnly: true}
	catalog := c.tools().([]json.RawMessage)
	if len(catalog) != 6 {
		t.Fatal(len(catalog))
	}
	foundList := false
	for _, raw := range catalog {
		var tool struct{ Name string }
		if json.Unmarshal(raw, &tool) != nil || !memberReadTool(tool.Name) {
			t.Fatal(string(raw))
		}
		if tool.Name == "memory_list" {
			foundList = true
		}
	}
	if !foundList {
		t.Fatal("missing directory")
	}
	for _, name := range []string{"bash", "plugin_call", "mcp__other__read", "memory_save", "memory_forget", "skill_save", "delegate_tasks"} {
		raw := c.invoke(t.Context(), json.RawMessage(`1`), name, json.RawMessage(`{}`), func(context.Context, string, json.RawMessage) (any, error) {
			t.Fatal("callback invoked", name)
			return nil, nil
		})
		var result struct{ Result struct{ IsError bool } }
		if json.Unmarshal(raw, &result) != nil || !result.Result.IsError {
			t.Fatal(string(raw))
		}
	}
}
