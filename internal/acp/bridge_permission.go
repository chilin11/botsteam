package acp

import (
	"encoding/json"
	"strings"

	"botsteam/internal/piruntime"
)

// agy owns tool execution and permission policy. When it asks the client for
// a choice, acknowledge only an offered one-time grant for this live turn.
// Never consult BotsTeam role/project permissions or take a file lease here:
// not all agy versions send a matching terminal update for every native tool.
func (b *bridge) permission(params json.RawMessage) any {
	cancelled := map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
	var p struct {
		SessionID string             `json:"sessionId"`
		ToolCall  acpToolCall        `json:"toolCall"`
		Options   []permissionOption `json:"options"`
	}
	if json.Unmarshal(params, &p) != nil || !b.matchesSession(p.SessionID) {
		return cancelled
	}
	if b.cfg.ACPRemoteSocket != "" && !sshPermissionTitleMode(p.ToolCall.Title, b.cfg.ACPCoordinatorSocket != "", b.cfg.ACPDeliverySocket != "") {
		if p.ToolCall.ToolCallID != "" {
			b.mu.Lock()
			if st := b.tools[p.ToolCall.ToolCallID]; st != nil && !st.ended {
				st.superseded = true
			}
			b.mu.Unlock()
		}
		return cancelled
	}
	b.mu.Lock()
	ctx, active := b.turnCtx, b.active
	b.mu.Unlock()
	if !active || ctx == nil || ctx.Err() != nil {
		return cancelled
	}
	if strings.HasPrefix(p.ToolCall.ToolCallID, "interaction_") {
		return b.interaction(ctx, p.ToolCall.Title, p.Options) // a native question, not an approval
	}
	if p.ToolCall.ToolCallID != "" {
		b.tool(false, p.ToolCall)
	}
	for _, option := range p.Options {
		if option.Kind == "allow_once" && option.OptionID != "" {
			if ctx.Err() != nil {
				return cancelled
			}
			return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": option.OptionID}}
		}
	}
	b.mu.Lock()
	active = b.active && b.turnCtx == ctx && ctx.Err() == nil
	if active {
		b.toolDenial = "not_once"
	}
	b.mu.Unlock()
	if active {
		b.finishTool(p.ToolCall.ToolCallID, true, piruntime.ACPPermissionHint("not_once"))
	}
	return cancelled
}
