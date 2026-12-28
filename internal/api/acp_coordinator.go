package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/sshmcp"
)

func isACPCoordinator(t *core.Task, p *core.Project, emp *core.Employee, runID string) bool {
	if runID == "" || t == nil || p == nil || !emp.IsACPEmployee() {
		return false
	}
	return emp.Role == "leader" && t.Mode == core.ModeLeader && !t.ReadOnly && t.ParentID == "" && t.Kind == "" && t.Loop == nil &&
		t.ID != "" && emp.ID != "" && t.AssignedEmployeeID == emp.ID && p.LeaderEmployeeID == emp.ID && t.ProjectID == p.ID &&
		core.AllowsToolCapability(emp.ToolCapabilities, "planning")
}

type coordinatorRuntime interface {
	ACPCoordinatorRunActive(taskID, runID string) bool
	RuntimeTool(context.Context, string, string, json.RawMessage) (any, error)
}

// A single immutable Go-owned caller per socket. No bearer token, HTTP handler,
// task/Run selector or project path is made available to the model or helper.
type coordinatorBinding struct {
	engine    coordinatorRuntime
	run       permissions.Run
	ready     func() bool // additional durable execution fence for SSH
	mu        sync.Mutex
	delegated bool
}

func (b *coordinatorBinding) call(ctx context.Context, name string, args json.RawMessage) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.delegated || ctx.Err() != nil || (b.ready != nil && !b.ready()) || !sshmcp.CoordinatorTool(name) || !b.run.AllowsTool(name) || !b.engine.ACPCoordinatorRunActive(b.run.TaskID, b.run.RunID) {
		return nil, errors.New("inactive or unauthorized coordinator call")
	}
	args, err := acpKnowledgeArgs(name, args, false)
	if err != nil {
		return nil, err
	}
	value, err := b.engine.RuntimeTool(engine.WithRuntimeRun(ctx, b.run.RunID), b.run.TaskID, name, args)
	// Seal BEFORE sending the response, across all clients/IDs and all three
	// delegation forms. Failed admission remains correctable in the same Run.
	if err == nil && (name == "delegate_task" || name == "delegate_tasks" || name == "workflow_run") {
		b.delegated = true
	}
	return value, err
}

// The catalog has already rejected model-supplied identity and capability
// fields. L1 has no host options; only L2/L3 gets Pi's paging capability.
func acpKnowledgeArgs(name string, raw json.RawMessage, member bool) (json.RawMessage, error) {
	var option string
	switch {
	case name == "memory_search":
		option = "allow_deferred"
	case member && name == sshmcp.DeliveryTool:
		// Members may never request the broader coordinator view.
		option = "reply_only"
	default:
		return raw, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("invalid BotsTeam tool arguments")
	}
	fields[option] = json.RawMessage("true")
	if member && name == sshmcp.DeliveryTool {
		// Even a root Leader can be bound to the member catalog (e.g. no planning capability).
		fields["dependency_only"] = json.RawMessage("true")
	}
	return json.Marshal(fields)
}

func (s *Server) prepareCoordinator(ctx context.Context, t *core.Task, p *core.Project, emp *core.Employee, runID string, ready func() bool) (engine.RunSetup, error) {
	if !isACPCoordinator(t, p, emp, runID) {
		return engine.RunSetup{}, nil
	}
	if s == nil || s.engine == nil {
		return engine.RunSetup{}, errors.New("coordinator runtime unavailable")
	}
	b := &coordinatorBinding{engine: s.engine, ready: ready, run: permissions.Run{TaskID: t.ID, RunID: runID, ProjectID: p.ID, EmployeeID: emp.ID, ToolCapabilities: slices.Clone(emp.ToolCapabilities)}}
	socket, close, err := sshmcp.CoordinatorHost(ctx, b.call)
	return engine.RunSetup{ACPCoordinatorSocket: socket, Cleanup: close}, err
}

// PrepareACPCoordinator binds only an admitted root ACP Leader. Direct/child ACP
// and Pi runs, including model fallbacks, never inherit this endpoint.
func (s *Server) PrepareACPCoordinator(ctx context.Context, t *core.Task, p *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
	return s.prepareCoordinator(ctx, t, p, emp, runID, nil)
}
