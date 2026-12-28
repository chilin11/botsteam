package sshmcp

import (
	"context"
	"encoding/json"
	"strings"
)

const HostShellServerName = "botsteam-host-shell"

type HostShellInput struct {
	Command        string `json:"command"`
	CWD            string `json:"cwd"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

type HostShellResult struct {
	ExitCode  int    `json:"exit_code"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
	TimedOut  bool   `json:"timed_out"`
}

type hostShellCatalog struct{}

func (hostShellCatalog) serverName() string { return HostShellServerName }
func (hostShellCatalog) tools() any {
	return json.RawMessage(`[
 {"name":"HostShell","description":"Run one macOS host command outside account isolation under the normal shell permission policy. Only for sandbox blockers; never include secrets.","inputSchema":{"type":"object","additionalProperties":false,"required":["command"],"properties":{"command":{"type":"string","minLength":1,"maxLength":4096},"cwd":{"type":"string","description":"Existing project directory, relative to the project root or absolute within it"},"timeout_seconds":{"type":"integer","minimum":1,"maximum":600,"default":120}}}}
]`)
}

func HostShellHost(ctx context.Context, call func(context.Context, HostShellInput) (HostShellResult, error)) (string, func(), error) {
	return startHost(ctx, hostShellCatalog{}, func(ctx context.Context, _ string, raw json.RawMessage) (any, error) {
		input := HostShellInput{TimeoutSeconds: 120}
		if err := json.Unmarshal(raw, &input); err != nil {
			return nil, err
		}
		return call(ctx, input)
	})
}

func (hostShellCatalog) invoke(ctx context.Context, id json.RawMessage, name string, raw json.RawMessage, call toolCall) []byte {
	if name != "HostShell" || len(raw) > 32<<10 || ctx.Err() != nil {
		return toolResult(id, true, "HostShell unavailable or invalid request")
	}
	fields, ok := objectFields(raw, "command", "cwd", "timeout_seconds")
	cmd := text(fields["command"])
	cwd := fields["cwd"]
	var seconds int
	timeout := fields["timeout_seconds"]
	if !ok || strings.TrimSpace(cmd) == "" || strings.ContainsRune(cmd, 0) || len([]rune(cmd)) > 4096 || (cwd != nil && cwd[0] != '"') || (timeout != nil && (json.Unmarshal(timeout, &seconds) != nil || seconds < 1 || seconds > 600)) {
		return toolResult(id, true, "Invalid HostShell arguments; use the advertised schema")
	}
	value, err := call(ctx, name, raw)
	if err != nil {
		return toolResult(id, true, err.Error())
	}
	result, ok := value.(HostShellResult)
	payload, valid := boundedText(result)
	if !ok || !valid {
		return toolResult(id, true, "Invalid or oversized HostShell result")
	}
	response := toolResult(id, result.ExitCode != 0 || result.TimedOut, payload)
	if len(response) > maxResponse {
		return toolResult(id, true, "HostShell result exceeds the response limit")
	}
	return response
}
