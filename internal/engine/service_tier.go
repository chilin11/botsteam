package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"botsteam/internal/piruntime"
)

// The bridge can only report observations for a live Run's frozen configuration.
// Entries are removed after the Pi process/stream has closed, not on UI edits.
var serviceTierRuns sync.Map // serviceTierRunKey -> *serviceTierTracker

type serviceTierRunKey struct {
	engine *Engine
	runID  string
}
type serviceTierTracker struct {
	mu       sync.Mutex
	taskID   string
	snapshot piruntime.ServiceTierSnapshot
	calls    map[int]string
	overflow bool
	closed   bool
}

func (e *Engine) beginServiceTierRun(ctx context.Context, taskID, runID string, s piruntime.ServiceTierSnapshot) (func(), error) {
	raw, _ := json.Marshal(s)
	if err := e.emit(ctx, taskID, runID, "service_tier_config", string(raw)); err != nil {
		return nil, err
	}
	key := serviceTierRunKey{e, runID}
	tracker := &serviceTierTracker{taskID: taskID, snapshot: s, calls: make(map[int]string)}
	serviceTierRuns.Store(key, tracker)
	return func() {
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		if tracker.closed {
			return
		}
		tracker.closed = true
		cleanup, cancel := e.cleanupContext()
		defer cancel()
		for call, phase := range tracker.calls {
			if phase != "requested" {
				continue
			}
			raw, _ := json.Marshal(piruntime.ServiceTierObservation{Call: call, Phase: "unknown", Requested: s.Wire})
			_ = e.emit(cleanup, taskID, runID, "service_tier_unknown", string(raw))
		}
		serviceTierRuns.Delete(key)
	}, nil
}

func (e *Engine) RecordServiceTierObservation(ctx context.Context, taskID, runID string, o piruntime.ServiceTierObservation) error {
	if err := o.Validate(); err != nil {
		return err
	}
	value, ok := serviceTierRuns.Load(serviceTierRunKey{e, runID})
	if !ok {
		return errors.New("service-tier Run is not active")
	}
	tracker := value.(*serviceTierTracker)
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.closed {
		return errors.New("service-tier Run has ended")
	}
	if tracker.taskID != taskID || tracker.snapshot.Wire == "" || tracker.snapshot.Wire != o.Requested {
		return errors.New("service-tier observation does not match frozen Run")
	}
	if o.Call == piruntime.MaxServiceTierCalls+1 {
		if tracker.overflow {
			return nil
		}
	} else {
		prev := tracker.calls[o.Call]
		if o.Phase == "requested" {
			if prev != "" {
				return nil
			}
		} else {
			if prev == "" {
				return errors.New("service-tier result requires a request")
			}
			if prev != "requested" {
				return nil
			}
		}
	}
	// Derive status from whitelisted observable tier, never trust a caller's success label.
	if o.Actual != "" {
		o.Phase = "fallback"
		if piruntime.SameServiceTier(o.Requested, o.Actual) {
			o.Phase = "confirmed"
		}
	}
	raw, _ := json.Marshal(o)
	if err := e.emit(ctx, taskID, runID, "service_tier_"+o.Phase, string(raw)); err != nil {
		return err
	}
	if o.Call == piruntime.MaxServiceTierCalls+1 {
		tracker.overflow = true
	} else {
		tracker.calls[o.Call] = o.Phase
	}
	return nil
}

// Apply only Go-owned, frozen routing settings. No prompt/cache/model/thinking changes.
func serviceTierEnv(env map[string]string, s piruntime.ServiceTierSnapshot, provider, model string) {
	env["BOTSTEAM_SERVICE_TIER"] = s.Wire
	env["BOTSTEAM_SERVICE_TIER_PROVIDER"] = provider
	env["BOTSTEAM_SERVICE_TIER_MODEL"] = model
}
