package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

type MCPProbeServer struct {
	ID    string   `json:"id"`
	State string   `json:"state"` // "connected" or "unavailable"
	Tools []string `json:"tools"`
	// Reason is a bounded, secret-scrubbed explanation for "unavailable".
	Reason      string `json:"reason,omitempty"`
	NeedsSignIn bool   `json:"needs_sign_in,omitempty"`
}
type MCPProbeResult struct {
	Servers []MCPProbeServer `json:"servers"`
}

// ProbeMCP starts the actual standalone Pi with the same trusted extension and no
// prompt. It performs native MCP discovery only, in an empty private workspace.
func ProbeMCP(ctx context.Context, piPath, extension string, snapshot json.RawMessage) (*MCPProbeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "botsteam-mcp-probe-")
	if err != nil {
		return nil, errors.New("create MCP probe workspace failed")
	}
	defer os.RemoveAll(root)
	client, err := NewClient(Config{PiPath: piPath, WorkDir: root, ExtensionPath: extension, MCPSnapshot: snapshot, Env: map[string]string{"BOTSTEAM_MCP_PROBE": "1", "PI_TELEMETRY": "0"}})
	if err != nil {
		return nil, errors.New("prepare native MCP probe failed")
	}
	defer client.Close()
	events := make(chan EventRecord, 16)
	client.SubscribeEvents(events)
	if err := client.Start(ctx); err != nil {
		return nil, errors.New("start native MCP probe failed")
	}
	for {
		select {
		case <-ctx.Done():
			return nil, errors.New("MCP discovery cancelled or timed out; no tool was executed")
		case event, ok := <-events:
			if !ok {
				return nil, errors.New("native MCP discovery ended before returning tools")
			}
			payload := inspectionPayload(event, "botsteam_mcp_probe")
			if len(payload) == 0 {
				continue
			}
			var result MCPProbeResult
			if len(payload) > 128*1024 || json.Unmarshal(payload, &result) != nil || len(result.Servers) == 0 {
				return nil, errors.New("invalid native MCP discovery result")
			}
			if err := client.Close(); err != nil {
				return nil, errors.New("native MCP probe cleanup failed")
			}
			urls := snapshotURLs(snapshot)
			for i := range result.Servers {
				s := &result.Servers[i]
				if s.State != "connected" {
					s.State = "unavailable"
					s.Reason = ProbeHint(s.Reason, urls[s.ID], s.NeedsSignIn)
				} else {
					s.Reason, s.NeedsSignIn = "", false
				}
			}
			return &result, nil
		}
	}
}
func snapshotURLs(snapshot json.RawMessage) map[string]string {
	var parsed struct {
		Servers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	out := map[string]string{}
	if json.Unmarshal(snapshot, &parsed) == nil {
		for id, s := range parsed.Servers {
			out[id] = s.URL
		}
	}
	return out
}

var httpStatus = regexp.MustCompile(`\b(?:HTTP|status)[ :]*([1-5][0-9]{2})\b`)

// ProbeHint turns a raw (already scrubbed) connection failure into an
// actionable, bounded reason. The raw text is kept after the hint.
func ProbeHint(reason, rawURL string, needsSignIn bool) string {
	reason = strings.TrimSpace(reason)
	if r := []rune(reason); len(r) > 600 {
		reason = string(r[:600]) + "…"
	}
	path := ""
	if u, err := url.Parse(rawURL); err == nil {
		path = strings.TrimRight(u.Path, "/")
	}
	status := ""
	if m := httpStatus.FindStringSubmatch(reason); m != nil {
		status = m[1]
	}
	lower := strings.ToLower(reason)
	hint := ""
	switch {
	case needsSignIn:
		return "Sign-in required: click Sign in for this server in Settings → MCP (tasks never open a browser)."
	case strings.HasSuffix(path, "/sse") || strings.Contains(lower, "text/event-stream") && (status == "404" || status == "405"):
		hint = "Legacy SSE endpoints are not supported; use the server's Streamable HTTP endpoint (often /mcp instead of /sse)."
	case status == "401" || status == "403":
		hint = "HTTP " + status + ": the server rejected the credentials. Add an Authorization header (or other private header/query key), or remove it and use Sign in for OAuth servers."
	case status == "404" || status == "405":
		hint = "HTTP " + status + ": no MCP endpoint at this URL; check the path (Streamable HTTP is often /mcp)."
	case strings.HasPrefix(lower, "command not found"):
		hint = "Command not found: install the program or enter its absolute path (GUI apps do not load your shell PATH)."
	case strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout"):
		hint = "No MCP response in time: the server may still be downloading/starting, waiting for input, or the URL is unreachable."
	case strings.Contains(lower, "econnrefused") || strings.Contains(lower, "unable to connect") || strings.Contains(lower, "fetch failed"):
		hint = "Could not reach the server: check that it is running and the URL/port is correct."
	}
	switch {
	case hint == "" && reason == "":
		return "No callable tools discovered; check command, URL and authentication."
	case hint == "":
		return reason
	case reason == "" || strings.HasPrefix(hint, reason):
		return hint
	}
	return hint + " Details: " + reason
}
