package sshmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRoleGroupsFilterListAndCall(t *testing.T) {
	names := func(allow Allow) []string {
		var out []string
		for _, tool := range advertisedTools(allow) {
			out = append(out, tool["name"].(string))
		}
		return out
	}
	if got := fmt.Sprint(names(Allow{Shell: true})); got != "[ssh_command]" {
		t.Fatal(got)
	}
	if got := names(Allow{Files: true}); len(got) != 6 || strings.Contains(fmt.Sprint(got), "ssh_command") {
		t.Fatal(got)
	}
	called := false
	call := func(context.Context, string, json.RawMessage) (any, error) {
		called = true
		return object{"ok": true}, nil
	}
	r := make(requestIDs).dispatch(t.Context(), []byte(toolFrame(1, "ssh_read", `{"path":"a.txt"}`)), Allow{Shell: true}, call)
	if p := payload(t, r, true); called || p != "Unknown workspace tool" {
		t.Fatal(called, p)
	}
}

func TestFailureClassReachesModelOnly(t *testing.T) {
	for _, f := range []Failure{FailConflict, FailVersionRequired, FailNotFound, FailDenied, FailClaimed, FailProtected, FailOffline, FailSessionClosed} {
		r := dispatch(t.Context(), []byte(toolFrame(1, "ssh_edit", `{"path":"a.txt","content":"x","expected_version":"v1"}`)), func(context.Context, string, json.RawMessage) (any, error) {
			return nil, fmt.Errorf("host /secret/path: %w", f)
		})
		if p := payload(t, r, true); p != f.message() || strings.Contains(p, "secret") {
			t.Fatal(f, p)
		}
	}
}

// A pending native approval must not be cancelled by an MCP-side deadline.
func TestMutationsHaveNoReadDeadline(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		deadline   bool
	}{
		{"ssh_read", `{"path":"a.txt"}`, true},
		{"ssh_write", `{"path":"a.txt","content":"x","expected_version":"missing"}`, false},
		{"ssh_edit", `{"path":"a.txt","content":"x","expected_version":"v1"}`, false},
		{"ssh_command", `{"command":"true"}`, false},
	} {
		dispatch(t.Context(), []byte(toolFrame(1, tc.name, tc.args)), func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
			if _, ok := ctx.Deadline(); ok != tc.deadline {
				t.Fatal(tc.name, ok)
			}
			return object{"content": "x", "version": "v1"}, nil
		})
	}
}
