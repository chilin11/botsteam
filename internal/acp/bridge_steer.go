package acp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// Mid-turn steering: agy (>= 1.5.0) answers an open session/prompt with
// end_turn when another prompt arrives and carries the same turn on under it.

type promptResult struct {
	stopReason string
	err        error
}

type steerPrompt struct {
	wire  string // the exact Pi steer text, echoed as a user message once agy takes it
	done  chan promptResult
	taken bool // under mu: agy ended the previous prompt for it and carried the turn on
}

// agyText applies this Run's transport rules (browser request, SSH guard) to
// text sent to agy. The prompt rewrite hook applies to the turn prompt only,
// never to a user's steer.
func (b *bridge) agyText(message string) string {
	if b.cfg.ACPRemoteSocket == "" && b.cfg.ACPBrowserSocket != "" {
		return acpPanelBrowserRequest(message)
	} else if b.cfg.ACPRemoteSocket == "" {
		if b.browser != nil && !b.cfg.ACPBrowserDisabled && !b.cfg.ACPResumeOnly && acpBrowserAllowed(b.cfg.Env) {
			return acpBrowserRequest(message)
		}
		return browserShortcut(message, "Browser tools are unavailable in this Run. Report that blocker without using the native browser, a personal profile, or shell:")
	} else if b.cfg.ACPCoordinatorSocket != "" {
		return "SSH team task: use only botsteam-ssh for the remote workspace and botsteam-coordinator for coordination. Never substitute local files, commands, or browser.\n" + message
	}
	return "SSH workspace task: use only this Run's botsteam-ssh MCP tools for workspace access; use botsteam-tools for upstream replies, memory, skills and project history. Never substitute local files, commands, or browser.\n" + message
}

// prompt sends the turn's index-th prompt (0 = the turn itself, then steers)
// and releases sendMu (held by the caller) once it is written, so a later steer
// always follows it on the wire.
func (b *bridge) prompt(ctx context.Context, index int, blocks []map[string]any) promptResult {
	var res struct {
		StopReason string `json:"stopReason"`
	}
	err := b.proc.conn.callWritten(ctx, "session/prompt", map[string]any{"sessionId": b.sessionID, "prompt": blocks}, &res, b.sendMu.Unlock, func(m wireMessage) { b.promptReplied(index, m) })
	return promptResult{res.StopReason, err}
}

// promptReplied runs on the ACP read loop, ordered with session/update. When a
// prompt ends with end_turn while the next steer is queued, agy has taken that
// steer: close the assistant segment and record the user's input right here,
// before the steer's own output arrives. With no steer queued the turn is
// ending, and later input waits for the next turn.
func (b *bridge) promptReplied(index int, m wireMessage) {
	var res struct {
		StopReason string `json:"stopReason"`
	}
	ended := m.Error == nil && m.callErr == nil && json.Unmarshal(m.Result, &res) == nil && res.StopReason == "end_turn"
	b.mu.Lock()
	var sp *steerPrompt
	if index < len(b.steers) {
		if ended {
			sp = b.steers[index]
			sp.taken = true // Receipt only: agy can accept steers while generation is stalled.
		}
	} else {
		b.steerClosed = true
	}
	b.mu.Unlock()
	if sp != nil {
		b.confirmSteer(sp)
	}
}

// steer sends user input into the running turn. "queued" is not delivery: the
// user message boundary is emitted only once agy has taken the steer, so the
// engine requeues anything agy never accepted.
func (b *bridge) steer(id, wire string) {
	text := wire
	if _, rest, ok := strings.Cut(wire, "]\n"); ok && strings.HasPrefix(wire, "[BotsTeam steer ") {
		text = rest // the ID header is for BotsTeam's delivery receipt only
	}
	b.mu.Lock()
	ctx := b.turnCtx
	if strings.TrimSpace(text) == "" || !b.active || b.compacting || b.steerClosed || ctx == nil || ctx.Err() != nil || len(b.steers) >= 8 {
		b.mu.Unlock()
		b.respond(id, "steer", nil, errors.New("Antigravity has no running turn to steer"))
		return
	}
	sp := &steerPrompt{wire: wire, done: make(chan promptResult, 1)}
	b.steers = append(b.steers, sp)
	index := len(b.steers)
	b.mu.Unlock()
	b.sendMu.Lock() // the previous prompt or steer is written first
	b.respond(id, "steer", map[string]string{"disposition": "queued"}, nil)
	go func() { sp.done <- b.prompt(ctx, index, []map[string]any{{"type": "text", "text": b.agyText(text)}}) }()
}

// confirmSteer closes the current assistant segment and records the user's
// steer at its real position in the turn.
func (b *bridge) confirmSteer(sp *steerPrompt) {
	b.closeMessage()
	b.emit(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": sp.wire}}}})
}
