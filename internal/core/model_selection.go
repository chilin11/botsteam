package core

// ModelSelection overrides only inference settings, never the Bot's identity,
// instructions, permissions, memory or compaction preferences.
type ModelSelection struct {
	ProviderID    string `json:"provider_id"`
	ModelID       string `json:"model_id"`
	ThinkingLevel string `json:"thinking_level"`
}
