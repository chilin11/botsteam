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
// The caller in attempt_teardown.go owns shutdown ordering: stop refreshes before final
// stats, close the client, then join/drain the pump before terminal persistence.
// Deltas never feed finalText; SQLite events are the replayable history.
func (e *Engine) streamEvents(client *piruntime.Client, task *core.Task, runID string, emp *core.Employee, observed *observedChanges, detector *StuckDetector, executionStarted *bool) (func() (string, error), func(), func(context.Context, int, int) error) {
	taskID := task.ID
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
	batch := e.newEventBatch(taskID, runID)
	var wip strings.Builder
	thought := 0 // bounded per Run; reasoning is shown in the member trace only
	var streamErr error
	go func() {
		defer close(done)
		var messageIndex int
		messageOpen := false
		steeringReady := false
		emit := func(kind, payload string) {
			ctx, cancel := e.cleanupContext()
			streamErr = errors.Join(streamErr, e.emit(ctx, taskID, runID, kind, payload))
			cancel()
		}
		flush := func() {
			if err := batch.flush(); err != nil && streamErr == nil {
				streamErr = errors.Join(streamErr, err)
			}
		}
		receipts := e.newRunCompactionReceipts(taskID, runID, emp)
		defer func() {
			if err := batch.close(); err != nil && !errors.Is(streamErr, err) {
				streamErr = errors.Join(streamErr, err)
			}
			streamErr = errors.Join(streamErr, receipts.settle())
		}()
		for rec := range ch {
			if !*executionStarted {
				switch rec.Type {
				case "agent_start", "agent_end", "agent_settled", "turn_start", "turn_end", "message_start", "message_update", "message_end", "tool_execution_start", "tool_execution_update", "tool_execution_end", "auto_retry_start", "auto_retry_end":
					*executionStarted = true
					emit("run_execution_started", `{}`)
				}
			}
			if rec.Type == "botsteam_internal_loop_round" {
				flush()
				if task.Persist {
					emit("persist_round", string(rec.Data))
				} else {
					detector.reset()
					emit("loop_round", string(rec.Data))
				}
				roundAck <- streamErr
				continue
			}
			if _, isCompaction := compactionEvent(rec.Type); isCompaction {
				flush()
				completed, err := receipts.observe(rec.Type, rec.Raw)
				streamErr = errors.Join(streamErr, err)
				if completed {
					select {
					case statsRequests <- struct{}{}:
					default:
					}
				}
				continue
			}
			if rec.Type != "message_update" {
				flush()
			}
			// The RPC reader can enqueue the prompt ACK before its caller sets
			// accepted. Recheck on subsequent frames until steering is active.
			if rec.Type == "agent_settled" {
				steeringReady = false
			} else if !steeringReady && client.SteeringActive() {
				steeringReady = true
				e.wakeRunSteers(taskID, runID)
			}
			header := e.observeMemoryReceipt(taskID, runID, rec.Type, rec.Raw)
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
						delta = store.BoundText(delta, maxRunThinkingBytes-thought)
						thought += len(delta)
						batch.add("thinking_delta", delta, rec.Timestamp, len(ch) > 0)
					}
				} else if update.AssistantMessageEvent.Type == "text_delta" {
					text := update.AssistantMessageEvent.Delta
					if wip.Len() < 7800 {
						wip.WriteString(store.BoundText(text, 7800-wip.Len()))
					}
					batch.add("text_delta", text, rec.Timestamp, len(ch) > 0)
				}
			} else {
				if rec.Type == "auto_retry_start" || rec.Type == "auto_retry_end" {
					detector.reset()
					if payload, ok := retryEventPayload(rec.Type, rec.Raw); ok {
						emit(rec.Type, payload)
					}
				}
				if rec.Type == "message_end" {
					text := steerUserText(rec.Raw)
					if detector != nil && streamErr == nil {
						if n := detector.confirm(text); n != nil {
							emit("stuck_nudge_delivered", n.payload())
						}
					}
					streamErr = errors.Join(streamErr, e.observeSteerText(taskID, runID, text))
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
						if rec.Type == "message_end" {
							ctx, cancel := e.cleanupContext()
							streamErr = errors.Join(streamErr, e.emitForkableAssistantEnd(ctx, client, taskID, runID, messageIndex, rec.Raw))
							cancel()
						} else {
							emit("assistant_message_start", fmt.Sprintf(`{"index":%d}`, messageIndex))
						}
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
					if rec.Type == "tool_execution_end" {
						payload = e.projectCommandEnd(taskID, runID, header, payload)
					}
					observed.record(rec.Type, []byte(payload))
					emit(rec.Type, payload)
					if detector != nil && streamErr == nil {
						if n := detector.toolEvent(rec.Type, rec.Raw, payload); n != nil {
							emit("stuck_nudge", n.payload())
							if streamErr == nil {
								detector.enqueue()
							}
						}
					}
					if rec.Type == "tool_execution_end" {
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
func (e *Engine) compactBeforePrompt(ctx context.Context, client *piruntime.Client, taskID, runID string, emp *core.Employee, acpSessionID string, marker sessionMarker, onStart func() error) (bool, error) {
	return e.projectCompactionBeforePrompt(ctx, client, taskID, runID, emp, acpSessionID, marker, onStart)
}

type toolEventHeader struct {
	ToolCallID, ToolName string
	invalid              bool
}

func readToolEventHeader(raw []byte) toolEventHeader {
	var h toolEventHeader
	h.invalid = json.Unmarshal(raw, &h) != nil
	return h
}

func (e *Engine) projectCommandEnd(taskID, runID string, meta toolEventHeader, payload string) string {
	if meta.invalid || meta.ToolCallID == "" {
		return payload
	}
	background := false
	var err error
	if meta.ToolName == "bash" {
		ctx, cancel := e.cleanupContext()
		background, err = e.CommandToolBackgroundReceipt(ctx, taskID, runID, meta.ToolCallID)
		cancel()
	}
	if !background {
		e.FinishCommandToolOutput(taskID, meta.ToolCallID)
	}
	if !background && err == nil {
		return payload
	}
	var fields map[string]any
	if json.Unmarshal([]byte(payload), &fields) != nil || fields == nil {
		return payload
	}
	if background {
		fields["background"] = true
	}
	fields["outcomeUnconfirmed"] = true
	delete(fields, "exitCode")
	encoded, _ := json.Marshal(fields)
	return string(encoded)
}
