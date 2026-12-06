package acp

import (
	"encoding/json"
	"testing"
)

func TestToolNameLabelsWebBrowserAndSSH(t *testing.T) {
	call := func(kind, title, input string) acpToolCall {
		return acpToolCall{Kind: kind, Title: title, RawInput: json.RawMessage(input)}
	}
	located := call("search", "", `{"Query":"TODO"}`)
	located.Locations = []struct {
		Path string `json:"path"`
	}{{Path: "/repo/src"}}
	for want, c := range map[string]acpToolCall{
		"web_search":       call("search", "", `{"query":"site:example.com guide"}`),
		"grep":             call("search", "", `{"Query":"TODO","SearchPath":"/repo"}`),
		"web_fetch":        call("other", "", `{"Url":"https://example.com/"}`),
		"headless_browser": call("other", "Run mcp_botsteam-headless-chrome_take_snapshot", `{}`),
		"ls":               call("other", "Run mcp_botsteam-ssh_ssh_list", `{"path":"."}`),
		"bash":             call("other", "Run mcp_botsteam-ssh_ssh_command", `{"command":"go test"}`),
		"read":             call("other", "Run mcp_botsteam-ssh_ssh_read", `{"path":"a.go"}`),
		"antigravity":      call("other", "Run update_steps", `{}`),
	} {
		if got := toolName(c); got != want {
			t.Errorf("%+v: got %s, want %s", c, got, want)
		}
	}
	if got := toolName(located); got != "grep" {
		t.Errorf("located search: %s", got)
	}
}
