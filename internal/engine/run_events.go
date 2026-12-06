package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// maxRunThinkingBytes bounds persisted reasoning text per Run.
const maxRunThinkingBytes = 256 * 1024

// streamEvents owns the reliable event pump, WIP text and coalesced stats worker.
// The caller in lifecycle.go owns shutdown ordering: stop refreshes before final
// stats, close the client, then join/drain the pump before terminal persistence.
// Deltas never feed finalText; SQLite events are the replayable history.
func (e *Engine) streamEvents(client *piruntime.Client, taskID, runID string, emp *core.Employee, observed *observedChanges) (func() (string, error), func(), func(context.Context, int, int) error) {
	ch := make(chan piruntime.EventRecord, 256)
	client.SubscribeEventsReliable(ch)
	done := make(chan struct{})
	roundAck := make(chan error, 1)
	statsCtx, stopStats := context.WithCancel(context.Background())
	statsRequests := make(chan struct{}, 1)
	statsDone := make(chan struct{})
	stopRefresh := func() { stopStats(); <-statsDone }
	go func() {
		defer close(statsDone)
		for {
			select {
			case <-statsCtx.Done():
				return
			case <-statsRequests:
			}
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-statsCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			// One worker owns all refresh/compaction RPCs. Burst requests collapse.
			select {
			case <-statsRequests:
			default:
			}
			ctx, cancel := context.WithTimeout(statsCtx, 4*time.Second)
			e.refreshRunStats(ctx, client, taskID, runID, emp)
			cancel()
		}
	}()
	var wip, pending, thinking strings.Builder
	thought := 0 // bounded per Run; reasoning is shown in the member trace only
	var streamErr error
	go func() {
		defer close(done)
		ticker := time.NewTicker(32 * time.Millisecond)
		defer ticker.Stop()
		first := true
		var messageIndex int
		messageOpen := false
		emit := func(kind, payload string) {
			ctx, cancel := e.cleanupContext()
			streamErr = errors.Join(streamErr, e.emit(ctx, taskID, runID, kind, payload))
			cancel()
		}
		flushThinking := func() {
			if thinking.Len() > 0 {
				emit("thinking_delta", thinking.String())
				thinking.Reset()
			}
		}
		flush := func() {
			flushThinking()
			if pending.Len() > 0 {
				emit("text_delta", pending.String())
				pending.Reset()
			}
		}
		defer flush()
		for {
			select {
			case <-ticker.C:
				flush()
			case rec, ok := <-ch:
				if !ok {
					return
				}
				if rec.Type == "botsteam_internal_loop_round" {
					flush()
					emit("loop_round", string(rec.Data))
					roundAck <- streamErr
					continue
				}
				e.observeMemoryReceipt(taskID, runID, rec.Type, rec.Raw)
				if rec.Type == "message_update" {
					e.prefixStagger.observeRun(runID)
					// Partial-message updates repeat the whole message; decode only
					// visible text and reasoning deltas.
					if !bytes.Contains(rec.Raw, []byte(`"text_delta"`)) && !bytes.Contains(rec.Raw, []byte(`"thinking_delta"`)) {
						continue
					}
					var update struct {
						AssistantMessageEvent struct {
							Type  string `json:"type"`
							Delta string `json:"delta"`
						} `json:"assistantMessageEvent"`
					}
					if json.Unmarshal(rec.Raw, &update) != nil {
						continue
					}
					if update.AssistantMessageEvent.Type == "thinking_delta" {
						// Never part of WIP, handoff or the final reply.
						if delta := update.AssistantMessageEvent.Delta; thought < maxRunThinkingBytes && delta != "" {
							if pending.Len() > 0 {
								flush() // keep text/thinking order in durable replay
							}
							delta = store.BoundText(delta, maxRunThinkingBytes-thought)
							thought += len(delta)
							thinking.WriteString(delta)
							if first || thinking.Len() >= 4096 {
								flushThinking()
								first = false
							}
						}
					} else if update.AssistantMessageEvent.Type == "text_delta" {
						flushThinking()
						text := update.AssistantMessageEvent.Delta
						if wip.Len() < 7800 {
							wip.WriteString(store.BoundText(text, 7800-wip.Len()))
						}
						pending.WriteString(text)
						if first || pending.Len() >= 4096 {
							flush()
							first = false
						}
					}
				} else {
					flush() // Preserve text/tool/settle ordering in durable replay.
					if rec.Type == "auto_retry_start" || rec.Type == "auto_retry_end" {
						if payload, ok := retryEventPayload(rec.Type, rec.Raw); ok {
							emit(rec.Type, payload)
						}
					}
					if rec.Type == "message_end" {
						streamErr = errors.Join(streamErr, e.observeSteer(taskID, runID, rec.Raw))
					}
					if rec.Type == "message_start" || rec.Type == "message_end" {
						// Pi repeats full content on message_end. Persist only a local
						// Run-scoped ordinal, never raw messages, prompts or duplicate text.
						var boundary struct {
							Message struct {
								Role string `json:"role"`
							} `json:"message"`
						}
						if json.Unmarshal(rec.Raw, &boundary) == nil && boundary.Message.Role == "assistant" {
							if rec.Type == "message_end" {
								e.prefixStagger.observeRun(runID)
							}
							if rec.Type == "message_start" || !messageOpen {
								messageIndex++
								messageOpen = true
							}
							emit("assistant_"+rec.Type, fmt.Sprintf(`{"index":%d}`, messageIndex))
							if rec.Type == "message_end" {
								messageOpen = false
							}
						}
					}
					if rec.Type == "tool_execution_update" {
						e.publishToolOutputDelta(taskID, rec.Raw)
						continue
					}
					if rec.Type == "tool_execution_start" || rec.Type == "tool_execution_end" {
						if rec.Type == "tool_execution_start" {
							e.prefixStagger.observeRun(runID)
						}
						payload := toolEventPayload(rec.Raw)
						observed.record(rec.Type, []byte(payload)) // same executor status used for handoff and replay
						emit(rec.Type, payload)
						if rec.Type == "tool_execution_end" {
							var endMeta struct {
								ToolCallID string `json:"toolCallId"`
							}
							if json.Unmarshal(rec.Raw, &endMeta) == nil && endMeta.ToolCallID != "" {
								e.commandHub.Finish(taskID, endMeta.ToolCallID)
							}
							select {
							case statsRequests <- struct{}{}:
							default:
							}
						}
					}
					if rec.Type == ACPPlanEvent && emp.IsACPEmployee() {
						if payload, ok := acpPlanPayload(rec.Raw); ok {
							emit("todo_update", payload) // same durable checklist as a Pi Bot's todo_write
						}
					}
				}
			}
		}
	}()
	return func() (string, error) {
			stopStats()
			client.UnsubscribeEvents(ch)
			close(ch)
			<-done
			stopRefresh()
			return wip.String(), streamErr
		}, stopRefresh, func(ctx context.Context, round, max int) error {
			payload, _ := json.Marshal(map[string]int{"round": round, "max_rounds": max})
			// Enqueue on the same reliable stream as Pi records so progress cannot
			// overtake the previous round's text or tool events during replay.
			select {
			case ch <- piruntime.EventRecord{Type: "botsteam_internal_loop_round", Data: payload}:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-roundAck:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
}

// refreshRunStats only REPORTS usage while a turn is in flight. It must never
// compact here: Pi's compact first aborts the agent, which would kill the model
// request that follows the tool result and fail the Run ("aborted"). Mid-turn
// overflow is left to Pi's native auto-compaction; the configured threshold is
// applied by compactBeforePrompt at the next turn boundary.
func (e *Engine) refreshRunStats(ctx context.Context, client *piruntime.Client, taskID, runID string, emp *core.Employee) {
	stats, err := client.GetSessionStats(ctx)
	if err != nil || stats == nil {
		return
	}
	e.emitRunUsage(ctx, taskID, runID, stats, false)
}

func compactThreshold(emp *core.Employee) float64 {
	if emp != nil && emp.CompactThreshold > 0 {
		return float64(emp.CompactThreshold)
	}
	return 75
}

// Pi keeps its existing turn boundaries. ACP must actually resume a native
// session, and never compacts while continuing the very same task (e.g. a
// Leader taking back control after its members finish).
func thresholdCompactionBoundary(plan sessionPlan, taskID string, nativeACP bool, effective *piruntime.EffectiveSettings) bool {
	if nativeACP {
		return plan.kind == sessionNewTurn && plan.marker.TaskID != "" && plan.marker.TaskID != taskID && effective != nil && effective.ACPResumed && effective.SessionID != ""
	}
	return plan.kind == sessionNewTurn || plan.kind == sessionDelegated
}

// Threshold compaction is pre-prompt only; no refresher or Steer may start it.
func (e *Engine) compactBeforePrompt(ctx context.Context, client *piruntime.Client, taskID, runID string, emp *core.Employee, acpSessionID string, marker sessionMarker, onStart func()) (bool, error) {
	if emp == nil || !emp.AutoCompact || emp.IsACPEmployee() && acpSessionID == "" {
		return false, nil
	}
	stats, err := client.GetSessionStats(ctx)
	if err != nil || stats == nil || stats.ContextUsage == nil || stats.ContextUsage.Percent == nil || *stats.ContextUsage.Percent < compactThreshold(emp) || acpSessionID != "" && stats.SessionID != acpSessionID {
		return false, nil
	}
	if acpSessionID != "" && marker.ACPCompactedSession == acpSessionID && marker.ACPCompactedTotal > 0 && stats.Tokens.Total <= marker.ACPCompactedTotal {
		// Manual /compact already compacted this native session and no new model
		// generation has updated gen_metadata yet; do not re-compact stale usage.
		return false, nil
	}
	preUsed := 0
	if stats.ContextUsage.Tokens != nil {
		preUsed = *stats.ContextUsage.Tokens
	}
	if onStart != nil {
		onStart()
	}
	notes := "Auto-compact context due to threshold limit"
	if emp.IsACPEmployee() {
		notes = "" // agy accepts exactly /compact, never retention notes.
	}
	result, err := client.Compact(ctx, notes)
	if err != nil || result == nil {
		if ctx.Err() == nil && !errors.Is(err, piruntime.ErrNothingToCompact) {
			_ = e.emit(ctx, taskID, runID, "session_warning", `{"code":"auto_compaction_failed"}`)
		}
		if emp.IsACPEmployee() && errors.Is(err, context.DeadlineExceeded) {
			// The client timed out without a terminal reply. The native command
			// may still be running; teardown cancels it rather than overlapping it.
			return false, fmt.Errorf("Antigravity auto-compaction did not settle before the task was sent: %w", err)
		}
		return false, nil
	}
	if raw, err := json.Marshal(result); err == nil {
		_ = e.emit(ctx, taskID, runID, "context_compacted", string(raw))
	}
	if emp.IsACPEmployee() {
		// Clear the pre-compact high-occupancy ring immediately if agy's
		// gen_metadata has not yet recorded a lower post-compact generation.
		cleared := &piruntime.SessionStats{SessionID: acpSessionID, ContextUsage: &piruntime.ContextUsage{ContextWindow: stats.ContextUsage.ContextWindow}}
		if cur, err := client.GetSessionStats(ctx); err == nil && cur != nil && cur.ContextUsage != nil {
			if cur.ContextUsage.ContextWindow > 0 {
				cleared.ContextUsage.ContextWindow = cur.ContextUsage.ContextWindow
			}
			if cur.ContextUsage.Tokens != nil && *cur.ContextUsage.Tokens < preUsed {
				cleared.ContextUsage = cur.ContextUsage
			}
		}
		if raw, err := json.Marshal(cleared); err == nil {
			_ = e.emit(ctx, taskID, "", "context_usage", string(raw))
		}
	}
	return true, nil
}
