package core

import "testing"

func TestRuntimeCapabilitiesForProvider(t *testing.T) {
	acp := RuntimeCapabilitiesForProvider(ACPProviderID)
	if acp.Runtime != ACPProviderID || !acp.SteerMidTurn || !acp.AutoCompactThreshold || !acp.IdleCompact || acp.CompactRetentionNotes || acp.ConversationModelOverride || acp.AttachmentsRemote || !acp.AttachmentsLocal || !acp.NativeBrowser || acp.FileLocks {
		t.Fatalf("unexpected ACP capabilities: %+v", acp)
	}
	pi := RuntimeCapabilitiesForProvider("openai")
	if pi.Runtime != "pi" || !pi.SteerMidTurn || !pi.AutoCompactThreshold || !pi.IdleCompact || !pi.CompactRetentionNotes || !pi.ConversationModelOverride || !pi.AttachmentsLocal || !pi.AttachmentsRemote || pi.NativeBrowser || !pi.FileLocks {
		t.Fatalf("unexpected Pi capabilities: %+v", pi)
	}
}
