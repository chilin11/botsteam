package piruntime

import (
	"strings"
	"testing"
)

func TestProbeHintClassifiesCommonFailures(t *testing.T) {
	cases := []struct {
		reason, url string
		signIn      bool
		want        string
	}{
		{"", "", true, "Sign-in required"},
		{"MCP HTTP request failed with status 404: <html>", "http://x/sse", false, "Legacy SSE"},
		{"MCP HTTP request failed with status 401: Unauthorized", "https://x/mcp", false, "HTTP 401: the server rejected the credentials"},
		{"MCP HTTP request failed with status 405", "https://x/api", false, "HTTP 405: no MCP endpoint"},
		{"Command not found: uvx", "", false, "GUI apps do not load your shell PATH"},
		{"No response before the connection test timed out", "", false, "No MCP response in time"},
		{"ECONNREFUSED: Unable to connect.", "http://127.0.0.1:1/mcp", false, "Could not reach the server"},
		{"Process exited (code 1) before finishing MCP setup: boom", "", false, "Process exited (code 1)"},
		{"", "", false, "No callable tools discovered"},
	}
	for _, c := range cases {
		if got := ProbeHint(c.reason, c.url, c.signIn); !strings.Contains(got, c.want) {
			t.Fatalf("%q → %q, want %q", c.reason, got, c.want)
		}
	}
	long := ProbeHint(strings.Repeat("é", 700), "", false)
	if r := []rune(long); len(r) > 602 || !strings.HasSuffix(long, "…") {
		t.Fatalf("unbounded or broken reason (%d runes)", len(r))
	}
}
