package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"strings"
)

type teamMember struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Role  string `json:"role"`
	Level string `json:"level"`
	// Prefer the public routing brief; legacy profiles use the first instruction paragraph.
	Focus string `json:"focus,omitempty"`

	Tools []string `json:"tool_capabilities"`
}

const memberFocusBytes = 240

func memberFocus(instructions string) string {
	text := strings.TrimSpace(strings.ReplaceAll(instructions, "\r\n", "\n"))
	if i := strings.Index(text, "\n\n"); i >= 0 {
		text = text[:i]
	}
	text = strings.Join(strings.Fields(text), " ")
	if bounded := store.BoundText(text, memberFocusBytes); len(bounded) != len(text) {
		return bounded + "…"
	}
	return text
}

// reviewGateMember returns the reviewer used for automatic review gates, or nil.
// A team opts in with a reviewer whose review capability is enabled.
func reviewGateMember(rows []core.Employee) *core.Employee {
	return selectGateMember(rows, "")
}

func selectGateMember(rows []core.Employee, requestedID string) *core.Employee {
	var best *core.Employee
	rank := map[string]int{"principal": 0, "senior": 1, "mid": 2, "junior": 3}
	for i := range rows {
		if requestedID != "" && rows[i].ID != requestedID {
			continue
		}
		if !rows[i].IsEnabled() || rows[i].Role != "reviewer" || !core.AllowsToolCapability(rows[i].ToolCapabilities, "review") {
			continue
		}
		r, ok := rank[rows[i].TaskLevel]
		if !ok {
			r = 2
		}
		if best == nil || r < rank[best.TaskLevel] {
			best = &rows[i]
		}
	}
	return best
}

func (e *Engine) teamMembers(ctx context.Context) ([]teamMember, error) {
	rows, err := e.store.ListEmployees(ctx)
	if err != nil {
		return nil, err
	}
	members := make([]teamMember, 0, len(rows))
	for _, row := range rows {
		if !row.IsEnabled() {
			continue
		}
		tools := []string{}
		for _, group := range []string{"files", "shell", "browser", "computer", "review", "planning"} {
			if core.AllowsToolCapability(row.ToolCapabilities, group) && (group != "planning" || row.Role == "leader") {
				tools = append(tools, group)
			}
		}
		focus := row.DispatchFocus
		if focus == "" {
			focus = memberFocus(row.Instructions)
		}
		members = append(members, teamMember{ID: row.ID, Name: row.Name, Role: row.Role, Level: row.TaskLevel, Focus: focus, Tools: tools})
	}
	return members, nil
}
func (e *Engine) teamDirectory(ctx context.Context, t *core.Task) (any, error) {
	members, err := e.teamMembers(ctx)
	if err != nil {
		return nil, err
	}
	p, err := e.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return nil, err
	}
	leader := ""
	if p != nil {
		for _, member := range members {
			if member.ID == p.LeaderEmployeeID {
				leader = member.ID
				break
			}
		}
	}
	out := map[string]any{"members": members, "leader_id": leader, "self_id": t.AssignedEmployeeID, "can_delegate": t.Mode == core.ModeLeader && t.AssignedEmployeeID == leader, "instruction": "Use exact member IDs. Match the requested outcome to focus, exclusions and indispensable tool groups across the whole roster, not preset titles. Level breaks ties within a responsibility. Honor explicit choices; report a mismatch instead of silently substituting. Tool groups do not grant project permissions."}
	if id := e.reviewGateID(ctx); id != "" {
		out["review_gate_member_id"] = id
	}
	return out, nil
}

// dependencyOutcome is the compact upstream delivery given to a downstream worker.
// The summary appears once (the handoff copy is not repeated) and every field is bounded.
type dependencyOutcome struct {
	TaskID       string   `json:"task_id"`
	Title        string   `json:"title"`
	EmployeeID   string   `json:"member_id"`
	Summary      string   `json:"summary"`
	Revision     int      `json:"revision,omitempty"` // consumed handoff version
	ChangedFiles []string `json:"changed_files,omitempty"`
	Evidence     string   `json:"evidence,omitempty"`
	Blockers     string   `json:"blockers,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
}

func compactDependency(dep *core.Task) dependencyOutcome {
	out := dependencyOutcome{TaskID: dep.ID, Title: store.BoundText(dep.Title, 512), EmployeeID: dep.AssignedEmployeeID, Summary: store.BoundText(dep.ResultSummary, 4000)}
	out.Truncated = len(out.Summary) != len(dep.ResultSummary) || strings.HasSuffix(dep.ResultSummary, "\n[bounded]")
	if h := dep.Handoff; h != nil {
		out.Revision = h.Revision
		out.Evidence, out.Blockers = store.BoundText(h.TestEvidence, 400), store.BoundText(h.UnresolvedIssues, 600)
		for i, path := range h.ChangedFiles {
			if i == 40 {
				out.Truncated = true
				break
			}
			out.ChangedFiles = append(out.ChangedFiles, store.BoundText(path, 256))
		}
	}
	return out
}

// dependencyBudget bounds all dependency outcomes in one task context. A review gate
// can depend on eight siblings; without a total cap it would receive tens of KiB.
const dependencyBudget = 16 * 1024

// boundDependencies shrinks the largest summaries first, then file lists and notes,
// marking each shortened outcome truncated so the member can call task_result.
func boundDependencies(list []dependencyOutcome, budget int) []dependencyOutcome {
	size := func() int { raw, _ := json.Marshal(list); return len(raw) }
	for guard := 0; size() > budget && guard < 64; guard++ {
		largest := -1
		for i := range list {
			if len(list[i].Summary) > 400 && (largest < 0 || len(list[i].Summary) > len(list[largest].Summary)) {
				largest = i
			}
		}
		if largest >= 0 {
			list[largest].Summary = store.BoundText(list[largest].Summary, len(list[largest].Summary)/2)
			list[largest].Truncated = true
			continue
		}
		changed := false
		for i := range list {
			if len(list[i].ChangedFiles) > 8 {
				list[i].ChangedFiles, list[i].Truncated, changed = list[i].ChangedFiles[:8], true, true
			}
			if len(list[i].Evidence) > 160 || len(list[i].Blockers) > 240 {
				list[i].Evidence, list[i].Blockers = store.BoundText(list[i].Evidence, 160), store.BoundText(list[i].Blockers, 240)
				list[i].Truncated, changed = true, true
			}
		}
		if !changed {
			break
		}
	}
	// Floors reached but still too large (many long paths): keep the task IDs and
	// shrink file lists, then paths and summaries, until the JSON fits.
	for guard := 0; size() > budget && guard < 64; guard++ {
		changed := false
		for i := range list {
			if n := len(list[i].ChangedFiles); n > 1 {
				list[i].ChangedFiles, list[i].Truncated, changed = list[i].ChangedFiles[:n/2], true, true
			}
		}
		if changed {
			continue
		}
		for i := range list {
			for j, path := range list[i].ChangedFiles {
				if len(path) > 96 {
					list[i].ChangedFiles[j], list[i].Truncated, changed = store.BoundText(path, 96), true, true
				}
			}
			if len(list[i].Summary) > 120 {
				list[i].Summary, list[i].Truncated, changed = store.BoundText(list[i].Summary, len(list[i].Summary)/2), true, true
			}
			if len(list[i].Title) > 120 {
				list[i].Title, list[i].Truncated, changed = store.BoundText(list[i].Title, 120), true, true
			}
		}
		if !changed {
			break
		}
	}
	return list
}

func (e *Engine) reviewGateID(ctx context.Context) string {
	rows, err := e.store.ListEmployees(ctx)
	if err != nil {
		return ""
	}
	if reviewer := reviewGateMember(rows); reviewer != nil {
		return reviewer.ID
	}
	return ""
}
