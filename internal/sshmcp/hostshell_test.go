package sshmcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestHostShellCatalog(t *testing.T) {
	catalog := hostShellCatalog{}
	called := false
	invoke := func(name, args string, result HostShellResult) string {
		called = false
		return string(catalog.invoke(t.Context(), json.RawMessage(`1`), name, json.RawMessage(args), func(context.Context, string, json.RawMessage) (any, error) { called = true; return result, nil }))
	}
	for _, args := range []string{`{}`, `{"command":""}`, `{"command":"x","cwd":123}`, `{"command":"x","timeout_seconds":0}`, `{"command":"x","timeout_seconds":601}`, `{"command":"x","timeout_seconds":1.5}`, `{"command":"x","command":"y"}`, `{"command":"x","env":{}}`} {
		if got := invoke("HostShell", args, HostShellResult{}); called || !strings.Contains(got, `"isError":true`) {
			t.Fatal(got)
		}
	}
	const args = `{"command":"pwd","cwd":".","timeout_seconds":600}`
	invoke("bash", args, HostShellResult{})
	if called {
		t.Fatal("accepted another tool")
	}
	if got := invoke("HostShell", args, HostShellResult{Output: "done"}); !called || !strings.Contains(got, "done") || !strings.Contains(got, `"isError":false`) {
		t.Fatal(got)
	}
	if got := invoke("HostShell", args, HostShellResult{Output: strings.Repeat("a", maxPayload+1)}); !strings.Contains(got, "oversized") {
		t.Fatal("oversized result accepted")
	}
}
