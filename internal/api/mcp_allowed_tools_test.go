package api

import (
	"botsteam/internal/permissions"
	"encoding/json"
	"testing"
)

func TestMCPRestrictedToolsRequireFrozenExactMatch(t *testing.T) {
	s := &Server{}
	run := permissions.Run{MCPServers: []string{"nav", "legacy"}, MCPAllowedTools: map[string][]string{"nav": {"find_symbol"}}}
	for _, c := range []struct {
		name, input string
		allow       bool
	}{
		{"mcp__nav__find_symbol", `{}`, true}, {"mcp__nav__find_symbol_extra", `{}`, false}, {"mcp__nav__rename", `{}`, false},
		{"mcp__legacy__rename", `{}`, true}, {"mcp__other__find_symbol", `{}`, false}, {"tool_search", `{"query":"find symbol"}`, true},
		{"read_mcp_resource", `{"server":"nav"}`, false}, {"list_mcp_resources", `{}`, false}, {"list_mcp_resources", `{"server":"legacy"}`, true},
	} {
		cap, _, _, err := s.builtinPermission(run, c.name, json.RawMessage(c.input))
		if (err == nil) != c.allow || (c.allow && cap != "mcp_execute") {
			t.Errorf("%s %s: cap=%q, err=%v", c.name, c.input, cap, err)
		}
	}
}
