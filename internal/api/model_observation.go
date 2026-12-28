package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sync"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

const maxModelObservationCalls = 128
const maxObservationDuration = 7 * 24 * 60 * 60 * 1000

// Only fixed metadata crosses this boundary. Missing tokens mean unknown, not 0.
// Per-request diagnostics never feed token accounting or context occupancy.
type modelObservation struct {
	Call                 int                    `json:"call"`
	Protocol             string                 `json:"protocol"`
	SystemSHA256         string                 `json:"system_sha256"`
	ToolsSHA256          string                 `json:"tools_sha256"`
	SystemBytes          *int64                 `json:"system_bytes"`
	ToolsBytes           *int64                 `json:"tools_bytes"`
	DeliverySavedBytes   *int64                 `json:"delivery_saved_bytes,omitempty"`
	GapMS                *int64                 `json:"gap_ms"`
	FirstStreamEventMS   *int64                 `json:"first_stream_event_ms,omitempty"`
	ResponseDurationMS   *int64                 `json:"response_duration_ms,omitempty"`
	RequestedCachePolicy string                 `json:"requested_cache_policy"`
	BreakpointCount      *int64                 `json:"breakpoint_count"`
	CacheKeyPresent      *bool                  `json:"cache_key_present,omitempty"`
	Tokens               modelObservationTokens `json:"tokens"`
	Settled              bool                   `json:"settled"`
	StopReason           string                 `json:"stop_reason"`
}

type modelObservationTokens struct {
	Input      *int64 `json:"input,omitempty"`
	Output     *int64 `json:"output,omitempty"`
	CacheRead  *int64 `json:"cacheRead,omitempty"`
	CacheWrite *int64 `json:"cacheWrite,omitempty"`
}

var observationHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

func observationEnum(value string, allowed ...string) bool {
	for _, item := range allowed {
		if value == item {
			return true
		}
	}
	return false
}
func observationRange(value *int64, max int64) bool {
	return value == nil || *value >= 0 && *value <= max
}
func (o modelObservation) valid() bool {
	if o.Call < 1 || o.Call > maxModelObservationCalls ||
		!observationEnum(o.Protocol, "anthropic-messages", "openai-responses", "openai-completions", "unknown") ||
		!observationEnum(o.RequestedCachePolicy, "provider_default", "ephemeral_5m", "ephemeral_1h", "mixed", "unknown") ||
		!observationEnum(o.StopReason, "stop", "length", "toolUse", "error", "aborted", "unknown") ||
		o.Settled != observationEnum(o.StopReason, "stop", "length", "toolUse") ||
		o.Call == 1 && o.GapMS != nil {
		return false
	}
	if n := o.DeliverySavedBytes; n != nil && (o.Call != 1 || *n <= 0 || *n > 32<<20 || o.Protocol == "unknown") {
		return false
	}
	for _, pair := range []struct {
		hash string
		size *int64
	}{{o.SystemSHA256, o.SystemBytes}, {o.ToolsSHA256, o.ToolsBytes}} {
		if pair.hash != "" && !observationHash.MatchString(pair.hash) || !observationRange(pair.size, 32*1024*1024) || (pair.hash == "") != (pair.size == nil) {
			return false
		}
	}
	if !observationRange(o.GapMS, maxObservationDuration) || !observationRange(o.FirstStreamEventMS, maxObservationDuration) || !observationRange(o.BreakpointCount, 1024) {
		return false
	}
	if d := o.ResponseDurationMS; d != nil && (*d <= 0 || *d > maxObservationDuration || !o.Settled || o.Tokens.Output == nil || *o.Tokens.Output <= 0) {
		return false
	}
	for _, value := range []*int64{o.Tokens.Input, o.Tokens.Output, o.Tokens.CacheRead, o.Tokens.CacheWrite} {
		if !observationRange(value, 1_000_000_000) || !o.Settled && value != nil {
			return false
		}
	}
	return true
}

type modelObservationKey struct {
	server *Server
	runID  string
}
type modelObservationTracker struct {
	mu      sync.Mutex
	calls   [maxModelObservationCalls]bool
	highest int
	speed   core.ResponseSpeed
}

// Run tokens do not survive restart. Retain only a 128-call ledger
// per live Run; cancellation drops it, and no prompt/request data is kept here.
var modelObservationRuns sync.Map

func (s *Server) serveModelObservation(w http.ResponseWriter, r *http.Request, run permissions.Run) {
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, 400, "invalid bounded model observation")
		return
	}
	// Require the full fixed contract, including explicit nulls for unknowns.
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		writeError(w, 400, "invalid bounded model observation")
		return
	}
	for _, name := range []string{"call", "protocol", "system_sha256", "tools_sha256", "system_bytes", "tools_bytes", "gap_ms", "requested_cache_policy", "breakpoint_count", "tokens", "settled", "stop_reason"} {
		value, ok := fields[name]
		if !ok || string(value) == "null" && observationEnum(name, "call", "protocol", "system_sha256", "tools_sha256", "requested_cache_policy", "tokens", "settled", "stop_reason") {
			writeError(w, 400, "invalid bounded model observation")
			return
		}
	}
	for name := range fields {
		if !observationEnum(name, "call", "protocol", "system_sha256", "tools_sha256", "system_bytes", "tools_bytes", "delivery_saved_bytes", "gap_ms", "first_stream_event_ms", "response_duration_ms", "requested_cache_policy", "breakpoint_count", "cache_key_present", "tokens", "settled", "stop_reason") {
			writeError(w, 400, "invalid bounded model observation")
			return
		}
	}
	var tokenFields map[string]json.RawMessage
	if json.Unmarshal(fields["tokens"], &tokenFields) != nil {
		writeError(w, 400, "invalid bounded model observation")
		return
	}
	for name := range tokenFields {
		if !observationEnum(name, "input", "output", "cacheRead", "cacheWrite") {
			writeError(w, 400, "invalid bounded model observation")
			return
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var o modelObservation
	if d.Decode(&o) != nil || d.Decode(new(any)) != io.EOF || !o.valid() {
		writeError(w, 400, "invalid bounded model observation")
		return
	}
	if run.Context == nil || run.Context.Done() == nil || run.Context.Err() != nil || r.Context().Err() != nil {
		writeError(w, 409, "model observation requires a live Run")
		return
	}
	key := modelObservationKey{s, run.RunID}
	value, loaded := modelObservationRuns.LoadOrStore(key, &modelObservationTracker{})
	if !loaded {
		context.AfterFunc(run.Context, func() { modelObservationRuns.CompareAndDelete(key, value) })
	}
	tracker := value.(*modelObservationTracker)
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	latest, err := s.store.GetLatestRunByTask(r.Context(), run.TaskID)
	// Pi attempts currently remain "starting" in durable storage until settlement.
	// Both nonterminal Run states require the live Broker context and running task.
	if err != nil || latest == nil || latest.ID != run.RunID || (latest.Status != core.RunStarting && latest.Status != core.RunRunning) || latest.FinishedAt != nil || run.Context.Err() != nil {
		writeError(w, 409, "model observation requires a live Run")
		return
	}
	task, err := s.store.GetTask(r.Context(), run.TaskID)
	if err != nil || task == nil || task.Status != core.TaskRunning || task.ProjectID != run.ProjectID || task.Control != nil && task.Control.UserInterrupted {
		writeError(w, 409, "model observation requires an active task")
		return
	}
	// Exactly one immutable record per call, even for late/out-of-order reports.
	// A partial/error record stays unknown rather than inventing a zero usage.
	if !tracker.calls[o.Call-1] {
		// Persist a run-local cumulative diagnostic. Historical turn lists then
		// need only the latest indexed observation, not every request payload.
		highest, speed := max(tracker.highest, o.Call), tracker.speed
		if o.ResponseDurationMS != nil {
			speed.MeasuredCalls++
			speed.OutputTokens += *o.Tokens.Output
			speed.DurationMS += *o.ResponseDurationMS
		}
		speed.Partial = speed.MeasuredCalls != highest || highest == maxModelObservationCalls
		record := struct {
			modelObservation
			Speed *core.ResponseSpeed `json:"run_speed,omitempty"`
		}{modelObservation: o}
		if speed.MeasuredCalls > 0 {
			record.Speed = &speed
		}
		payload, _ := json.Marshal(record)
		if err := s.engine.RecordHostEvent(r.Context(), run.TaskID, run.RunID, "model_observation", string(payload)); err != nil {
			writeError(w, 409, "model observation not recorded")
			return
		}
		tracker.highest, tracker.speed = highest, speed
		tracker.calls[o.Call-1] = true
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
