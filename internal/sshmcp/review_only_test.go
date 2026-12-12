package sshmcp

import (
	"context"
	"encoding/json"
	"testing"
)

func TestReviewMemberMCPHidesAndDeniesWrites(t *testing.T) {
	c := coordinatorCatalog{member: true, readOnly: true}
	catalog := c.tools().([]json.RawMessage)
	if len(catalog) != 5 {
		t.Fatal(len(catalog))
	}
	for _, raw := range catalog {
		var tool struct{ Name string }
		if json.Unmarshal(raw, &tool) != nil || !memberReadTool(tool.Name) {
			t.Fatal(string(raw))
		}
	}
	for _, name := range []string{"memory_save", "memory_forget", "skill_save", "delegate_tasks"} {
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
