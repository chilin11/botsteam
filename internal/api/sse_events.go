package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"botsteam/internal/core"
)

func (s *Server) handleSSEEvents(w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get("project_id")
	if projectID == "" {
		writeError(w, 400, "project_id required")
		return
	}
	project, err := s.store.GetProject(r.Context(), projectID)
	if err != nil || project == nil {
		writeError(w, 404, "project not found")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after_id"), 10, 64)
	if last, e := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64); e == nil && last > after {
		after = last
	}
	if after < 0 {
		after = 0
	}
	conversationID := r.URL.Query().Get("conversation_id")
	projectUpdates := conversationID != "" && r.URL.Query().Get("project_updates") == "1"
	boundaryScope := conversationID
	if projectUpdates {
		boundaryScope = ""
	}
	wake, unsubscribe := s.store.SubscribeEventWake(projectID)
	defer unsubscribe()
	replayThrough, err := s.store.LatestConversationEventID(r.Context(), projectID, boundaryScope)
	if err != nil {
		writeError(w, 500, "event history unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	relink := time.NewTicker(2 * time.Second)
	defer relink.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	mobile := r.URL.Query().Get("mobile") == "1"
	writeEvent := func(ev core.Event) bool {
		ev = projectReplayEvent(ev)
		if mobile {
			ev = projectMobileEvent(ev)
		}
		raw, err := json.Marshal(ev)
		if err != nil {
			return false
		}
		_, err = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", ev.ID, raw)
		return err == nil
	}
	binding, _ := strconv.ParseInt(r.URL.Query().Get("binding_revision"), 10, 64)
	writeBinding := func() bool {
		written, err := s.WriteProjectPathChange(w, r.Context(), projectID, &binding)
		if written {
			flusher.Flush()
		}
		return err == nil
	}
	if !writeBinding() {
		return
	}
	checkPage := func() bool {
		if r.Context().Err() != nil {
			return false
		}
		select {
		case <-relink.C:
			return writeBinding()
		default:
			return true
		}
	}
	const pageSize = 200
	// Only the selected history is replayed, even if live project notices are
	// enabled. A sparse conversation can end before the global high-water mark.
	for after < replayThrough {
		if !checkPage() {
			return
		}
		events, err := s.store.ListConversationEvents(r.Context(), projectID, conversationID, after, pageSize)
		if err != nil {
			return
		}
		for _, ev := range events {
			if ev.ID > replayThrough {
				break
			}
			if !writeEvent(ev) {
				return
			}
			after = ev.ID
		}
		if len(events) > 0 {
			flusher.Flush()
		}
		if len(events) < pageSize || events[len(events)-1].ID >= replayThrough {
			after = replayThrough
			break
		}
	}
	if _, err = fmt.Fprintf(w, "event: stream_ready\ndata: {\"after_id\":%d}\n\n", after); err != nil {
		return
	}
	flusher.Flush()
	for {
		if !checkPage() {
			return
		}
		var events []core.Event
		if projectUpdates {
			events, err = s.store.ListConversationUpdates(r.Context(), projectID, conversationID, after, pageSize)
		} else {
			events, err = s.store.ListConversationEvents(r.Context(), projectID, conversationID, after, pageSize)
		}
		if err != nil {
			return
		}
		changed, written := false, false
		for _, ev := range events {
			after = ev.ID
			if ev.TaskID == "" {
				changed = changed || invalidatesProjectView(ev.Type)
				continue
			}
			if !writeEvent(ev) {
				return
			}
			written = true
		}
		if changed {
			if _, err = fmt.Fprint(w, "event: project_update\ndata: {}\n\n"); err != nil {
				return
			}
		}
		if written || changed {
			flusher.Flush()
		}
		if len(events) == pageSize {
			continue
		}
		var window <-chan time.Time
		signals := wake
	wait:
		for {
			select {
			case <-r.Context().Done():
				return
			case <-signals:
				signals = nil
				window = time.After(16 * time.Millisecond)
			case <-window:
				break wait
			case <-tick.C:
				break wait
			case <-relink.C:
				if !writeBinding() {
					return
				}
			case <-heartbeat.C:
				if _, err = fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}
