package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"botsteam/internal/sshmcp"
)

func TestHostShellSessionAndActivity(t *testing.T) {
	m, cfg, _, log := fakeManager(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	socket, closeHost, err := sshmcp.HostShellHost(ctx, func(context.Context, sshmcp.HostShellInput) (sshmcp.HostShellResult, error) {
		return sshmcp.HostShellResult{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeHost()
	cfg.ACPHostShellSocket = socket
	proc, err := m.start(ctx, cfg.WorkDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := bridge{m: m, cfg: cfg, proc: proc}
	err = b.openSession(ctx)
	if stopErr := proc.stop(); err != nil || stopErr != nil {
		t.Fatalf("open %v stop %v", err, stopErr)
	}
	raw, err := os.ReadFile(log + ".session_new")
	if err != nil {
		t.Fatal(err)
	}
	_, payload, _ := bytes.Cut(raw, []byte("\n"))
	var req struct {
		Servers []stdioMCPServer `json:"mcpServers"`
		Meta    json.RawMessage  `json:"_meta"`
	}
	if json.Unmarshal(payload, &req) != nil || len(req.Servers) != 1 || req.Servers[0].Name != sshmcp.HostShellServerName || !strings.Contains(string(req.Meta), "follows the normal shell permission policy") || strings.Contains(string(req.Meta), socket) {
		t.Fatalf("session: %s", payload)
	}
	if !strings.Contains(string(req.Meta), `"eagerMcpServers":["botsteam-host-shell"]`) {
		t.Fatalf("not eager: %s", req.Meta)
	}
	tool := acpToolCall{Title: "Run mcp_botsteam-host-shell_HostShell", RawInput: json.RawMessage(`{"command":"pwd","cwd":"src","url":"excluded","timeout_seconds":9}`)}
	if args := b.toolArgs(tool); toolName(tool) != "host_shell" || len(args) != 2 || args["command"] != "pwd" || args["path"] != "src" {
		t.Fatalf("activity: %s %v", toolName(tool), args)
	}
}
