package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"strings"
)

type teamMember struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Role  string `json:"role"`
	Level string `json:"level"`
	// Focus is the first paragraph of the member's role instructions, so user-added
	// Bots with custom specialties can be matched without loading full instructions.
	Focus string `json:"focus,omitempty"`
}

const memberFocusBytes = 240

func memberFocus(instructions string) string {
	text := strings.TrimSpace(instructions)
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
// A team opts in simply by having a member whose role is "reviewer".
func reviewGateMember(rows []core.Employee) *core.Employee {
	var best *core.Employee
	rank := map[string]int{"principal": 0, "senior": 1, "mid": 2, "junior": 3}
	for i := range rows {
		if rows[i].Role != "reviewer" {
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
		members = append(members, teamMember{row.ID, row.Name, row.Role, row.TaskLevel, memberFocus(row.Instructions)})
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
		leader = p.LeaderEmployeeID
	}
	out := map[string]any{"members": members, "leader_id": leader, "self_id": t.AssignedEmployeeID, "can_delegate": t.Mode == core.ModeLeader && t.AssignedEmployeeID == leader, "instruction": "Use exact member IDs with delegate_tasks for a complete multi-part plan, or delegate_task for one bounded assignment; match work to each member's role, level and focus. Do not invoke other agent frameworks or look for bots in plugin_list."}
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
	out.Truncated = len(out.Summary) != len(dep.ResultSummary)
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
