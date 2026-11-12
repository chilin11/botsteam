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
					if rec.Type == "tool_execution_start" || rec.Type == "tool_execution_end" {
						observed.record(rec.Type, rec.Raw)
						emit(rec.Type, toolEventPayload(rec.Raw))
						if rec.Type == "tool_execution_end" {
							select {
							case statsRequests <- struct{}{}:
							default:
							}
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

// compactBeforePrompt applies the Bot's auto-compact threshold to a resumed
// session while NO prompt is in flight, so Pi's abort-then-compact cannot cut
// off work. Failure is reported but does not fail the turn: Pi's native
// overflow compaction still protects the request.
func (e *Engine) compactBeforePrompt(ctx context.Context, client *piruntime.Client, taskID, runID string, emp *core.Employee) bool {
	if emp == nil || !emp.AutoCompact {
		return false
	}
	stats, err := client.GetSessionStats(ctx)
	if err != nil || stats == nil || stats.ContextUsage == nil || stats.ContextUsage.Percent == nil || *stats.ContextUsage.Percent < compactThreshold(emp) {
		return false
	}
	result, err := client.Compact(ctx, "Auto-compact context due to threshold limit")
	if err != nil || result == nil {
		if ctx.Err() == nil {
			_ = e.emit(ctx, taskID, runID, "session_warning", `{"code":"auto_compaction_failed"}`)
		}
		return false
	}
	if raw, err := json.Marshal(result); err == nil {
		_ = e.emit(ctx, taskID, runID, "context_compacted", string(raw))
	}
	return true
}
