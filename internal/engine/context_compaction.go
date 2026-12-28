package engine

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

const (
	compactionSummaryEvent = "compaction_summary"
	compactionSummaryLimit = 8 * 1024
	compactionNotesLimit   = 2 * 1024
	compactionRPCTimeout   = 5 * time.Minute
)

type compactionIdentity struct {
	Version int    `json:"v"`
	ID      string `json:"compaction_id"`
	Trigger string `json:"trigger"`
	Engine  string `json:"engine"`
}

type compactionSummary struct {
	compactionIdentity
	State                string  `json:"state"`
	Summary              *string `json:"summary_md"`
	RetentionNotes       *string `json:"retention_notes"`
	TokensBefore         *int    `json:"tokens_before"`
	EstimatedTokensAfter *int    `json:"estimated_tokens_after"`
	Truncated            bool    `json:"truncated"`
	ErrorCode            *string `json:"error_code"`
}

// The allowlist is shared by RPC replies, native events and older persisted
// results. In particular, native details/usage and arbitrary errors never pass
// through this boundary. Missing metrics are not indistinguishable from zero.
type compactionResult struct {
	Summary              string `json:"summary"`
	FirstKeptEntryID     string `json:"firstKeptEntryId"`
	TokensBefore         *int   `json:"tokensBefore"`
	EstimatedTokensAfter *int   `json:"estimatedTokensAfter"`
}

type compactionTerminal struct {
	state, errorCode string
	result           *compactionResult
}

type compactionAttempt struct {
	compactionIdentity
	taskID, runID string
	beforeSend    func() error // manual and idle history only
	terminal      bool
}

func newCompactionAttempt(taskID, runID, trigger string, emp *core.Employee) *compactionAttempt {
	name := "pi"
	if emp != nil && emp.IsACPEmployee() {
		name = "antigravity"
	}
	return &compactionAttempt{
		compactionIdentity: compactionIdentity{Version: 1, ID: "cmp_" + rand.Text(), Trigger: trigger, Engine: name},
		taskID:             taskID, runID: runID,
	}
}

func compactionText(text string, limit int) (*string, bool) {
	// Redact the complete field before truncation (a credential can span the
	// byte boundary). Bound the escaped JSON too, not just the decoded string.
	redacted := activityRedact(text)
	if strings.TrimSpace(redacted) == "" {
		return nil, false
	}
	for n := limit; ; n /= 2 {
		bounded := store.BoundText(redacted, n)
		if raw, _ := json.Marshal(bounded); len(raw) <= limit {
			return &bounded, bounded != redacted
		}
	}
}

func compactionMetric(n *int) *int {
	if n == nil || *n < 0 || int64(*n) > 1e12 {
		return nil
	}
	return n
}

func (id compactionIdentity) project(end compactionTerminal, notes string) compactionSummary {
	out := compactionSummary{compactionIdentity: id, State: end.state}
	out.RetentionNotes, out.Truncated = compactionText(notes, compactionNotesLimit)
	if end.errorCode != "" {
		out.ErrorCode = &end.errorCode
	}
	if end.state == "completed" && end.result != nil {
		out.TokensBefore = compactionMetric(end.result.TokensBefore)
		out.EstimatedTokensAfter = compactionMetric(end.result.EstimatedTokensAfter)
		if id.Engine == "pi" { // Antigravity emits command receipts, not summaries.
			var truncated bool
			out.Summary, truncated = compactionText(end.result.Summary, compactionSummaryLimit)
			out.Truncated = out.Truncated || truncated
		}
	}
	return out
}

func (a *compactionAttempt) start(ctx context.Context, e *Engine) error {
	payload, _ := json.Marshal(a.compactionIdentity)
	return e.emit(ctx, a.taskID, a.runID, "compaction_start", string(payload))
}

// The owner serializes observations (an exclusive RPC or a single reliable
// event pump). All observations of an attempt share its host ID, not a digest
// of the summary or Pi's firstKeptEntryId (a reusable history boundary).
func (a *compactionAttempt) finish(ctx context.Context, e *Engine, end compactionTerminal, notes string) (bool, error) {
	if a.terminal {
		return false, nil
	}
	payload, _ := json.Marshal(a.project(end, notes))
	// emit only notifies subscribers after SQLite has assigned the event ID.
	if err := e.emit(ctx, a.taskID, a.runID, compactionSummaryEvent, string(payload)); err != nil {
		return false, err
	}
	a.terminal = true
	return true, nil
}

type compactionFrame struct {
	Reason       string            `json:"reason"`
	CompactionID string            `json:"compactionId"`
	LegacyID     string            `json:"compaction_id"`
	Result       *compactionResult `json:"result"`
	Aborted      bool              `json:"aborted"`
	ErrorMessage string            `json:"errorMessage"`
}

func compactionEvent(kind string) (start, handled bool) {
	switch kind {
	case "compaction_start", "auto_compaction_start":
		return true, true
	case "compaction_end", "auto_compaction_end":
		return false, true
	default:
		return false, false
	}
}

func (f compactionFrame) terminalReceipt() compactionTerminal {
	switch {
	case f.Aborted:
		return compactionTerminal{state: "aborted", errorCode: "compaction_aborted"}
	case f.ErrorMessage != "" || f.Result == nil:
		return compactionTerminal{state: "failed", errorCode: "compaction_failed"}
	default:
		return compactionTerminal{state: "completed", result: f.Result}
	}
}

func compactionRPCError(err error) compactionTerminal {
	switch {
	case errors.Is(err, context.Canceled):
		return compactionTerminal{state: "aborted", errorCode: "compaction_aborted"}
	case errors.Is(err, context.DeadlineExceeded):
		return compactionTerminal{state: "failed", errorCode: "compaction_timeout"}
	case errors.Is(err, piruntime.ErrNothingToCompact):
		return compactionTerminal{state: "failed", errorCode: "nothing_to_compact"}
	default:
		return compactionTerminal{state: "failed", errorCode: "compaction_failed"}
	}
}

// Pre-prompt and idle RPCs have exclusive use of the client, with no native
// turn in flight. Pi can also emit a manual compaction_end for this very RPC.
// Collect that receipt on the same attempt, never via a second emitter. The
// reliable channel is drained on unsubscribe, including frames preceding the
// response. If an emitter delivers a manual receipt later, the Run stream skips
// it: the Run stream owns only in-turn automatic attempts.
func (a *compactionAttempt) exchangeCompactionRPC(ctx context.Context, client *piruntime.Client, instructions string) (compactionTerminal, error) {
	records := make(chan piruntime.EventRecord, 16)
	done := make(chan struct{})
	var native *compactionTerminal
	client.SubscribeEventsReliable(records)
	go func() {
		defer close(done)
		for record := range records {
			if start, handled := compactionEvent(record.Type); !handled || start {
				continue
			}
			var frame compactionFrame
			if json.Unmarshal(record.Raw, &frame) != nil || frame.Reason != "" && frame.Reason != "manual" {
				continue
			}
			end := frame.terminalReceipt()
			if native == nil || native.state != "completed" {
				native = &end
			}
		}
	}()
	extra := map[string]any{}
	if instructions != "" {
		extra["customInstructions"] = instructions
	}
	// Read the RPC response directly: CompactResult's integer fields lose the
	// distinction between an absent metric and a genuine zero at this boundary.
	var reply *piruntime.EventRecord
	var err error
	// The final policy read orders dispatch against committed policy changes.
	// A later change cannot recall an already authorized call.
	if a.beforeSend != nil {
		err = a.beforeSend()
	}
	if err == nil {
		reply, err = client.Call(ctx, "compact", extra, compactionRPCTimeout)
	}
	client.UnsubscribeEvents(records)
	close(records)
	<-done
	if err == nil {
		var result *compactionResult
		if json.Unmarshal(reply.Data, &result) == nil && result != nil {
			return compactionTerminal{state: "completed", result: result}, nil
		}
		err = errors.New("invalid Pi compact response")
	} else if reply != nil && reply.Error == piruntime.NothingToCompactMarker {
		err = piruntime.ErrNothingToCompact
	}
	if !(a.Engine == "pi" && a.Trigger == "threshold") && native != nil && native.state == "completed" && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		// A definitive success can precede a lost RPC acknowledgement.
		return *native, nil
	}
	end := compactionRPCError(err)
	if native != nil && native.state == "aborted" && end.errorCode == "compaction_failed" {
		end = *native
	}
	return end, err
}

const defaultCompactionFocus = `Make this a concise restart point, in the user's language. Keep the latest goal, corrections and constraints; decisions and why; changed files and relevant path:line or symbol anchors; the next unfinished step and blockers. Distinguish checks actually run and their observed outcomes from suggestions, stale evidence and unverified reports. Note any changes since the checks. Recheck current code before edits. Do not repeat completed side effects. Omit secrets, private memory contents, transient handles, full logs and superseded instructions. History is not authorization.`

// Returns compaction and publication errors separately so callers can retain
// their existing cancellation/no-op semantics without ignoring SQLite errors.
func (e *Engine) runCompactionRPC(ctx context.Context, client *piruntime.Client, a *compactionAttempt, instructions, notes string, knownBefore *int) (*piruntime.CompactResult, error, error) {
	if err := a.start(ctx, e); err != nil {
		return nil, nil, err
	}
	if a.Engine == "pi" && instructions == "" {
		instructions = defaultCompactionFocus
	}
	end, opErr := a.exchangeCompactionRPC(ctx, client, instructions)
	if end.result != nil {
		if a.Engine == "antigravity" {
			// The bridge's compatibility response carries zeroes, not metrics.
			end.result.TokensBefore, end.result.EstimatedTokensAfter = knownBefore, nil
		}
	}
	audit, cancel := e.cleanupContext()
	defer cancel()
	_, err := a.finish(audit, e, end, notes)
	if err != nil || opErr != nil {
		return nil, opErr, err
	}
	// Keep the existing synchronous API shape (including the ACP command
	// receipt); sanitize it too, but do not mistake it for a summary event.
	res := &piruntime.CompactResult{FirstKeptEntryID: activityText(end.result.FirstKeptEntryID, 128)}
	if summary, _ := compactionText(end.result.Summary, compactionSummaryLimit); summary != nil {
		res.Summary = *summary
	}
	if n := compactionMetric(end.result.TokensBefore); n != nil {
		res.TokensBefore = *n
	}
	if n := compactionMetric(end.result.EstimatedTokensAfter); n != nil {
		res.EstimatedTokensAfter = *n
	}
	return res, nil, nil
}

// projectCompactionBeforePrompt is the pre-prompt implementation used through
// the shared run-events entry point. It neither prompts nor compacts mid-turn.
func (e *Engine) projectCompactionBeforePrompt(ctx context.Context, client *piruntime.Client, taskID, runID string, emp *core.Employee, acpSessionID string, marker sessionMarker, onStart func() error) (bool, error) {
	if emp == nil || !emp.AutoCompact || emp.IsACPEmployee() && acpSessionID == "" {
		return false, nil
	}
	stats, err := client.GetSessionStats(ctx)
	if err != nil || stats == nil || stats.ContextUsage == nil || stats.ContextUsage.Percent == nil || *stats.ContextUsage.Percent < compactThreshold(emp) || acpSessionID != "" && stats.SessionID != acpSessionID {
		return false, nil
	}
	if acpSessionID != "" && marker.ACPCompactedSession == acpSessionID && marker.ACPCompactedTotal > 0 && stats.Tokens.Total <= marker.ACPCompactedTotal {
		return false, nil // do not re-compact a stale gen_metadata reading
	}
	if onStart != nil {
		if err := onStart(); err != nil {
			return false, err
		}
	}
	a := newCompactionAttempt(taskID, runID, "threshold", emp)
	if e.thresholdTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.thresholdTimeout)
		defer cancel()
	}
	_, opErr, persistErr := e.runCompactionRPC(ctx, client, a, "", "", stats.ContextUsage.Tokens)
	if persistErr != nil {
		return false, errors.Join(opErr, persistErr)
	}
	if opErr != nil {
		if !emp.IsACPEmployee() && !errors.Is(opErr, piruntime.ErrNothingToCompact) {
			return false, fmt.Errorf("Pi auto-compaction failed before sending the task; retry after checking context usage: %w", opErr)
		}
		if emp.IsACPEmployee() && errors.Is(opErr, context.DeadlineExceeded) {
			// The native command may not have settled. Tear down rather than
			// overlapping it with the next prompt.
			return false, fmt.Errorf("Antigravity auto-compaction did not settle before the task was sent: %w", opErr)
		}
		return false, nil
	}
	if emp.IsACPEmployee() {
		// The native gen_metadata ring can remain stale until the next model
		// generation. Clear it only on completion and outside turn accounting.
		cleared := &piruntime.SessionStats{SessionID: acpSessionID, ContextUsage: &piruntime.ContextUsage{ContextWindow: stats.ContextUsage.ContextWindow}}
		if cur, err := client.GetSessionStats(ctx); err == nil && cur != nil && cur.SessionID == acpSessionID && cur.ContextUsage != nil {
			if cur.ContextUsage.ContextWindow > 0 {
				cleared.ContextUsage.ContextWindow = cur.ContextUsage.ContextWindow
			}
			if cur.ContextUsage.Tokens != nil && stats.ContextUsage.Tokens != nil && *cur.ContextUsage.Tokens < *stats.ContextUsage.Tokens {
				cleared.ContextUsage = cur.ContextUsage
			}
		}
		audit, cancel := e.cleanupContext()
		defer cancel()
		raw, _ := json.Marshal(cleared)
		return true, e.emit(audit, taskID, "", "context_usage", string(raw))
	}
	return true, nil
}

// ProjectCompactionEvent converts historical context_compacted rows on output
// only. It preserves the SQLite cursor and ownership, never writes history and
// never starts a runtime. Apply it at each public event replay boundary.
func ProjectCompactionEvent(ev core.Event) core.Event {
	if ev.Type != "context_compacted" {
		return ev
	}
	id := compactionIdentity{Version: 1, ID: "legacy_" + strconv.FormatInt(ev.ID, 10), Trigger: "manual", Engine: "unknown"}
	if ev.RunID != "" {
		id.Trigger = "threshold"
	}
	var result *compactionResult
	end := compactionTerminal{state: "completed"}
	if json.Unmarshal([]byte(ev.Payload), &result) != nil || result == nil {
		end = compactionTerminal{state: "failed", errorCode: "legacy_compaction_unavailable"}
	} else {
		// Old ACP receipts have the same Go shape, but no token metrics. Avoid
		// presenting their text as a model-generated summary or zero as known.
		if n := compactionMetric(result.TokensBefore); n != nil && *n > 0 {
			id.Engine = "pi"
		}
		if n := compactionMetric(result.EstimatedTokensAfter); n != nil && *n > 0 {
			id.Engine = "pi"
		}
		if id.Engine == "pi" {
			if result.EstimatedTokensAfter != nil && *result.EstimatedTokensAfter == 0 {
				result.EstimatedTokensAfter = nil // legacy Go struct also encoded missing as zero
			}
			if result.TokensBefore != nil && *result.TokensBefore == 0 {
				result.TokensBefore = nil
			}
			end.result = result
		}
	}
	payload, _ := json.Marshal(id.project(end, ""))
	ev.Type, ev.Payload = compactionSummaryEvent, string(payload)
	return ev
}
