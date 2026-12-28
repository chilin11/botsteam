package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/readbatch"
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

	Tools          []string `json:"tool_capabilities"`
	ToolRuntime    string   `json:"tool_runtime,omitempty"`
	WebSearch      string   `json:"web_search"`
	BrowserRuntime string   `json:"browser_runtime"`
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

func hasReviewCapability(emp *core.Employee) bool {
	return emp.Role == "reviewer" && core.AllowsToolCapability(emp.ToolCapabilities, "review")
}

func (routes delegationRoutes) acpReviewEligible(emp *core.Employee) bool {
	return routes.acp && hasReviewCapability(emp) && (!routes.remote || core.AllowsToolCapability(emp.ToolCapabilities, "files"))
}

func (routes delegationRoutes) selectGateMember(rows []core.Employee, requestedID string) *core.Employee {
	var best *core.Employee
	rank := map[string]int{"principal": 0, "senior": 1, "mid": 2, "junior": 3}
	for i := range rows {
		if requestedID != "" && rows[i].ID != requestedID {
			continue
		}
		if !rows[i].IsEnabled() || rows[i].ID == routes.leaderID || !hasReviewCapability(&rows[i]) || (rows[i].IsACPEmployee() && !routes.acpReviewEligible(&rows[i])) {
			continue
		}
		// Local ACP cannot enforce a read-only gate. Keep it as a fallback
		// for the explicit unsupported-mode error, never ahead of eligible Pi.
		if requestedID == "" && !routes.remote && best != nil && best.IsACPEmployee() != rows[i].IsACPEmployee() {
			if best.IsACPEmployee() {
				best = &rows[i]
			}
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

func (e *Engine) routedTeamMembers(ctx context.Context, routes delegationRoutes) ([]teamMember, error) {
	rows, err := e.store.ListEmployees(ctx)
	if err != nil {
		return nil, err
	}
	return e.teamMembersFromRows(routes, rows), nil
}

func (e *Engine) routedTeamAndGate(ctx context.Context, routes delegationRoutes) ([]teamMember, string, error) {
	rows, err := e.store.ListEmployees(ctx)
	if err != nil {
		return nil, "", err
	}
	return e.teamMembersFromRows(routes, rows), reviewGateFromRows(routes, rows), nil
}

func (e *Engine) teamMembersFromRows(routes delegationRoutes, rows []core.Employee) []teamMember {
	members := make([]teamMember, 0, len(rows))
	// Browser availability reads the install and PATH; resolve it once per roster.
	acpBrowser, acpBrowserKnown := "", false
	for _, row := range rows {
		actual := &row
		// The roster includes the active ACP leader as self, never as an
		// eligible delegation target (routes.available still rejects it).
		self := actual.IsACPEmployee() && actual.Role == "leader" && routes.acp && routes.leaderID == actual.ID && actual.IsEnabled() && core.AllowsToolCapability(actual.ToolCapabilities, "planning")
		if !self && routes.available(actual, nil) != nil {
			continue // unavailable members are not listed; no other Bot substitutes
		}
		tools := []string{}
		runtime, search, browser := "pi", "host", "none"
		if actual.IsACPEmployee() && routes.remote {
			runtime, tools, search = "antigravity_ssh_mcp", sshMCPGroups(actual), "none"
		} else if actual.IsACPEmployee() {
			runtime, search = "antigravity", "native"
			tools = []string{"files", "shell"} // native agy tools, not BotsTeam grants
			if routes.browserWorkspace && core.AllowsToolCapability(actual.ToolCapabilities, "browser") {
				if !acpBrowserKnown && e.opts.ACPBrowserMode != nil {
					acpBrowser, acpBrowserKnown = e.opts.ACPBrowserMode(), true
				}
				if acpBrowser == "panel" || acpBrowser == "headless" {
					browser = acpBrowser
					tools = append(tools, "browser")
				}
			}
		} else {
			if routes.remote {
				runtime = "pi_ssh"
			}
			if (routes.remote || routes.browserWorkspace) && core.AllowsToolCapability(actual.ToolCapabilities, "browser") {
				browser = "panel_if_online"
			}
			for _, group := range []string{"files", "shell", "browser", "computer", "review", "planning"} {
				if core.AllowsToolCapability(actual.ToolCapabilities, group) && (group != "planning" || actual.Role == "leader") {
					tools = append(tools, group)
				}
			}
		}
		if actual.IsACPEmployee() && routes.remote && routes.acpReviewEligible(actual) {
			tools = append(tools, "review")
		}
		if self {
			tools = append(tools, "planning")
		}
		focus := row.DispatchFocus
		if focus == "" {
			focus = memberFocus(row.Instructions)
		}
		members = append(members, teamMember{ID: row.ID, Name: row.Name, Role: row.Role, Level: actual.TaskLevel, Focus: focus, Tools: tools, ToolRuntime: runtime, WebSearch: search, BrowserRuntime: browser})
	}
	return members
}
func (e *Engine) teamDirectory(ctx context.Context, t *core.Task) (any, error) {
	p, err := e.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return nil, err
	}
	routes := e.routesFor(ctx, t, p)
	members, gate, err := e.routedTeamAndGate(ctx, routes)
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
	instruction := "Use exact member IDs. An explicit user assignment overrides default role, focus and level routing. For unnamed work compare eligible members against the acceptance criterion, focus, exclusions and indispensable tools. Profiles describe their owners, not which titles must receive other tasks. Never invent a replacement. Tool groups do not grant permissions. web_search=host uses the configured Pi search provider; native includes Antigravity URL reading. panel_if_online needs the Electron host. Automatic review gates have no search or browser."
	if remoteProject(p) {
		instruction += " Pi SSH uses host search and the local Browser panel with remote port forwarding, not BrowserPreview. antigravity_ssh_mcp members use only the listed SSH tool groups. Files includes versioned writes with project approval; shell requires remote shell approval. Do not assign browser or local desktop work to them."
	} else {
		instruction += " For Antigravity, browser_runtime=panel means the member drives this chat's Browser panel page with the user's Browser grants; browser_runtime=headless means ACP prepares isolated browser MCP tools automatically. Describe the interaction, not how to attach to Chrome. Static source research need not require interactive browser control."
	}
	out := map[string]any{"members": members, "leader_id": leader, "self_id": t.AssignedEmployeeID, "can_delegate": t.Mode == core.ModeLeader && t.AssignedEmployeeID == leader, "instruction": instruction}
	if gate != "" {
		out["review_gate_member_id"] = gate
	}
	return out, nil
}

// dependencyOutcome carries the entire saved reply plus bounded ancillary metadata.
const (
	dependencyInline      = "inline"
	dependencyUnavailable = "unavailable"
)

type dependencyOutcome struct {
	TaskID        string             `json:"task_id"`
	Title         string             `json:"title"`
	EmployeeID    string             `json:"member_id"`
	Reply         string             `json:"reply,omitempty"`
	ReplyMode     string             `json:"reply_mode"`
	Revision      int                `json:"revision,omitempty"` // consumed handoff version
	APISpec       string             `json:"api_spec,omitempty"`
	ChangedFiles  []string           `json:"changed_files,omitempty"`
	Evidence      string             `json:"evidence,omitempty"`
	Blockers      string             `json:"blockers,omitempty"`
	SuggestedRead *readbatch.Request `json:"suggested_read_batch,omitempty"`
	Truncated     bool               `json:"truncated,omitempty"`
}

func compactDependency(dep *core.Task) dependencyOutcome {
	out := dependencyOutcome{TaskID: dep.ID, Title: store.BoundText(dep.Title, 512), EmployeeID: dep.AssignedEmployeeID, ReplyMode: dependencyUnavailable}
	out.Truncated = out.Title != dep.Title
	if h := dep.Handoff; h != nil {
		out.Revision = h.Revision
		out.APISpec = store.BoundText(h.APISpec, 1024)
		out.Evidence, out.Blockers = store.BoundText(h.TestEvidence, 400), store.BoundText(h.UnresolvedIssues, 600)
		out.Truncated = out.Truncated || out.APISpec != h.APISpec || out.Evidence != h.TestEvidence || out.Blockers != h.UnresolvedIssues || strings.HasSuffix(out.Evidence, "\n[bounded]") || strings.HasSuffix(out.Blockers, "\n[bounded]")
		for i, path := range h.ChangedFiles {
			if i == 40 {
				out.Truncated = true
				break
			}
			short := store.BoundText(path, 256)
			out.Truncated = out.Truncated || short != path
			out.ChangedFiles = append(out.ChangedFiles, short)
		}
	}
	return out
}

// The budget applies only to metadata, not to the text a member needs to do the work.
const dependencyMetadataBudget = 16 * 1024

func boundDependencyMetadata(list []dependencyOutcome, budget int) []dependencyOutcome {
	metadata := make([]dependencyOutcome, len(list))
	size := func() int {
		copy(metadata, list)
		for i := range metadata {
			metadata[i].Reply = ""
		}
		raw, _ := json.Marshal(metadata)
		return len(raw)
	}
	if size() <= budget {
		return list
	}
	for i := range list {
		list[i].SuggestedRead = nil
	}
	for guard := 0; size() > budget && guard < 64; guard++ {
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

func (e *Engine) reviewGateID(ctx context.Context, routes delegationRoutes) string {
	rows, err := e.store.ListEmployees(ctx)
	if err != nil {
		return ""
	}
	return reviewGateFromRows(routes, rows)
}
func reviewGateFromRows(routes delegationRoutes, rows []core.Employee) string {
	if reviewer := routes.selectGateMember(rows, ""); reviewer != nil && (routes.remote || !reviewer.IsACPEmployee()) {
		return reviewer.ID
	}
	return ""
}
