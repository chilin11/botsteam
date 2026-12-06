package engine

import (
	"regexp"
	"strings"

	"botsteam/internal/store"
)

// The team needs to recognize checks, not copy arbitrary shell programs. Expose
// literal check invocations, never inline scripts, env values, credentials,
// arbitrary positional arguments, redirects or stdout. This is display only.
var checkCommand = regexp.MustCompile(`^(?:` +
	`go (?:test|vet|build)(?: (?:-race|-count=1|-v|-short|\.|\./\.\.\.|\./[a-zA-Z0-9_/-]+(?:/\.\.\.)?))*|` +
	`(?:npm|yarn|pnpm|bun) (?:run )?(?:test|build|lint|typecheck)|cargo (?:test|check|build|clippy)(?: --(?:all-features|workspace|all-targets))*|` +
	`(?:python3? -m )?pytest(?: -q)?|make (?:test|check|lint|build)|node --test|dotnet (?:test|build)|test -[efsd] [a-zA-Z0-9_./-]+|` +
	`true|false|pwd|exit [0-9]{1,3})$`)

func evidenceCommand(cmd string, truncated bool) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return "[command unavailable]"
	}
	if !truncated && len(cmd) <= 160 && checkCommand.MatchString(cmd) && activityRedact(cmd) == cmd {
		return cmd
	}
	// Don't split/echo a long script or an unknown executable (it might itself
	// be private). Even redaction regexes cannot identify arbitrary secrets.
	first, _, _ := strings.Cut(cmd, " ")
	switch first {
	case "go", "npm", "yarn", "pnpm", "bun", "cargo", "make", "node", "python", "python3", "pytest", "dotnet", "git", "printf", "echo", "sh", "bash", "powershell", "curl", "gradle", "./gradlew", "mvn":
		return first + " [arguments omitted]"
	}
	return "[command omitted]"
}

type commandReceipt struct {
	RunID       string   `json:"run_id"`
	RunStatus   string   `json:"run_status"`
	Transport   string   `json:"transport"`
	Command     string   `json:"command"`
	Start       int64    `json:"start_event_id,omitempty"`
	End         int64    `json:"end_event_id,omitempty"`
	Outcome     string   `json:"outcome"`
	ExitCode    *int     `json:"exit_code,omitempty"`
	WallSeconds *float64 `json:"wall_time_seconds,omitempty"`
	WriteOrder  string   `json:"observed_write_order,omitempty"`
}

type commandEvidence struct {
	Source           string           `json:"source"`
	Scope            string           `json:"scope"`
	WorkspaceVersion string           `json:"workspace_version"`
	Freshness        string           `json:"freshness"`
	Truncated        bool             `json:"earlier_events_omitted"`
	Commands         []commandReceipt `json:"commands"`
}

func commandEvidenceFrom(events []store.CommandEvent, lastWrite int64, truncated bool) commandEvidence {
	out := commandEvidence{Source: "runtime_tool_events", Scope: "process_status_only_not_test_verdict", WorkspaceVersion: "unknown", Freshness: "recheck_required", Truncated: truncated, Commands: []commandReceipt{}}
	open := map[[3]string]int{}
	for _, ev := range events {
		key := [3]string{ev.RunID, ev.Tool, ev.CallID}
		idx, paired := open[key]
		start := ev.Kind == "tool_execution_start"
		if start || !paired {
			idx = len(out.Commands)
			out.Commands = append(out.Commands, commandReceipt{RunID: ev.RunID, RunStatus: ev.RunStatus, Transport: ev.Transport, Command: evidenceCommand(ev.Args.Command, ev.CommandTruncated), Outcome: "unconfirmed"})
		}
		c := &out.Commands[idx]
		if start {
			c.Start = ev.ID
			if ev.CallID != "" && !strings.Contains(ev.CallID, "[bounded]") {
				open[key] = idx
			}
			continue
		}
		delete(open, key)
		c.End = ev.ID
		if ev.Unconfirmed {
			continue
		}
		c.ExitCode, c.WallSeconds = ev.ExitCode, ev.WallSeconds
		switch {
		case ev.IsError && (ev.ExitCode == nil || *ev.ExitCode == 0):
			c.Outcome = "tool_error" // may have been blocked; not a failed test
		case ev.ExitCode != nil:
			c.Outcome = "exited" // 0 certifies only this process exit, never the suite
		default:
			c.Outcome = "tool_completed_exit_unknown"
		}
	}
	for i := range out.Commands {
		c := &out.Commands[i]
		switch {
		case c.End != 0 && lastWrite > c.End:
			c.WriteOrder = "write_completed_after_command"
		case c.Start != 0 && c.End != 0 && lastWrite > c.Start:
			c.WriteOrder = "write_completed_while_command_open"
		}
	}
	return out
}
