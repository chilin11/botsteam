package engine

import (
	"context"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func employeeWithModel(emp *core.Employee, selection core.ModelSelection) *core.Employee {
	resolved := *emp
	resolved.FastMode = selection.EffectiveFastMode(emp)
	resolved.ProviderID = selection.ProviderID
	resolved.ModelID = selection.ModelID
	resolved.ThinkingLevel = selection.ThinkingLevel
	return &resolved
}

func (e *Engine) resolveTaskEmployeeModel(ctx context.Context, project *core.Project, emp *core.Employee, task *core.Task) (*core.Employee, error) {
	resolved, err := e.resolveTaskModel(ctx, project, emp, task)
	if err == nil && resolved.IsACPEmployee() {
		// Backstop for queued, retried or recovered work (acp.go).
		err = e.acpRunAllowed(ctx, task, resolved, remoteProject(project))
	}
	return resolved, err
}

func (e *Engine) resolveTaskModel(ctx context.Context, project *core.Project, emp *core.Employee, task *core.Task) (*core.Employee, error) {
	if err := store.CheckDispatchEmployee(emp); err != nil {
		return nil, err
	}
	if task.ParentID == "" && task.Channel == core.ChannelProject && task.ConversationID != "" {
		selection, err := e.store.TaskModelSelection(ctx, task.ID)
		if err != nil {
			return nil, err
		}
		if selection != nil {
			return e.ResolveEmployeeModel(ctx, project, employeeWithModel(emp, *selection))
		}
	}
	return e.ResolveEmployeeModel(ctx, project, emp)
}

// Idle context operations follow the current chat selection, so selecting a new
// model cannot accidentally compact a different model's previous Pi session.
func (e *Engine) resolveConversationEmployeeModel(ctx context.Context, project *core.Project, emp *core.Employee, conversationID string) (*core.Employee, error) {
	if err := store.CheckDispatchEmployee(emp); err != nil {
		return nil, err
	}
	if conversationID != "" && project != nil {
		conversation, err := e.store.GetConversation(ctx, conversationID)
		if err != nil {
			return nil, err
		}
		if conversation != nil && conversation.ProjectID == project.ID {
			if selection, ok := conversation.ModelOverrides[emp.ID]; ok {
				return e.ResolveEmployeeModel(ctx, project, employeeWithModel(emp, selection))
			}
		}
	}
	return e.ResolveEmployeeModel(ctx, project, emp)
}
