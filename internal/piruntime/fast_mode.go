package piruntime

import (
	"encoding/json"
	"regexp"
	"strings"
)

// FastModeServiceTier is OpenAI's priority processing tier (same wire value as
// PI-Desktop ADR 0334; Codex Responses rejects "fast" and accepts "priority").
const FastModeServiceTier = "priority"

// Match a GPT chat model leaf, allowing optional provider path prefixes
// (e.g. "gpt-6.2-astra", "openai/gpt-5.4") without matching substrings in
// unrelated model names or image generation models ("gpt-image-*").
var gptFastModelPattern = regexp.MustCompile(`(?i)^(?:[^/\\\s]+/)*gpt-[^/\\\s]+$`)

func IsGPTFastModel(modelID string) bool {
	id := strings.TrimSpace(modelID)
	if !gptFastModelPattern.MatchString(id) {
		return false
	}
	leaf := id
	if slash := strings.LastIndex(leaf, "/"); slash >= 0 {
		leaf = leaf[slash+1:]
	}
	lower := strings.ToLower(leaf)
	return lower != "gpt-image" && !strings.HasPrefix(lower, "gpt-image-")
}

// FastModeSupportedAPI matches the OpenAI Responses wires that carry
// `service_tier: "priority"` (aligned with PI-Desktop ADR 0334).
func FastModeSupportedAPI(api string) bool {
	switch strings.ToLower(strings.TrimSpace(api)) {
	case "openai-responses", "openai-codex-responses", "responses", "openai_codex_responses":
		return true
	default:
		return false
	}
}

type FastModeCapability struct {
	IsGPT     bool   `json:"is_gpt"`
	Supported bool   `json:"supported"`
	API       string `json:"api,omitempty"`
	Wire      string `json:"wire,omitempty"`
}

// FastModeSnapshot is frozen once when a Run starts, independently per Bot.
type FastModeSnapshot struct {
	ProviderID string             `json:"provider_id"`
	ModelID    string             `json:"model_id"`
	Enabled    bool               `json:"enabled"`
	Active     bool               `json:"active"`
	Wire       string             `json:"wire,omitempty"`
	Capability FastModeCapability `json:"capability"`
}

// FastModeResolver caches one snapshot of models.json + OAuth subscriptions so
// listing all employees does not reread disk per row.
type FastModeResolver struct {
	providers     map[string]ProviderConfig
	subscriptions map[string]bool
}

func NewFastModeResolver(agentDir string) FastModeResolver {
	r := FastModeResolver{}
	if agentDir == "" {
		return r
	}
	if mf, err := ReadModelsFile(agentDir); err == nil {
		r.providers = mf.Providers
	}
	r.subscriptions = SubscriptionAccounts(agentDir)
	return r
}

func (r FastModeResolver) ProviderAPI(providerID, modelID string) string {
	if provider, ok := r.providers[providerID]; ok {
		api := provider.API
		for _, model := range provider.Models {
			if model.ID != modelID {
				continue
			}
			if raw := model.raw["api"]; raw != nil {
				var override string
				if json.Unmarshal(raw, &override) != nil {
					return ""
				}
				if override != "" {
					api = override
				}
			}
			break
		}
		return api
	}
	// Built-in Pi OAuth subscription: ChatGPT/Codex uses openai-codex-responses.
	if providerID == "openai-codex" && r.subscriptions[providerID] {
		return "openai-codex-responses"
	}
	return ""
}

func (r FastModeResolver) Capability(providerID, modelID string) FastModeCapability {
	isGPT := IsGPTFastModel(modelID)
	api := r.ProviderAPI(providerID, modelID)
	cap := FastModeCapability{IsGPT: isGPT, API: api}
	if isGPT && FastModeSupportedAPI(api) {
		cap.Supported = true
		cap.Wire = FastModeServiceTier
	}
	return cap
}

func (r FastModeResolver) Resolve(providerID, modelID string, enabled bool) FastModeSnapshot {
	cap := r.Capability(providerID, modelID)
	snap := FastModeSnapshot{
		ProviderID: providerID,
		ModelID:    modelID,
		Enabled:    enabled,
		Capability: cap,
	}
	if enabled && cap.Supported {
		snap.Active = true
		snap.Wire = cap.Wire
	}
	return snap
}

func ResolveFastMode(agentDir, providerID, modelID string, enabled bool) FastModeSnapshot {
	return NewFastModeResolver(agentDir).Resolve(providerID, modelID, enabled)
}
