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
		level := requested
		if level == "" {
			level = "off"
		}
		found := false
		for _, available := range levels {
			if available == level {
				found = true
			}
		}
		if !found && len(levels) > 0 {
			level = levels[0]
		}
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
