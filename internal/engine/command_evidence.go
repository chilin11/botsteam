package engine

import (
	"context"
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
	tool        string
	check       bool
	jobExit     *int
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

// Checklist closure is a chance to reconcile receipts before the final reply,
// not a test verdict or permission to rerun a command. Never echo arguments.
func (e *Engine) ChecklistWarnings(ctx context.Context, taskID string) []string {
	t, err := e.store.GetTaskIdentity(ctx, taskID)
	if err == nil && t != nil {
		events, write, clipped, err := e.store.RecentCommandEvents(ctx, t)
		if err == nil {
			return commandEvidenceFrom(events, write, clipped).warnings()
		}
	}
	return []string{"Command receipts unavailable; do not infer success."}
}

func (e commandEvidence) warnings() []string {
	var warnings []string
	var failed, unknown, stale bool
	// Only an exact visible command can supersede its earlier receipt. Two
	// unrelated scripts can share the same redacted label.
	fresh := map[[3]string]int64{}
	for i := len(e.Commands) - 1; i >= 0; i-- {
		c := e.Commands[i]
		key := [3]string{c.RunID, c.tool, c.Command}
		if c.Outcome == "exited" && c.End != 0 && fresh[key] > c.End {
			continue
		}
		// A detached tool event stays unconfirmed in task_result. Only the
		// closeout hint uses the later job exit, not the detach time as exit time.
		switch {
		case c.jobExit != nil:
			failed = failed || *c.jobExit != 0
			stale = stale || *c.jobExit == 0 && c.check && c.WriteOrder != ""
		case c.Outcome == "tool_error" || c.ExitCode != nil && *c.ExitCode != 0:
			failed = true
		case c.Outcome != "exited" || c.ExitCode == nil:
			unknown = true
		case c.WriteOrder != "":
			stale = stale || c.check
		case c.Start != 0 && checkCommand.MatchString(c.Command) && fresh[key] == 0:
			fresh[key] = c.Start
		}
	}
	if failed {
		warnings = append(warnings, "A command failed or was blocked. Check its impact or cite the replacement.")
	}
	if unknown {
		warnings = append(warnings, "No confirmed exit for a command. Check its receipt; don't repeat side effects.")
	}
	if stale {
		warnings = append(warnings, "Files changed during or after a check. Recheck affected work and rebuild requested artifacts if stale.")
	}
	return warnings
}

// Recognize common checks for reminders only. Never expose their arguments.
var checkInvocation = regexp.MustCompile(`^(?:go (?:test|vet|build)|(?:npm|yarn|pnpm|bun) (?:run )?(?:test|build|lint|typecheck|check)|` +
	`cargo (?:test|check|build|clippy)|(?:python3? -m )?pytest|make (?:test|check|lint|build)|node --test|dotnet (?:test|build)|` +
	`(?:\./)?gradlew? (?:[\w.:-]+ )*(?:[\w:-]*:)?(?:test|check|assemble|build|bundle|lint)\w*|mvn (?:test|verify|package))(?:\s|$)`)

func commandEvidenceFrom(events []store.CommandEvent, lastWrite int64, truncated bool) commandEvidence {
	out := commandEvidence{Source: "runtime_tool_events", Scope: "process_status_only_not_test_verdict", WorkspaceVersion: "unknown", Freshness: "recheck_required", Truncated: truncated, Commands: []commandReceipt{}}
	open := map[[3]string]int{}
	for _, ev := range events {
		key := [3]string{ev.RunID, ev.Tool, ev.CallID}
		idx, paired := open[key]
		start := ev.Kind == "tool_execution_start"
		if start || !paired {
			idx = len(out.Commands)
			out.Commands = append(out.Commands, commandReceipt{
				tool: ev.Tool, RunID: ev.RunID, RunStatus: ev.RunStatus, Transport: ev.Transport,
				check:   lastWrite > ev.ID && checkInvocation.MatchString(strings.TrimSpace(ev.Args.Command)),
				Command: evidenceCommand(ev.Args.Command, ev.CommandTruncated), Outcome: "unconfirmed",
			})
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
			c.jobExit = ev.BackgroundExit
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
