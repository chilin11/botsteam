package piruntime

import (
	"context"
	"errors"
)

// ConfirmStartup uses native readback, not CLI acceptance, as authority. The common
// path needs only state + capability queries; corrections are explicit and verified.
func (c *Client) ConfirmStartup(ctx context.Context) (*EffectiveSettings, error) {
	state, err := c.GetState(ctx)
	if err != nil {
		return nil, err
	}
	// session_start handlers complete before Pi answers get_state.
	if err = c.checkPlanningReady(); err != nil {
		return nil, err
	}
	provider, model, requested := c.cfg.ProviderID, c.cfg.ModelID, c.cfg.ThinkingLevel
	var effective *EffectiveSettings
	if (model != "" && state.Model.ID != model) || (provider != "" && state.Model.Provider != provider) {
		effective, err = c.SetModelAndThinking(ctx, provider, model, requested)
		if err != nil {
			return nil, err
		}
		state, err = c.GetState(ctx)
		if err != nil {
			return nil, err
		}
	} else {
		levels, err := c.GetAvailableThinkingLevels(ctx)
		if err != nil {
			return nil, err
		}
		level := c.runtimeThinking(provider, model, requested, levels)
		if state.ThinkingLevel != level {
			if _, err := c.Call(ctx, "set_thinking_level", map[string]any{"level": level}); err != nil {
				return nil, err
			}
			state, err = c.GetState(ctx)
			if err != nil {
				return nil, err
			}
			if state.ThinkingLevel != level {
				return nil, errors.New("Pi thinking level readback mismatch")
			}
		}
		effective = &EffectiveSettings{ProviderID: state.Model.Provider, ModelID: state.Model.ID, ThinkingLevel: state.ThinkingLevel, Supported: levels, Clamped: requested != "" && requested != state.ThinkingLevel}
	}
	if c.cfg.AutoCompaction != nil && state.AutoCompactionEnabled != *c.cfg.AutoCompaction {
		if err := c.SetAutoCompaction(ctx, *c.cfg.AutoCompaction); err != nil {
			return nil, err
		}
		state, err = c.GetState(ctx)
		if err != nil {
			return nil, err
		}
		if state.AutoCompactionEnabled != *c.cfg.AutoCompaction {
			return nil, errors.New("Pi compaction readback mismatch")
		}
	}
	if state.Model.ID != effective.ModelID || state.Model.Provider != effective.ProviderID || state.ThinkingLevel != effective.ThinkingLevel {
		return nil, errors.New("Pi startup settings changed during confirmation")
	}
	effective.SessionID, effective.ACPResumed = state.SessionID, state.ACPResumed
	return effective, nil
}

func (c *Client) checkPlanningReady() error {
	if c.cfg.PlanningReady == nil {
		return nil
	}
	select {
	case <-c.cfg.PlanningReady:
		return nil
	default:
		return errors.New("plan_first_readonly_unavailable")
	}
}

func (c *Client) runtimeThinking(provider, id, requested string, levels []string) string {
	m := ModelInfo{SupportedThinkingLevels: levels}
	if !m.SupportsThinking(requested) {
		models, _ := ListModels(c.cfg.AgentDir)
		model, _ := ThinkingModel(models, provider, id)
		m.DefaultThinkingLevel = model.DefaultThinkingLevel
	}
	return m.ResolveThinking(requested)
}
