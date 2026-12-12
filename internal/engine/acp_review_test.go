package engine

import (
	"context"
	"errors"
	"slices"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func TestLocalMixedReviewGatePrefersPi(t *testing.T) {
	e, db, parent, job := planFixture(t)
	ctx := context.WithValue(t.Context(), acpScopeKey{}, acpScope{task: parent.ID, leader: true})
	job.ctx = context.WithValue(job.ctx, acpScopeKey{}, scopeOf(ctx))
	e.opts.ACPTransport = func(func(string) string) piruntime.TransportFactory { return nil }
	acp, err := db.GetEmployee(ctx, "bot_reviewer")
	if err != nil || acp == nil {
		t.Fatal(acp, err)
	}
	pi := *acp
	pi.ID, pi.Name, pi.TaskLevel = "pi_reviewer", "Pi reviewer", "junior"
	acp.ProviderID, acp.ModelID, acp.TaskLevel = core.ACPProviderID, "fixture", "principal"
	if err := db.UpsertEmployee(ctx, acp); err != nil {
		t.Fatal(err)
	}
	plan := implementationOnlyPlan("mixed-review")
	plan.Review = true
	if _, err := e.DelegatePlan(ctx, parent.ID, plan); !errors.Is(err, ErrLocalACPReviewUnsupported) {
		t.Fatal("ACP-only local review must fail closed", err)
	}
	if err := db.UpsertEmployee(ctx, &pi); err != nil {
		t.Fatal(err)
	}
	plan.ReviewerID = acp.ID
	if _, err := e.DelegatePlan(ctx, parent.ID, plan); !errors.Is(err, ErrLocalACPReviewUnsupported) {
		t.Fatal("explicit local ACP choice must not be substituted", err)
	}
	dir, err := e.teamDirectory(ctx, parent)
	if err != nil || dir.(map[string]any)["review_gate_member_id"] != pi.ID {
		t.Fatalf("expected Pi default reviewer: %+v, %v", dir, err)
	}
	plan.ReviewerID = ""
	receipt, err := e.DelegatePlan(ctx, parent.ID, plan)
	if err != nil || len(receipt.Tasks) != 3 {
		t.Fatal(receipt, err)
	}
	if gate := receipt.Tasks[2]; gate.EmployeeID != pi.ID || gate.Kind != core.TaskKindReview || !gate.ReadOnly {
		t.Fatalf("unexpected default gate: %+v", gate)
	}
}

func TestACPReviewGateAndOrdinaryDispatch(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "local"
		var workspace *core.WorkspaceRef
		if remote {
			name = "ssh"
			workspace = &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/project", RootIdentity: "stable", OS: "linux", Arch: "amd64"}
		}
		t.Run(name, func(t *testing.T) {
			e, db, parent, job := planFixtureAt(t, core.ModeLeader, "bot_leader", workspace)
			ctx := t.Context()
			reviewer, err := db.GetEmployee(ctx, "bot_reviewer")
			if err != nil || reviewer == nil {
				t.Fatal(reviewer, err)
			}
			reviewer.ProviderID, reviewer.ModelID = core.ACPProviderID, "fixture"
			reviewer.ToolCapabilities = []string{"files", "shell", "review"}
			if err = db.UpsertEmployee(ctx, reviewer); err != nil {
				t.Fatal(err)
			}
			e.opts.ACPTransport = func(func(string) string) piruntime.TransportFactory { return nil }
			e.opts.SSHMCPAvailable = func() bool { return true }
			lead := context.WithValue(ctx, acpScopeKey{}, acpScope{task: parent.ID, leader: true})
			job.ctx = context.WithValue(job.ctx, acpScopeKey{}, scopeOf(lead))
			p, err := db.GetProject(ctx, parent.ProjectID)
			if err != nil {
				t.Fatal(err)
			}
			plan := implementationOnlyPlan("reviewed")
			plan.Review = true
			if _, err = e.DelegatePlan(ctx, parent.ID, plan); err == nil {
				t.Fatal("unscoped dispatch accepted an ACP review gate")
			}
			if remote {
				noFiles := *reviewer
				noFiles.ToolCapabilities = []string{"review", "shell"}
				routes := e.routesFor(lead, parent, p)
				if routes.available(&noFiles, nil) != nil || routes.acpReviewEligible(&noFiles) {
					t.Fatal("SSH shell-only member must be eligible for ordinary work but not review")
				}
			}
			dir, err := e.teamDirectory(lead, parent)
			if err != nil || (dir.(map[string]any)["review_gate_member_id"] == reviewer.ID) != remote {
				t.Fatalf("missing default reviewer: %+v, %v", dir, err)
			}
			if !slices.ContainsFunc(dir.(map[string]any)["members"].([]teamMember), func(m teamMember) bool {
				return m.ID == reviewer.ID && slices.Contains(m.Tools, "review") == remote && slices.Contains(m.Tools, "shell")
			}) {
				t.Fatal("review capability lost ordinary tools")
			}
			if !remote {
				for _, id := range []string{"", reviewer.ID} {
					plan.ReviewerID = id
					if _, err := e.DelegatePlan(lead, parent.ID, plan); !errors.Is(err, ErrLocalACPReviewUnsupported) {
						t.Fatal("local gate did not fail closed", err)
					}
				}
				if children, err := db.ListSubtasks(ctx, parent.ID); err != nil || len(children) != 0 {
					t.Fatal("unsupported gate left partial work", err)
				}
			} else {
				plan.ReviewerID = reviewer.ID
				receipt, err := e.DelegatePlan(lead, parent.ID, plan)
				if err != nil || len(receipt.Tasks) != 3 {
					t.Fatal(receipt, err)
				}
				gate := receipt.Tasks[2]
				task, err := db.GetTask(ctx, gate.TaskID)
				if err != nil || !gate.ReadOnly || task == nil || !task.ReadOnly || task.Kind != core.TaskKindReview || task.AssignedEmployeeID != reviewer.ID || !slices.Equal(task.DependencyTaskIDs, []string{receipt.Tasks[0].TaskID, receipt.Tasks[1].TaskID}) {
					t.Fatalf("invalid review task: %+v %+v %v", gate, task, err)
				}
				e.mu.Lock()
				grant := e.jobs[gate.TaskID].ctx
				e.mu.Unlock()
				if err := e.acpRunAllowed(grant, task, reviewer, remote); err != nil {
					t.Fatal("persisted review gate cannot start", err)
				}
				if err := e.acpRunAllowed(lead, task, reviewer, remote); !errors.Is(err, core.ErrACPSolo) {
					t.Fatal("gate could use parent's scope", err)
				}
			}
			plain := implementationOnlyPlan("ordinary")
			plain.Tasks[0].EmployeeID = reviewer.ID
			receipt, err := e.DelegatePlan(lead, parent.ID, plain)
			if err != nil || receipt.Tasks[0].EmployeeID != reviewer.ID || receipt.Tasks[0].ReadOnly {
				t.Fatal("ordinary assignment blocked or made read-only", receipt, err)
			}
		})
	}
}
