package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"context"
	"fmt"
)

var ErrModelNotConfigured = store.ErrModelNotConfigured
var ErrEmployeeDisabled = store.ErrEmployeeDisabled

func (e *Engine) dispatchEmployee(ctx context.Context, id string) (*core.Employee, error) {
	emp, err := e.store.GetEmployee(ctx, id)
	if err != nil {
		return nil, err
	}
	if emp == nil {
		return nil, fmt.Errorf("Bot %q not found; use an exact member ID", id)
	}
	return emp, store.CheckDispatchEmployee(emp)
}

// teamEmployee is dispatchEmployee for work the user did not start by chatting
// directly with this Bot (delegation, workflow steps, Loops, team pivots).
func (e *Engine) teamEmployee(ctx context.Context, id string) (*core.Employee, error) {
	emp, err := e.dispatchEmployee(ctx, id)
	if err == nil && emp.IsACPEmployee() {
		return nil, fmt.Errorf("%s: %w", emp.Name, core.ErrACPSolo)
	}
	return emp, err
}

// ResolveEmployeeModel never substitutes a Leader or global default. Only the
// thinking preference can be inferred, and only from this Bot's explicit model.
func (e *Engine) ResolveEmployeeModel(_ context.Context, _ *core.Project, emp *core.Employee) (*core.Employee, error) {
	if err := store.CheckDispatchEmployee(emp); err != nil {
		return nil, err
	}
	resolved := *emp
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
