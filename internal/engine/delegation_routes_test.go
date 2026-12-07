package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

// Ordinary unscoped roster used by legacy engine fixtures.
func (e *Engine) teamMembers(ctx context.Context) ([]teamMember, error) {
	return e.routedTeamMembers(ctx, delegationRoutes{})
}

// A member that cannot take delegated work is never replaced by another Bot,
// even when it has a fallback model: that model only serves this same Bot.
func TestDelegationNeverSubstitutesAnotherBot(t *testing.T) {
	workspace := &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/srv/work", RootIdentity: "stable", OS: "linux", Arch: "amd64"}
	e, db, parent, j := planFixtureAt(t, core.ModeLeader, "bot_leader", workspace)
	ctx := context.Background()
	primary, _ := db.GetEmployee(ctx, "bot_frontend")
	primary.ProviderID, primary.FallbackProviderID, primary.FallbackModelID = core.ACPProviderID, "fixture", "gpt-fixture"
	if err := db.UpsertEmployee(ctx, primary); err != nil {
		t.Fatal(err)
	}
	ctx = context.WithValue(ctx, acpScopeKey{}, acpScope{task: parent.ID, leader: true})
	e.opts.ACPTransport = func(func(string) string) piruntime.TransportFactory {
		t.Fatal("must not start ACP for SSH")
		return nil
	}
	directory, err := e.teamDirectory(ctx, parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range directory.(map[string]any)["members"].([]teamMember) {
		if m.ID == primary.ID {
			t.Fatalf("unavailable SSH ACP member advertised: %+v", m)
		}
	}
	if raw, _ := json.Marshal(directory); strings.Contains(string(raw), "runs_as") || strings.Contains(directory.(map[string]any)["instruction"].(string), "runs_as") {
		t.Fatalf("directory still describes Bot substitution: %s", raw)
	}
	if _, err := e.delegationEmployee(ctx, parent, j, primary.ID, false, nil); !errors.Is(err, core.ErrACPSolo) {
		t.Fatal(err)
	}
	work := assessedWork("one", primary.ID, "routine", "Read a file")
	if child, err := e.delegateSubtask(ctx, parent.ID, primary.ID, work.Title, work.Description, nil, work.Assessment); err == nil {
		t.Fatalf("substituted another Bot: %+v", child)
	}
	if _, err := e.DelegatePlan(ctx, parent.ID, DelegationPlan{ID: "p", Summary: "s", Tasks: []PlannedWork{work}}); err == nil {
		t.Fatal("plan substituted another Bot")
	}
	// A missing tool group is reported, never routed to a better-equipped Bot.
	backend, _ := db.GetEmployee(ctx, "bot_backend_senior")
	backend.ToolCapabilities = []string{"files"}
	if err := db.UpsertEmployee(ctx, backend); err != nil {
		t.Fatal(err)
	}
	if got, err := e.delegationEmployee(ctx, parent, j, backend.ID, false, &WorkAssessment{RequiredTools: []string{"shell"}}); err == nil {
		t.Fatalf("missing tool admitted: %+v", got)
	}
	if got, err := e.delegationEmployee(ctx, parent, j, backend.ID, false, &WorkAssessment{RequiredTools: []string{"files"}}); err != nil || got.ID != backend.ID {
		t.Fatal(got, err)
	}
}

func TestInteractiveSSHMCPRoutes(t *testing.T) {
	workspace := &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/project", RootIdentity: "stable", OS: "linux", Arch: "amd64"}
	e, db, parent, _ := planFixtureAt(t, core.ModeLeader, "bot_leader", workspace)
	ctx := context.Background()
	ui := context.WithValue(ctx, interactiveMacKey{}, true)
	p, _ := db.GetProject(ctx, parent.ProjectID)
	primary, _ := db.GetEmployee(ctx, "bot_frontend")
	primary.ProviderID, primary.FallbackProviderID, primary.FallbackModelID = core.ACPProviderID, "fixture", "gpt-fixture"
	primary.ToolCapabilities = []string{"files"}
	if err := db.UpsertEmployee(ctx, primary); err != nil {
		t.Fatal(err)
	}
	e.opts.ACPTransport = func(func(string) string) piruntime.TransportFactory { return nil }
	e.opts.ACPBrowserMode = func() string { t.Fatal("must not load browser for SSH ACP"); return "headless" }
	ready := false
	e.opts.SSHMCPAvailable = func() bool { return ready }
	if _, err := e.submitEmployee(ui, primary.ID, core.ModeDirect, false, true); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("runtime absent: %v", err)
	}
	ready = true
	if _, err := e.submitEmployee(ui, primary.ID, core.ModeDirect, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.submitEmployee(ctx, primary.ID, core.ModeDirect, false, true); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("unscoped direct: %v", err)
	}
	if _, err := e.submitEmployee(ui, primary.ID, core.ModeDirect, true, true); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("SSH ACP Loop: %v", err)
	}
	root := &core.Task{ID: "root", Mode: core.ModeDirect}
	if err := e.acpRunAllowed(acpRootContext(ui, root, p), root, primary, true); err != nil {
		t.Fatal(err)
	}
	// A live interactive SSH coordinator can delegate to the same ACP Bot.
	// No grant is manufactured for raw jobs, workflows or other task IDs.
	leads := acpRootContext(ui, parent, p)
	grant := &job{ctx: leads}
	if !scopeOf(leads).leads(parent) || !e.routesFor(leads, parent, p).acp {
		t.Fatal("interactive SSH coordinator did not get the ACP route")
	}
	files := &WorkAssessment{RequiredTools: []string{"files"}}
	if actual, err := e.delegationEmployee(leads, parent, grant, primary.ID, false, files); err != nil || actual.ID != primary.ID || !actual.IsACPEmployee() {
		t.Fatalf("file work did not route to the ACP member: %+v, %v", actual, err)
	}
	for _, group := range []string{"shell", "browser", "computer"} {
		if actual, err := e.delegationEmployee(leads, parent, grant, primary.ID, false, &WorkAssessment{RequiredTools: []string{group}}); err == nil {
			t.Fatalf("unavailable %s group admitted: %+v", group, actual)
		}
	}
	for _, tc := range []struct {
		request  context.Context
		job      *job
		workflow bool
	}{{ctx, grant, false}, {leads, &job{ctx: ctx}, false}, {leads, grant, true}} {
		if _, err := e.delegationEmployee(tc.request, parent, tc.job, primary.ID, tc.workflow, files); !errors.Is(err, core.ErrACPSolo) {
			t.Fatalf("unscoped SSH ACP delegation: %v", err)
		}
	}
	child := &core.Task{ID: "child", ParentID: parent.ID, Mode: core.ModeDirect}
	childCtx := acpChildContext(leads, child, true)
	if err := e.acpRunAllowed(childCtx, child, primary, true); err != nil {
		t.Fatalf("interactive SSH child ACP run blocked: %v", err)
	}
	if err := e.acpRunAllowed(leads, child, primary, true); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("SSH child used the coordinator's grant directly: %v", err)
	}
	wrong := *child
	wrong.ID = "unrelated"
	if err := e.acpRunAllowed(childCtx, &wrong, primary, true); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("SSH child grant leaked to another task: %v", err)
	}
	wrong.ID, wrong.Kind = child.ID, core.TaskKindReview
	if err := e.acpRunAllowed(childCtx, &wrong, primary, true); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("ordinary member impersonated a review gate: %v", err)
	}
	for _, role := range []string{"leader", " Coordinator "} {
		bad := *primary
		bad.Role = role
		if err := e.acpRunAllowed(childCtx, child, &bad, true); err == nil {
			t.Fatalf("role %q accepted as a delegated SSH ACP member", role)
		}
	}
	reviewer := *primary
	reviewer.Role = "reviewer"
	if err := e.acpRunAllowed(acpRootContext(ui, root, p), root, &reviewer, true); err != nil {
		t.Fatalf("review role blocked ordinary SSH direct chat: %v", err)
	}
	if err := e.acpRunAllowed(childCtx, child, &reviewer, true); err != nil {
		t.Fatalf("review role blocked ordinary SSH delegated work: %v", err)
	}
	rows, err := e.routedTeamMembers(leads, e.routesFor(leads, parent, p))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range rows {
		if m.ID == primary.ID {
			found = true
			if m.ToolRuntime != "antigravity_ssh_mcp" || m.BrowserRuntime != "none" || len(m.Tools) != 1 || m.Tools[0] != "files" {
				t.Fatalf("SSH ACP tool groups advertised incorrectly: %+v", m)
			}
		}
	}
	if !found {
		t.Fatal("SSH ACP member missing from eligible team")
	}
	// Direct chat: the same role tool groups as native Remote SSH.
	for _, tc := range []struct {
		caps []string
		ok   bool
	}{
		{nil, true}, {[]string{"files"}, true}, {[]string{"shell"}, true},
		{[]string{"shell", "browser"}, true}, {[]string{}, false}, {[]string{"browser"}, false},
	} {
		primary.ToolCapabilities = tc.caps
		if err := db.UpsertEmployee(ctx, primary); err != nil {
			t.Fatal(err)
		}
		if _, err := e.submitEmployee(ui, primary.ID, core.ModeDirect, false, true); (err == nil) != tc.ok {
			t.Fatalf("direct caps %v: %v", tc.caps, err)
		}
	}
	ready = false
	primary.ToolCapabilities = nil
	if err := e.acpRunAllowed(acpRootContext(ui, root, p), root, primary, true); !errors.Is(err, core.ErrACPSolo) {
		t.Fatalf("runtime removed after admission: %v", err)
	}
	if e.routesFor(leads, parent, p).acp || e.ACPSSHMCPAvailable(ui) {
		t.Fatal("advertised removed runtime")
	}
}
