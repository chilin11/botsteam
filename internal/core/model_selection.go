package core

// ModelSelection overrides only inference settings, never the Bot's identity,
// instructions, permissions, memory or compaction preferences.
type ModelSelection struct {
	ProviderID    string `json:"provider_id"`
	ModelID       string `json:"model_id"`
	ThinkingLevel string `json:"thinking_level"`
	FastMode      *bool  `json:"fast_mode,omitempty"`
}

func (s ModelSelection) EffectiveFastMode(emp *Employee) bool {
	if s.FastMode != nil {
		return *s.FastMode
	}
	return emp.FastMode && emp.ProviderID == s.ProviderID && emp.ModelID == s.ModelID
}
