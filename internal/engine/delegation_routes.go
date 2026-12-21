package engine

import (
	"context"
	"fmt"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// delegationRoutes decides which members can take delegated work right now.
type delegationRoutes struct {
	acp              bool
	remote           bool
	browserWorkspace bool
	leaderID         string
}

func (e *Engine) routesFor(ctx context.Context, t *core.Task, p *core.Project) delegationRoutes {
	if p == nil || t == nil || t.ParentID != "" || t.Kind != "" || t.Loop != nil || t.Mode != core.ModeLeader || t.AssignedEmployeeID != p.LeaderEmployeeID {
		return delegationRoutes{}
	}
	remote := remoteProject(p)
	accountOK := e.opts.ACPLocalAdmission == nil || e.opts.ACPLocalAdmission() == nil
	return delegationRoutes{leaderID: p.LeaderEmployeeID, remote: remote, browserWorkspace: !remote && !core.IsDirectorylessProject(p) && core.LocalRootUnavailable(p) == nil, acp: accountOK && scopeOf(ctx).leads(t) && e.opts.ACPTransport != nil && (!remote || e.sshMCPAvailable())}
}

func (r delegationRoutes) available(emp *core.Employee, a *WorkAssessment) error {
	return r.availableFor(emp, a, false)
}

func (r delegationRoutes) availableFor(emp *core.Employee, a *WorkAssessment, readOnly bool) error {
	if err := r.baseRoute(emp); err != nil {
		return err
	}
	return r.nodeTools(emp, a, readOnly)
}
func (r delegationRoutes) baseRoute(emp *core.Employee) error {
	if err := store.CheckDispatchEmployee(emp); err != nil {
		return err
	}
	if emp.IsACPEmployee() && (!r.acp || emp.IsCoordinator() || r.remote && !remoteACPProfile(emp)) {
		return core.ErrACPSolo
	}
	return nil
}
func (r delegationRoutes) nodeTools(emp *core.Employee, a *WorkAssessment, readOnly bool) error {
	if emp.IsACPEmployee() {
		if r.remote {
			if readOnly && !core.AllowsToolCapability(emp.ToolCapabilities, "files") {
				return fmt.Errorf("%s lacks required SSH MCP tool group \"files\" for a read_only task; check team_list before assigning", emp.Name)
			}
			if a != nil {
				for _, group := range a.RequiredTools {
					if (group != "files" && group != "shell") || !core.AllowsToolCapability(emp.ToolCapabilities, group) {
						return fmt.Errorf("%s lacks required SSH MCP tool group %q; check team_list before assigning", emp.Name, group)
					}
				}
			}
		}
		return nil
	}
	if a != nil {
		for _, group := range a.RequiredTools {
			if !core.AllowsToolCapability(emp.ToolCapabilities, group) {
				return fmt.Errorf("%s lacks required tool group %q; check team_list and the task scope before assigning", emp.Name, group)
			}
		}
	}
	return nil
}

type delegationTarget struct {
	*core.Employee
	allowACP bool // this authenticated assignment, including its indispensable tool groups
}

func (e *Engine) delegationEmployee(ctx context.Context, parent *core.Task, j *job, id string, workflow bool, a *WorkAssessment) (*delegationTarget, error) {
	return e.delegationEmployeeFor(ctx, parent, j, id, workflow, a, false)
}

func (e *Engine) delegationEmployeeFor(ctx context.Context, parent *core.Task, j *job, id string, workflow bool, a *WorkAssessment, readOnly bool) (*delegationTarget, error) {
	emp, err := e.dispatchEmployee(ctx, id)
	if err != nil {
		return nil, err
	}
	p, err := e.store.GetProject(ctx, parent.ProjectID)
	if err != nil {
		return nil, err
	}
	if emp.IsACPEmployee() || core.IsACPProvider(emp.FallbackProviderID) {
		if ref, err := e.store.TaskExecution(ctx, parent.ID); err == nil && ref.BindingID != "" {
			return nil, store.ErrIsolationACP
		}
	}
	r := e.routesFor(ctx, parent, p)
	if workflow || j == nil || j.ctx.Err() != nil {
		r = delegationRoutes{}
	} else {
		r.acp = r.acp && scopeOf(j.ctx).leads(parent)
	}
	route, err := r.memberRoute(emp)
	if err != nil {
		return nil, err
	}
	return route.target(a, readOnly)
}

// Only provider eligibility is shared. The primary and backup tool grants belong to one node.
type memberRoute struct {
	routes         delegationRoutes
	member, backup *core.Employee
}

func (r delegationRoutes) memberRoute(emp *core.Employee) (memberRoute, error) {
	if err := r.baseRoute(emp); err != nil {
		return memberRoute{}, err
	}
	route := memberRoute{routes: r, member: emp}
	if !emp.IsACPEmployee() && emp.HasFallbackModel() && core.IsACPProvider(emp.FallbackProviderID) {
		backup := *emp
		backup.ProviderID, backup.ModelID = emp.FallbackProviderID, emp.FallbackModelID
		if r.baseRoute(&backup) == nil {
			route.backup = &backup
		}
	}
	return route, nil
}
func (m memberRoute) target(a *WorkAssessment, readOnly bool) (*delegationTarget, error) {
	if err := m.routes.nodeTools(m.member, a, readOnly); err != nil {
		return nil, err
	}
	allowACP := m.member.IsACPEmployee() || m.backup != nil && m.routes.nodeTools(m.backup, a, readOnly) == nil
	return &delegationTarget{Employee: m.member, allowACP: allowACP}, nil
}
