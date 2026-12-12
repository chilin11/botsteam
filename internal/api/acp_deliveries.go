package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/sshmcp"
)

// prepareACPTeamTools binds the coordinator catalog for an admitted ACP
// coordinator, and the fixed member catalog (upstream deliveries, memory,
// skills, history) for every other ACP Run, Loop runs included, so agy has
// the same BotsTeam knowledge tools as a Pi Bot.
func (s *Server) prepareACPTeamTools(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string, ready func() bool) (engine.RunSetup, error) {
	if isACPCoordinator(task, project, emp, runID) {
		return s.prepareCoordinator(ctx, task, project, emp, runID, ready)
	}
	if task == nil || project == nil || project.ID != task.ProjectID || !emp.IsACPEmployee() || emp.ID != task.AssignedEmployeeID || runID == "" {
		return engine.RunSetup{}, nil
	}
	if s == nil || s.engine == nil {
		if len(task.DependencyTaskIDs) == 0 {
			return engine.RunSetup{}, nil // nothing the Run cannot start without
		}
		return engine.RunSetup{}, errors.New("upstream delivery reader unavailable")
	}
	taskID := task.ID
	reviewOnly := task.Kind == core.TaskKindReview
	run := permissions.Run{ReviewOnly: reviewOnly, TaskID: taskID, RunID: runID, ProjectID: project.ID, EmployeeID: emp.ID, ToolCapabilities: slices.Clone(emp.ToolCapabilities), ReadOnly: task.ReadOnly || reviewOnly}
	socket, close, err := sshmcp.MemberHostWithMode(ctx, run.ReadOnly, func(callCtx context.Context, name string, raw json.RawMessage) (any, error) {
		if !sshmcp.MemberTool(name) || !run.AllowsTool(name) || (ready != nil && !ready()) || !s.engine.ACPMemberRunActive(taskID, runID) {
			return nil, errors.New("inactive or unauthorized BotsTeam tool call")
		}
		var args map[string]json.RawMessage
		if err := json.Unmarshal(raw, &args); err != nil || args == nil {
			return nil, errors.New("invalid BotsTeam tool arguments")
		}
		switch name {
		case sshmcp.DeliveryTool:
			// The member transport never exposes the broad task_result view.
			args["reply_only"] = json.RawMessage("true")
		case "memory_search":
			args["allow_deferred"] = json.RawMessage("true") // same host-set paging capability as control.ts
		}
		encoded, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		return s.engine.RuntimeTool(engine.WithRuntimeRun(callCtx, runID), taskID, name, encoded)
	})
	return engine.RunSetup{ACPDeliverySocket: socket, Cleanup: close}, err
}
