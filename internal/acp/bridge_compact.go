package acp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"botsteam/internal/piruntime"
)

// compact runs agy's native /compact on this chat's session. Retention notes
// are refused: agy answers text after /compact as a new message, which would
// turn housekeeping into an unrequested model turn.
func (b *bridge) compact(id, instructions string) {
	fail := func(err error) { b.respond(id, "compact", nil, err) }
	if strings.TrimSpace(instructions) != "" {
		fail(errors.New("Antigravity /compact takes no retention notes; send /compact on its own"))
		return
	}
	b.mu.Lock()
	if b.active || b.compacting {
		b.mu.Unlock()
		fail(errors.New("Antigravity already has a running turn"))
		return
	}
	b.compacting = true
	b.compactText.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	b.turnCancel = cancel // abort and shutdown stop the native turn too
	b.mu.Unlock()
	go func() {
		defer cancel()
		before := b.m.lastStepIndex(b.sessionID)
		var res struct {
			StopReason string `json:"stopReason"`
		}
		// The command must lead the prompt: no browser/SSH prefixes, rewrites or attachments.
		err := b.proc.conn.Call(ctx, "session/prompt", map[string]any{"sessionId": b.sessionID, "prompt": []map[string]any{{"type": "text", "text": "/compact"}}}, &res)
		logged := ""
		if !errors.Is(err, ErrSuspended) && !errors.Is(err, context.Canceled) {
			logged = b.m.turnError(b.sessionID, before)
		}
		b.mu.Lock()
		text := strings.TrimSpace(b.compactText.String())
		b.compacting, b.turnCancel = false, nil
		b.mu.Unlock()
		if logged == "" {
			logged = inlineTurnError(text)
		}
		if tosText(logged) {
			err = errors.Join(err, b.m.suspend())
		}
		switch {
		case errors.Is(err, context.Canceled) || res.StopReason == "cancelled":
			fail(errors.New("Antigravity compaction was cancelled"))
		case err != nil:
			fail(fmt.Errorf("Antigravity compaction failed: %w", err))
		case logged != "":
			fail(errors.New("Antigravity compaction failed: " + bound(logged, 300)))
		case res.StopReason != "end_turn":
			fail(fmt.Errorf("Antigravity compaction stopped: %s", bound(res.StopReason, 40)))
		case strings.Contains(strings.ToLower(text), "nothing to compact"):
			fail(errors.New(piruntime.NothingToCompactMarker))
		default:
			b.respond(id, "compact", piruntime.CompactResult{Summary: bound(text, 2000)}, nil)
		}
	}()
}
