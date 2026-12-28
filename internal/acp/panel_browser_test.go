package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/sshmcp"
)

// A Run bound to the Browser panel declares botsteam-browser instead of the
// headless Chrome server, and its /browser shortcut names that endpoint.
func TestPanelBrowserReplacesHeadlessServer(t *testing.T) {
	m, cfg, _, log := fakeManager(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	socket, closeHost, err := sshmcp.BrowserHost(ctx, func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer closeHost()
	cfg.ACPBrowserSocket = socket
	cfg.MCPSnapshot = json.RawMessage(`{"mcpServers":{"notes":{"type":"stdio","command":"notes-mcp"}}}`)
	for _, method := range []string{"new", "resume"} {
		p, err := m.start(ctx, cfg.WorkDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		headless := headlessMCP("/trusted/node", "/managed/package/cli.js", p.tmp)
		b := bridge{m: m, cfg: cfg, proc: p, browser: &headless}
		err = b.openSession(ctx)
		if stopErr := p.stop(); err != nil || stopErr != nil {
			t.Fatalf("open %v, stop %v", err, stopErr)
		}
		raw, err := os.ReadFile(log + ".session_" + method)
		if err != nil {
			t.Fatal(err)
		}
		_, payload, _ := bytes.Cut(raw, []byte("\n"))
		var req struct {
			Servers []stdioMCPServer `json:"mcpServers"`
			Meta    json.RawMessage  `json:"_meta"`
		}
		if json.Unmarshal(payload, &req) != nil || len(req.Servers) != 2 || req.Servers[1].Name != "notes" {
			t.Fatalf("invalid ACP request: %s", raw)
		}
		if !strings.Contains(string(req.Meta), `"eagerMcpServers":["botsteam-browser"]`) {
			t.Fatalf("%s: %s", method, req.Meta)
		}
		server := req.Servers[0]
		want := []string{coordinatorRelayCommand, socket}
		if m.host() == "windows" {
			want = append(want, sshmcp.BrowserServerName)
		}
		if server.Name != sshmcp.BrowserServerName || !slices.Equal(server.Args, want) {
			t.Fatalf("panel Browser server not declared: %+v", server)
		}
		if meta := string(req.Meta); !strings.Contains(meta, "botsteam-browser") || strings.Contains(meta, "botsteam-headless-chrome MCP tools") {
			t.Fatalf("prompt does not route browser work to the panel: %s", meta)
		}
		if got := b.agyText("/browser 打开 https://example.org"); !strings.HasPrefix(got, "Use this chat's Browser (botsteam-browser") || !strings.HasSuffix(got, "\n打开 https://example.org") {
			t.Fatalf("shortcut = %q", got)
		}
	}

}

// Activity rows keep Pi's tool names and never record typed text, scripts or
// URL queries.
func TestPanelBrowserToolNamesAndSafeArgs(t *testing.T) {
	b := &bridge{}
	b.cfg.WorkDir = "/work"
	call := acpToolCall{Title: "Run mcp_botsteam-browser_Browser", RawInput: json.RawMessage(`{"action":"fill","url":"https://user:pw@example.com/a/b?token=secret#x","text":"hunter2","expression":"document.cookie"}`)}
	if got := toolName(call); got != "Browser" {
		t.Fatalf("toolName = %q", got)
	}
	args := b.toolArgs(call)
	if args["action"] != "fill" || args["url"] != "https://example.com/a/b" || len(args) != 2 {
		t.Fatalf("args = %#v", args)
	}
	preview := acpToolCall{Title: "Run mcp_botsteam-browser_BrowserPreview", RawInput: json.RawMessage(`{"path":"/work/site/index.html"}`)}
	if toolName(preview) != "BrowserPreview" || b.toolArgs(preview)["path"] != "site/index.html" {
		t.Fatalf("preview mapping: %q %#v", toolName(preview), b.toolArgs(preview))
	}
	if toolName(acpToolCall{Title: "Run mcp_botsteam-browser_cdp"}) == "cdp" {
		t.Fatal("unknown endpoint tool was given a BotsTeam name")
	}
}
