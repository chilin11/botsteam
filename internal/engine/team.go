package engine

import (
	"botsteam/internal/core"
	"context"
)

type teamMember struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Role  string `json:"role"`
	Level string `json:"level"`
}

func (e *Engine) teamMembers(ctx context.Context) ([]teamMember, error) {
	rows, err := e.store.ListEmployees(ctx)
	if err != nil {
		return nil, err
	}
	members := make([]teamMember, 0, len(rows))
	for _, row := range rows {
		members = append(members, teamMember{row.ID, row.Name, row.Role, row.TaskLevel})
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
	return map[string]any{"members": members, "leader_id": leader, "self_id": t.AssignedEmployeeID, "can_delegate": t.Mode == core.ModeLeader && t.AssignedEmployeeID == leader, "instruction": "Use exact member IDs with delegate_tasks for a complete multi-part plan, or delegate_task for one bounded assignment; do not invoke other agent frameworks or look for bots in plugin_list."}, nil
}

type dependencyOutcome struct {
	TaskID  string                `json:"task_id"`
	Title   string                `json:"title"`
	Summary string                `json:"summary"`
	Handoff *core.HandoffContract `json:"handoff,omitempty"`
}
