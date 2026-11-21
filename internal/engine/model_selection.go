package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"context"
	"errors"
)

// ErrModelNotConfigured: no explicit, Leader or default model can serve this Bot.
var ErrModelNotConfigured = errors.New("configure and enable a model in Settings before starting this Bot")

// Only the old seed pair is a placeholder; explicit user selections stay intact.
func unconfiguredModel(emp *core.Employee) bool {
	return emp.ProviderID == "" || emp.ModelID == "" || (emp.ProviderID == "default" && emp.ModelID == "claude-sonnet-4")
}

// ResolveEmployeeModel returns a copy. It never migrates stored profiles or enables models.
func (e *Engine) ResolveEmployeeModel(ctx context.Context, project *core.Project, emp *core.Employee) (*core.Employee, error) {
	resolved := *emp
	if unconfiguredModel(emp) {
		resolved.ProviderID, resolved.ModelID = "", ""
		if project != nil && project.LeaderEmployeeID != "" && project.LeaderEmployeeID != emp.ID {
			leader, err := e.store.GetEmployee(ctx, project.LeaderEmployeeID)
			if err != nil {
				return &resolved, err
			}
			if leader != nil && !unconfiguredModel(leader) {
				resolved.ProviderID, resolved.ModelID = leader.ProviderID, leader.ModelID
			}
		}
		if resolved.ModelID == "" {
			model, err := piruntime.DefaultModel(e.opts.AgentDir)
			if err != nil {
				return &resolved, ErrModelNotConfigured
			}
			resolved.ProviderID, resolved.ModelID = model.Provider, model.ID
		}
	}
	if resolved.ThinkingLevel == "" {
		models, _ := piruntime.ListModels(e.opts.AgentDir)
		for _, model := range models {
			if model.ID != resolved.ModelID || model.Provider != resolved.ProviderID {
				continue
			}
			resolved.ThinkingLevel = model.DefaultThinkingLevel
			if resolved.ThinkingLevel == "" {
				resolved.ThinkingLevel = "off"
				for _, level := range model.SupportedThinkingLevels {
					if level == "medium" {
						resolved.ThinkingLevel = "medium"
						break
					}
					if level != "off" {
						resolved.ThinkingLevel = level
					}
				}
			}
			break
		}
	}
	return &resolved, nil
}
