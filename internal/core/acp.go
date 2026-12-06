package core

import "errors"

// ACPProviderID is the reserved provider of Bots that Google's official
// Antigravity agent executes over ACP for direct and locally delegated work.
const ACPProviderID = "antigravity-acp"

// ErrACPSolo identifies work outside the local interactive ACP scope.
var ErrACPSolo = errors.New("Antigravity requires an authenticated interactive chat or work from its active coordinator; SSH requires a supported SSH MCP runtime and files or shell capability; no workflow steps or Loops")

var ErrSSHACPAttachments = errors.New("SSH Antigravity does not support attachments; remove the attachments or choose a Pi model")

// ACPPlanEvent is the bridge's private Pi-stream event for an ACP "plan" update;
// the engine records it as the same todo_update a Pi Bot's todo_write produces.
// Both sides bound it identically.
const (
	ACPPlanEvent      = "botsteam_acp_plan"
	ACPPlanMaxEntries = 50
	ACPPlanMaxContent = 500 // runes per entry
)

func IsACPProvider(providerID string) bool { return providerID == ACPProviderID }

// IsACPEmployee reports a Bot configured to run on Antigravity ACP.
func (e *Employee) IsACPEmployee() bool { return e != nil && IsACPProvider(e.ProviderID) }
