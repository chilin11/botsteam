package engine

import (
	"slices"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

type evidenceOwner struct {
	TaskID     string `json:"task_id"`
	EmployeeID string `json:"employee_id"`
}
type observedCommand struct {
	evidenceOwner
	Source     string `json:"source"`
	RunID      string `json:"run_id"`
	JobID      string `json:"job_id,omitempty"`
	Start      int64  `json:"start_event_id,omitempty"`
	End        int64  `json:"end_event_id,omitempty"`
	Command    string `json:"command"`
	Status     string `json:"status"`
	ExitCode   *int   `json:"exit_code"`
	Background bool   `json:"background"`
}
type reviewGate struct {
	evidenceOwner
	Status        core.TaskStatus `json:"status"`
	Verdict       string          `json:"verdict"`
	Reason        string          `json:"reason"`
	At            time.Time       `json:"at"`
	NeedsReverify bool            `json:"needs_reverify"`
}
type browserCheck struct {
	evidenceOwner
	EventID            int64     `json:"event_id"`
	RunID              string    `json:"run_id"`
	At                 time.Time `json:"at"`
	Action             string    `json:"action"`
	URL                string    `json:"url"`
	ScreenshotRetained bool      `json:"screenshot_retained"`
}
type reportedEvidence struct {
	evidenceOwner
	Source       string `json:"source"`
	TestEvidence string `json:"test_evidence"`
	Revision     int    `json:"revision"`
}
type TurnEvidence struct {
	store.RestoreImpact
	ReverifyReason   string             `json:"reverify_reason,omitempty"`
	TaskID           string             `json:"task_id"`
	ProjectID        string             `json:"project_id"`
	Scope            string             `json:"scope"`
	Truncated        bool               `json:"truncated"`
	ObservedCommands []observedCommand  `json:"observed_commands"`
	ReviewGates      []reviewGate       `json:"review_gates"`
	BrowserChecks    []browserCheck     `json:"browser_checks"`
	SelfReported     []reportedEvidence `json:"self_reported"`
	NeedsReverify    bool               `json:"needs_reverify"`
}

func (out *TurnEvidence) ApplyRestoreImpact(impact store.RestoreImpact) {
	out.RestoreImpact = impact
	if !impact.Uncertain && !impact.Reconciled && impact.Count == 0 {
		return
	}
	out.NeedsReverify = true
	out.ReverifyReason = "restored_after_verify"
	if impact.Count == 0 {
		out.ReverifyReason = "restore_reconciled"
	}
	if impact.Uncertain {
		out.ReverifyReason = "restore_uncertain"
	}
	for i := range out.ReviewGates {
		gate := &out.ReviewGates[i]
		if gate.Verdict == "APPROVE" {
			gate.NeedsReverify = true
		}
	}
}

func turnGate(t core.Task, owner evidenceOwner) reviewGate {
	reply := strings.TrimSpace(t.ResultSummary)
	first, rest, _ := strings.Cut(reply, "\n")
	first = strings.TrimSpace(first)
	g := reviewGate{evidenceOwner: owner, Status: t.Status, Verdict: "unknown", At: t.UpdatedAt}
	if t.Status == core.TaskCompleted {
		switch marker := strings.ToUpper(first); marker {
		case "APPROVE", "CHANGES_REQUESTED", "**APPROVE**", "**CHANGES_REQUESTED**":
			g.Verdict = strings.Trim(marker, "*")
			reply = strings.TrimSpace(rest)
		default:
			if strings.HasPrefix(first, reviewSkippedPrefix) {
				g.Verdict = "skipped"
			}
		}
	}
	reason, _, _ := strings.Cut(reply, "\n")
	g.Reason = store.BoundText(reason, 512)
	return g
}

// A gate reviews its own batch. Only a cited rejection, directly or via a
// completed fix in that batch, is a re-check. Shared inputs alone aren't one.
func reviewGates(rows []core.Task) map[int]reviewGate {
	gates := make(map[int]reviewGate)
	scoped := false
	var pending []int
	for i, t := range rows {
		if t.Kind != core.TaskKindReview {
			continue
		}
		g := turnGate(t, evidenceOwner{t.ID, t.AssignedEmployeeID})
		g.NeedsReverify = g.Verdict == "CHANGES_REQUESTED"
		if g.NeedsReverify {
			pending = append(pending, i)
		}
		scoped = scoped || len(t.DependencyTaskIDs) != 0
		gates[i] = g
	}
	if len(pending) == 0 || len(pending) == len(gates) {
		return gates
	}
	byID := make(map[string]int, len(rows))
	for i := range rows {
		byID[rows[i].ID] = i
	}
	for i, approval := range gates {
		if approval.Verdict != "APPROVE" {
			continue
		}
		resolve := func(j int) {
			g := gates[j]
			if g.NeedsReverify && !g.At.IsZero() && rows[j].ParentID == rows[i].ParentID && approval.At.After(g.At) {
				g.NeedsReverify = false
				gates[j] = g
			}
		}
		// Legacy turns have no gate dependencies. Preserve their unambiguous pair only.
		if !scoped && len(gates) == 2 {
			resolve(pending[0])
		}
		for _, id := range rows[i].DependencyTaskIDs {
			j, ok := byID[id]
			if !ok || rows[j].ParentID != rows[i].ParentID || rows[j].Status != core.TaskCompleted {
				continue
			}
			if rows[j].Kind == core.TaskKindReview {
				resolve(j)
				continue
			}
			// Older projections may have no fix time. A known timestamp must
			// not contradict the rejection -> fix -> recheck sequence.
			fixed := rows[j].UpdatedAt
			if !fixed.IsZero() && !approval.At.After(fixed) {
				continue
			}
			for _, source := range rows[j].DependencyTaskIDs {
				if k, ok := byID[source]; ok && (fixed.IsZero() || fixed.After(rows[k].UpdatedAt)) {
					resolve(k)
				}
			}
		}
	}
	return gates
}

// BuildTurnEvidence keeps process outcomes, reviewer decisions and claims separate.
func BuildTurnEvidence(tasks []core.Task, events []store.TurnToolEvent, jobs []store.CommandJob, truncated bool) TurnEvidence {
	out := TurnEvidence{TaskID: tasks[0].ID, ProjectID: tasks[0].ProjectID, Scope: "process_status_only_not_test_verdict", Truncated: truncated, ObservedCommands: []observedCommand{}, ReviewGates: []reviewGate{}, BrowserChecks: []browserCheck{}, SelfReported: []reportedEvidence{}}
	owners := map[string]evidenceOwner{}
	gates := reviewGates(tasks)
	for i, t := range tasks {
		owner := evidenceOwner{t.ID, t.AssignedEmployeeID}
		owners[t.ID] = owner
		if g, ok := gates[i]; ok {
			out.ReviewGates = append(out.ReviewGates, g)
			out.NeedsReverify = out.NeedsReverify || g.NeedsReverify
		}
		if h := t.Handoff; h != nil {
			body := strings.TrimSpace(h.TestEvidence)
			if body != "" && !strings.HasPrefix(body, "Engine observed") && !strings.HasPrefix(body, "Engine skipped the review gate:") {
				out.SelfReported = append(out.SelfReported, reportedEvidence{owner, "self_reported", body, h.Revision})
			}
		}
	}
	slices.SortStableFunc(out.ReviewGates, func(a, b reviewGate) int { return a.At.Compare(b.At) })
	var shell []store.CommandEvent
	type call struct{ task, run, id string }
	byID := map[int64]call{}
	starts := map[call]store.TurnToolEvent{}
	audits := map[call][]int{}
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		owner, ok := owners[e.TaskID]
		if !ok {
			continue
		}
		key := call{e.TaskID, e.RunID, e.CallID}
		if e.Kind == "browser_action" {
			if e.Status == "completed" {
				k := call{e.TaskID, e.RunID, e.Action}
				audits[k] = append(audits[k], len(out.BrowserChecks))
				out.BrowserChecks = append(out.BrowserChecks, browserCheck{evidenceOwner: owner, EventID: e.ID, RunID: e.RunID, At: e.At, Action: e.Action})
			}
			continue
		}
		switch e.Tool {
		case "bash", "powershell":
			if e.RunStatus == "" {
				continue
			}
			shell = append(shell, e.CommandEvent)
			byID[e.ID] = key
		case "Browser":
			if e.Kind == "tool_execution_start" {
				if e.CallID != "" {
					starts[key] = e
				}
				continue
			}
			start := starts[key]
			delete(starts, key)
			if e.IsError || e.Unconfirmed {
				continue
			}
			action := e.Args.Action
			if action == "" {
				action = start.Args.Action
			}
			address := browserActivityURL(e.Args.URL)
			if address == "" {
				address = browserActivityURL(start.Args.URL)
			}
			k := call{e.TaskID, e.RunID, action}
			if pending := audits[k]; len(pending) > 0 {
				out.BrowserChecks[pending[0]].URL = address
				audits[k] = pending[1:]
				continue
			}
			out.BrowserChecks = append(out.BrowserChecks, browserCheck{evidenceOwner: owner, EventID: e.ID, RunID: e.RunID, At: e.At, Action: action, URL: address})
		}
	}
	indices := map[call]int{}
	for _, c := range commandEvidenceFrom(shell, 0, truncated).Commands {
		k := byID[max(c.Start, c.End)]
		cmd := observedCommand{evidenceOwner: owners[k.task], Source: "runtime_tool_events", RunID: c.RunID, Start: c.Start, End: c.End, Command: c.Command, Status: "unknown", ExitCode: c.ExitCode}
		if c.Outcome == "exited" {
			cmd.Status = "completed"
			if *c.ExitCode != 0 {
				cmd.Status = "failed"
			}
		} else if c.End == 0 && c.RunStatus == string(core.RunRunning) {
			cmd.Status = "running"
		}
		indices[k] = len(out.ObservedCommands)
		out.ObservedCommands = append(out.ObservedCommands, cmd)
	}
	for _, j := range jobs {
		k := call{j.TaskID, j.RunID, j.ToolCallID}
		idx, ok := indices[k]
		if !ok {
			idx = len(out.ObservedCommands)
			out.ObservedCommands = append(out.ObservedCommands, observedCommand{evidenceOwner: evidenceOwner{j.TaskID, j.Owner.EmployeeID}, RunID: j.RunID, Command: "[command unavailable]"})
		}
		cmd := &out.ObservedCommands[idx]
		cmd.Source = "command_job"
		cmd.JobID = j.ID
		cmd.Background = j.Background
		cmd.ExitCode = j.ExitCode
		cmd.Status = "unknown"
		switch j.State {
		case "foreground", "background":
			if j.StartedAt != nil {
				cmd.Status = "running"
			}
		case "exited", "failed":
			if j.ExitCode != nil {
				if *j.ExitCode == 0 && j.State == "exited" {
					cmd.Status = "completed"
				} else {
					cmd.Status = "failed"
				}
			}
		}
	}
	return out
}
