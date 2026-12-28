package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"botsteam/internal/store"
)

type mobileOpen struct {
	SyncVersion int `json:"sync_version"`
	store.MobileHistory
	ScopeKey store.MobileScope `json:"scope_key"`
}
type mobileCheckpoint struct {
	AfterID int64 `json:"after_id"`
}

func (s *Server) handleMobileEvents(w http.ResponseWriter, r *http.Request) {
	m, q, ok := mobileQuery(w, r, "after_id", "project_updates", "binding_revision")
	if !ok {
		return
	}
	var binding int64
	if q.Has("binding_revision") {
		binding, ok = mobileNumber(q.Get("binding_revision"))
		if !ok {
			mobileError(w, 400, "invalid_sync_query")
			return
		}
	}
	epoch := q.Get("history_epoch")
	after, valid := mobileNumber(q.Get("after_id"))
	headers := r.Header.Values("Last-Event-ID")
	if epoch == "" || !valid || len(headers) > 1 || q.Has("project_updates") && q.Get("project_updates") != "1" {
		mobileError(w, 400, "invalid_sync_query")
		return
	}
	if len(headers) == 1 {
		last, ok := mobileNumber(headers[0])
		if !ok || last != after {
			mobileError(w, 400, "cursor_mismatch")
			return
		}
	}
	f, ok := w.(http.Flusher)
	if !ok {
		mobileError(w, 500, "stream_unsupported")
		return
	}
	ctx := r.Context()
	wake, stop := s.store.SubscribeEventWake(m.ProjectID)
	defer stop()
	b, err := s.store.MobileBoundary(ctx, m, epoch, after)
	if err != nil {
		mobileFailure(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(name string, data any) bool {
		if ctx.Err() != nil {
			return false
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return false
		}
		_, err = fmt.Fprintf(w, "%s\ndata: %s\n\n", name, raw)
		return err == nil
	}
	if !send("event: sync_open", mobileOpen{1, b.MobileHistory, m}) {
		return
	}
	writeBinding := func() bool {
		written, err := s.WriteProjectPathChange(w, ctx, m.ProjectID, &binding)
		if written {
			f.Flush()
		}
		return err == nil
	}
	f.Flush()
	if !writeBinding() {
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	replay := true
	bound := b.Through
	for ctx.Err() == nil {
		batch, err := s.store.MobileEvents(ctx, m, epoch, after, bound)
		if err != nil {
			if errors.Is(err, store.ErrMobileEpoch) || errors.Is(err, store.ErrMobileScope) {
				code := "history_epoch_changed"
				if errors.Is(err, store.ErrMobileScope) {
					code = "scope_not_found"
				} else {
					// A relink commits its binding invalidation and epoch together.
					writeBinding()
				}
				send("event: sync_reset", map[string]any{"code": code, "reset": true})
				f.Flush()
			}
			return
		}
		for _, v := range mobileProjection(batch.Events) {
			if !send(fmt.Sprintf("id: %d", v.ID), v) {
				return
			}
		}
		advanced := batch.After > after
		after = batch.After
		if replay {
			if batch.Full && after < bound {
				f.Flush()
				continue
			}
			after = bound
			replay = false
			bound = math.MaxInt64
			if !send("event: stream_ready", mobileCheckpoint{after}) {
				return
			}
			f.Flush()
			continue
		}
		if q.Get("project_updates") == "1" {
			for _, kind := range batch.OtherTypes {
				if invalidatesProjectView(kind) {
					if !send("event: project_update", struct{}{}) {
						return
					}
					break
				}
			}
		}
		if advanced {
			if !send("event: checkpoint", mobileCheckpoint{after}) {
				return
			}
			f.Flush()
		}
		if batch.Full {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-tick.C:
			if !writeBinding() {
				return
			}
		case <-heartbeat.C:
			if _, err = fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			f.Flush()
		}
	}
}
