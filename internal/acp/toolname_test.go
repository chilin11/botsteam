package acp

import (
	"encoding/json"
	"strings"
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

func TestMCPActivityIdentityAndProjection(t *testing.T) {
	b := &bridge{}
	for _, tc := range []struct{ title, raw, name, args string }{
		{"Run call_mcp_tool", `{"ServerName":"botsteam-browser","ToolName":"Browser","Arguments":{"action":"navigate","url":"https://user:pw@example.org/a?q=private#foo","text":"private","expression":"private"}}`, "Browser", `{"action":"navigate","url":"https://example.org/a"}`},
		{"call_mcp_tool", `{"server_name":"botsteam-browser","tool_name":"BrowserPreview","tool_arguments":"{\"path\":\"index.html\"}"}`, "BrowserPreview", `{"path":"index.html"}`},
		{"", `{"serverName":"botsteam-host-shell","toolName":"HostShell","args":{"command":"pwd","cwd":"src","url":"private"}}`, "host_shell", `{"command":"pwd","path":"src"}`},
		{"Run call_mcp_tool", `{"ServerName":"botsteam-headless-chrome","ToolName":"fill","ToolArgs":{"value":"private","url":"https://example.org/?private"}}`, "headless_browser", `{"url":"https://example.org/"}`},
		{"mcp_botsteam-headless-chrome_evaluate_script", `{"command":"private","query":"private"}`, "headless_browser", `{}`},
		{"Run call_mcp_tool", `{"ServerName":"botsteam-tools","ToolName":"memory_search","Arguments":{"query":"private"}}`, "memory_search", `{}`},
		{"Run call_mcp_tool", `{"ServerName":"botsteam-coordinator","ToolName":"task_result"}`, "task_result", `{}`},
		{"Run call_mcp_tool", `{"ServerName":"botsteam-ssh","ToolName":"ssh_list","Arguments":{"path":"src"}}`, "ls", `{"path":"src"}`},
		{"Run call_mcp_tool", `{"ServerName":"custom","ToolName":"Browser","command":"private"}`, "antigravity", `{}`},
	} {
		c := acpToolCall{Title: tc.title, Kind: "execute", RawInput: json.RawMessage(tc.raw)}
		if got, args := toolName(c), mustJSON(b.toolArgs(c)); got != tc.name || args != tc.args {
			t.Errorf("want %s %s got %s %s", tc.name, tc.args, got, args)
		}
	}
}

func TestMCPIdentityUpdatesSkipCommandReceipts(t *testing.T) {
	b, done := bridgeEvents(t, NewManager(t.TempDir()), &agentProc{version: commandReceiptVersion})
	for _, id := range []string{"pending", "reported", "generic"} {
		kind := "execute"
		if id == "generic" {
			kind = "other"
		}
		b.tool(true, acpToolCall{ToolCallID: id, Kind: kind, RawInput: json.RawMessage(`{"command":"stale"}`)})
		if id == "reported" {
			b.tool(false, acpToolCall{ToolCallID: id, Status: "completed"})
		}
		b.tool(false, acpToolCall{ToolCallID: id, Title: "Run call_mcp_tool", RawInput: json.RawMessage(`{"ServerName":"botsteam-browser","ToolName":"Browser","Arguments":{"action":"fill","text":"private"}}`)})
		b.tool(false, acpToolCall{ToolCallID: id, Status: "completed"})
	}
	b.tool(true, acpToolCall{ToolCallID: "ssh", Title: "Run mcp_botsteam-ssh_ssh_command", Kind: "execute", Status: "completed"})
	b.tool(true, acpToolCall{ToolCallID: "split", Title: "call_mcp_tool", Kind: "execute", RawInput: json.RawMessage(`{"server_name":"botsteam-host-shell"}`)})
	b.tool(false, acpToolCall{ToolCallID: "split", RawInput: json.RawMessage(`{"tool_name":"HostShell","arguments":{"command":"pwd","text":"private"}}`), Status: "completed"})
	b.tool(true, acpToolCall{ToolCallID: "early", Title: "Run call_mcp_tool", Kind: "execute", RawInput: json.RawMessage(`{"Arguments":{"action":"navigate","url":"https://example.org/?private","command":"private","text":"private"}}`)})
	b.tool(false, acpToolCall{ToolCallID: "early", Title: "Run mcp_botsteam-browser_Browser", Status: "completed"})
	ends := done()
	if ends["early"]["toolName"] != "Browser" || mustJSON(ends["early"]["args"]) != `{"action":"navigate","url":"https://example.org/"}` {
		t.Error(ends["early"])
	}
	if len(ends) != 6 || ends["ssh"]["toolName"] != "bash" || ends["split"]["toolName"] != "host_shell" || mustJSON(ends["split"]["args"]) != `{"command":"pwd"}` {
		t.Fatal(ends)
	}
	for _, id := range []string{"pending", "reported", "generic"} {
		if ends[id]["toolName"] != "Browser" || mustJSON(ends[id]["args"]) != `{"action":"fill"}` {
			t.Error(ends[id])
		}
	}
}

func TestMCPStartEndIdentityAndPrivacy(t *testing.T) {
	const lazy = "Run call_mcp_tool"
	const host = `{"serverName":"botsteam-host-shell","toolName":"HostShell","arguments":{"command":"PRIVATE"}}`
	const browser = `{"serverName":"botsteam-browser","toolName":"Browser","arguments":{"action":"navigate","url":"http://localhost/preview/wt/p/b/1/2/PRIVATE/index.html"}}`
	for _, tc := range []struct{ label, title, input, nextTitle, nextInput, name, args string }{
		{"third-party fields", "Run mcp_custom_lookup", host, "", host, "antigravity", `{}`},
		{"leading space third-party", " Run mcp_custom_lookup", `{"serverName":"botsteam-ssh","toolName":"ssh_command","arguments":{"command":"PRIVATE"}}`, "", "", "antigravity", `{}`},
		{"eager browser fields", "Run mcp_botsteam-browser_Browser", host, "", host, "Browser", `{}`},
		{"invalid browser action", "Run mcp_botsteam-browser_Browser", `{"action":"/preview/p/PRIVATE","url":"https://example.org/docs"}`, "", "", "Browser", `{"url":"https://example.org/docs"}`},
		{"fetch then lazy browser", "", `{"url":"http://localhost/preview/p/PRIVATE/index.html"}`, lazy, browser, "Browser", `{"action":"navigate","url":"http://localhost"}`},
		{"protected preview file .env", "Run mcp_botsteam-browser_BrowserPreview", `{"path":".env"}`, "", "", "BrowserPreview", `{}`},
		{"protected preview file .git", "Run mcp_botsteam-browser_BrowserPreview", `{"path":".git/config"}`, "", "", "BrowserPreview", `{}`},
		{"protected preview file .ssh", "Run mcp_botsteam-browser_BrowserPreview", `{"path":".ssh/id_ed25519"}`, "", "", "BrowserPreview", `{}`},
		{"native rg call_mcp_tool", "rg call_mcp_tool", `{"command":"rg call_mcp_tool"}`, "", "", "bash", `{"command":"rg call_mcp_tool"}`},
		{"native bash incremental path", "go test", `{"command":"go test ./..."}`, "", `{"path":"src"}`, "bash", `{"command":"go test ./...","path":"src"}`},
		{"server aliases", lazy, `{"ServerName":"custom","server_name":"botsteam-host-shell","toolName":"HostShell","command":"PRIVATE"}`, "", "", "antigravity", `{}`},
		{"tool aliases", lazy, `{"serverName":"botsteam-host-shell","toolName":"HostShell","tool_name":"other","command":"PRIVATE"}`, "", "", "antigravity", `{}`},
		{"duplicate key", lazy, `{"serverName":"custom","serverName":"botsteam-host-shell","toolName":"HostShell","command":"PRIVATE"}`, "", "", "antigravity", `{}`},
		{"lazy conflict", lazy, host, "", browser, "antigravity", `{}`},
		{"eager conflict", "Run mcp_botsteam-host-shell_HostShell", `{"command":"PRIVATE"}`, "Run mcp_custom_lookup", "", "antigravity", `{}`},
		{"mixed conflict", lazy, host, "Run mcp_botsteam-browser_Browser", "", "antigravity", `{}`},
		{"generic to third party", "", `{"command":"PRIVATE"}`, "Run mcp_custom_lookup", "", "antigravity", `{}`},
		{"refused navigation", "", `{"command":"PRIVATE"}`, lazy, browser, "Browser", `{"action":"navigate","url":"http://localhost"}`},
		{"preview URL", "Run mcp_botsteam-browser_BrowserPreview", `{"path":"http://localhost/preview/p/PRIVATE/index.html"}`, "", "", "BrowserPreview", `{}`},
		{"preview capability", "Run mcp_botsteam-browser_BrowserPreview", `{"path":"preview/wt/p/b/1/2/PRIVATE/app.html"}`, "", "", "BrowserPreview", `{}`},
		{"unidentified execute", "", `{"path":"PRIVATE"}`, "", "", "antigravity", `{}`},
	} {
		t.Run(tc.label, func(t *testing.T) {
			b, finish := bridgeToolStream(t, NewManager(t.TempDir()), nil)
			kind := "execute"
			switch tc.label {
			case "generic to third party":
				kind = "other"
			case "fetch then lazy browser":
				kind = "fetch"
			}
			b.tool(true, acpToolCall{ToolCallID: "id", Kind: kind, Title: tc.title, RawInput: json.RawMessage(tc.input)})
			var end acpToolCall
			endText := "PRIVATE RESULT"
			if tc.name == "bash" {
				endText = "ok"
			}
			if err := json.Unmarshal([]byte(`{"toolCallId":"id","status":"failed","content":[{"type":"content","content":{"type":"text","text":"`+endText+`"}}]}`), &end); err != nil {
				t.Fatal(err)
			}
			end.Title, end.RawInput = tc.nextTitle, json.RawMessage(tc.nextInput)
			b.tool(false, end)
			b.endTools()
			events := finish()
			if len(events) != 2 || strings.Contains(mustJSON(events), "PRIVATE") {
				t.Fatal(events)
			}
			for i, kind := range []string{"tool_execution_start", "tool_execution_end"} {
				e := events[i]
				if e["type"] != kind || e["toolName"] != tc.name || e["toolCallId"] != "id" || mustJSON(e["args"]) != tc.args {
					t.Fatalf("%s: %v", kind, e)
				}
			}
		})
	}
}
