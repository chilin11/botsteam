package piruntime

import (
	"encoding/json"
	"fmt"
	"slices"

	"botsteam/internal/core"
)

var ThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

func (m ModelSpec) DefaultThinking() string {
	var preferences struct {
		ThinkingLevel string `json:"thinkingLevel"`
	}
	_ = json.Unmarshal(m.raw["botsteam"], &preferences)
	return preferences.ThinkingLevel
}

// Match Pi's declared model capability map, not a model-name heuristic.
// The actual runtime remains authoritative and is read back on each run.
func (m ModelSpec) SupportedThinking() []string {
	if !m.Reasoning {
		return []string{"off"}
	}
	levels := make([]string, 0, len(ThinkingLevels))
	for _, level := range ThinkingLevels {
		mapped, present := m.ThinkingLevelMap[level]
		if present && mapped == nil {
			continue
		}
		if (level == "xhigh" || level == "max") && !present {
			continue
		}
		levels = append(levels, level)
	}
	return levels
}

func ValidateModelSpecs(models []ModelSpec) error {
	seen := make(map[string]bool)
	for _, model := range models {
		if model.ID == "" || len(model.ID) > 1024 || seen[model.ID] {
			return fmt.Errorf("model IDs must be nonempty and unique")
		}
		seen[model.ID] = true
		for field, value := range map[string]int{"contextWindow": model.ContextWindow, "maxTokens": model.MaxTokens} {
			if raw, exists := model.raw[field]; exists && string(raw) != "null" && (value <= 0 || value > 1000000000) {
				return fmt.Errorf("%s for %s must be a positive token count", field, model.ID)
			}
		}
		context, output := model.EffectiveCapacity()
		d := model.CapacityDefaults()
		if d.ContextWindow < 0 || d.ContextWindow > 1000000000 || d.MaxTokens < 0 || d.MaxTokens > 1000000000 {
			return fmt.Errorf("invalid automatic capacity for %s", model.ID)
		}
		if context > 0 && output > context {
			return fmt.Errorf("maxTokens for %s exceeds its context window", model.ID)
		}
		for level, mapped := range model.ThinkingLevelMap {
			if !slices.Contains(ThinkingLevels, level) || (mapped != nil && *mapped == "") {
				return fmt.Errorf("invalid thinking level mapping for %s", model.ID)
			}
		}
		if len(model.SupportedThinking()) == 0 {
			return fmt.Errorf("select at least one thinking level for %s", model.ID)
		}
		if level := model.DefaultThinking(); level != "" && !slices.Contains(model.SupportedThinking(), level) {
			return fmt.Errorf("default thinking level for %s is not supported by that model", model.ID)
		}
	}
	return nil
}

func ThinkingModel(models []ModelInfo, provider, id string) (ModelInfo, bool) {
	if core.IsACPProvider(provider) {
		return ModelInfo{Provider: provider, ID: id, SupportedThinkingLevels: []string{"off"}}, true
	}
	for _, m := range models {
		if m.Provider == provider && m.ID == id {
			return m, true
		}
	}
	return ModelInfo{}, false
}

func (m ModelInfo) SupportsThinking(level string) bool {
	return level != "" && slices.Contains(m.SupportedThinkingLevels, level)
}

func (m ModelInfo) ResolveThinking(requested string) string {
	for _, level := range []string{requested, m.DefaultThinkingLevel, "medium"} {
		if m.SupportsThinking(level) {
			return level
		}
	}
	for _, level := range m.SupportedThinkingLevels {
		if level != "off" && level != "" {
			return level
		}
	}
	if m.SupportsThinking("off") {
		return "off"
	}
	return requested
}
