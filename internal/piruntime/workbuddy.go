package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"botsteam/internal/workbuddy"
)

var WorkBuddyProviders = [...]string{"workbuddy-cn", "workbuddy-ai"}

func WorkBuddyRegion(id string) string {
	switch id {
	case "workbuddy-cn":
		return "cn"
	case "workbuddy-ai":
		return "global"
	}
	return ""
}

// This host-owned subdirectory is never copied by snapshotAgentConfig.
func WorkBuddyDir(agent string) string { return filepath.Join(agent, "workbuddy") }
func WorkBuddySpec(m workbuddy.Model) ModelSpec {
	raw := map[string]json.RawMessage{"reasoning": json.RawMessage("false")}
	return ModelSpec{ID: m.ID, Name: m.Name, Reasoning: m.Reasoning, ContextWindow: m.ContextWindow, MaxTokens: m.MaxTokens, raw: raw}
}
func activeWorkBuddyModels(agent, id string) []ModelSpec {
	all, _ := SubscriptionModels(agent)
	if len(all[id]) == 0 {
		return nil
	}
	available, err := workbuddy.Models(WorkBuddyDir(agent), WorkBuddyRegion(id))
	if err != nil {
		return nil
	}
	ids := map[string]bool{}
	for _, m := range all[id] {
		ids[m.ID] = true
	}
	var out []ModelSpec
	for _, m := range available {
		if ids[m.ID] {
			out = append(out, WorkBuddySpec(m))
		}
	}
	return out
}

// Set up only when Pi is about to start. No OAuth token is written to Pi's
// config: Pi receives a run-local capability for one model on loopback.
func (c *Client) startWorkBuddy(ctx context.Context) (func(), error) {
	id, model := c.cfg.ProviderID, c.cfg.ModelID
	mf, err := ReadModelsFile(c.tempDir)
	if err != nil {
		return nil, err
	}
	if _, custom := mf.Providers[id]; custom {
		return nil, nil
	} // Existing explicitly configured custom provider, never inject subscription credentials.
	var spec *ModelSpec
	for _, m := range activeWorkBuddyModels(c.templateDir, id) {
		if m.ID == model {
			spec = &m
			break
		}
	}
	if spec == nil {
		return nil, errors.New("WorkBuddy model is not enabled or not in the account catalog")
	}
	cred, err := workbuddy.Resolve(ctx, WorkBuddyDir(c.templateDir), WorkBuddyRegion(id), model, c.cfg.RotateWorkBuddy)
	if err != nil {
		return nil, err
	}
	base, key, closeRelay, err := newWorkBuddyRelay(id, model, cred)
	if err != nil {
		return nil, err
	}
	spec.raw["compat"] = json.RawMessage(`{"supportsDeveloperRole":false,"supportsStore":false,"maxTokensField":"max_tokens"}`)
	mf.Providers[id] = ProviderConfig{API: "openai-completions", BaseURL: base, APIKey: key, Models: []ModelSpec{*spec}}
	if err = WriteModelsFile(c.tempDir, mf); err != nil {
		closeRelay()
		return nil, err
	}
	return closeRelay, nil
}
