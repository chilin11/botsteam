package core

// RuntimeCapabilities declares what a Bot's execution runtime actually supports.
// Frontend, API and engine features degrade by capability rather than scattering
// provider-ID special cases across UI and routing layers.
type RuntimeCapabilities struct {
	Runtime                   string `json:"runtime"`
	SteerMidTurn              bool   `json:"steer_mid_turn"`
	AutoCompactThreshold      bool   `json:"auto_compact_threshold"`
	IdleCompact               bool   `json:"idle_compact"`
	CompactRetentionNotes     bool   `json:"compact_retention_notes"`
	ConversationModelOverride bool   `json:"conversation_model_override"`
	AttachmentsLocal          bool   `json:"attachments_local"`
	AttachmentsRemote         bool   `json:"attachments_remote"`
	NativeBrowser             bool   `json:"native_browser"`
	ProjectMCP                bool   `json:"project_mcp"`
	FileLocks                 bool   `json:"file_locks"`
}

// RuntimeCapabilitiesForProvider returns the authoritative capability contract
// for a Bot's configured provider.
func RuntimeCapabilitiesForProvider(providerID string) RuntimeCapabilities {
	if IsACPProvider(providerID) {
		return RuntimeCapabilities{
			Runtime:                   ACPProviderID,
			SteerMidTurn:              true,
			AutoCompactThreshold:      true,
			IdleCompact:               true,
			CompactRetentionNotes:     false, // agy accepts bare /compact only
			ConversationModelOverride: false, // ACP stays configured on the Bot itself
			AttachmentsLocal:          true,
			AttachmentsRemote:         false, // SSH ACP does not carry attachments
			NativeBrowser:             true,  // local ACP injects isolated headless Chrome MCP
			ProjectMCP:                true,
			FileLocks:                 false, // agy native writes do not share Pi file locks
		}
	}
	return RuntimeCapabilities{
		Runtime:                   "pi",
		SteerMidTurn:              true,
		AutoCompactThreshold:      true,
		IdleCompact:               true,
		CompactRetentionNotes:     true,
		ConversationModelOverride: true,
		AttachmentsLocal:          true,
		AttachmentsRemote:         true,
		NativeBrowser:             false,
		ProjectMCP:                true,
		FileLocks:                 true,
	}
}
