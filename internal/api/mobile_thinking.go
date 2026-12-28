package api

import (
	"botsteam/internal/store"
	"encoding/json"
	"net/http"
)

const thinkingEventBudget = 256<<10 - 160

type mobileThinkingPage struct {
	SyncVersion int           `json:"sync_version"`
	Events      []mobileEvent `json:"events"`
	NextAfterID int64         `json:"next_after_id"`
	HasMore     bool          `json:"has_more"`
	Available   bool          `json:"available"`
}

func (s *Server) handleMobileThinking(w http.ResponseWriter, r *http.Request) {
	m, q, ok := mobileQuery(w, r, "task_id", "run_id", "first_event_id", "last_event_id", "after_id")
	if !ok {
		return
	}
	first, a := mobileNumber(q.Get("first_event_id"))
	last, b := mobileNumber(q.Get("last_event_id"))
	after, c := mobileNumber(q.Get("after_id"))
	if !a || !b || !c || first == 0 || last < first || after > last || after != 0 && after < first-1 || q.Get("history_epoch") == "" || q.Get("task_id") == "" || q.Get("run_id") == "" {
		mobileError(w, 400, "invalid_sync_query")
		return
	}
	events, err := s.store.MobileThinking(r.Context(), m, store.MobileThinkingRange{TaskID: q.Get("task_id"), RunID: q.Get("run_id"), HistoryEpoch: q.Get("history_epoch"), First: first, Last: last, After: after})
	if err != nil {
		mobileFailure(w, err)
		return
	}
	page := mobileThinkingPage{SyncVersion: 1, Events: []mobileEvent{}, NextAfterID: after, Available: true}
	size := 0
	for _, e := range events {
		v := mobileEvent{Event: projectReplayEvent(e), FirstID: e.ID, FirstCreatedAt: e.CreatedAt, MergedCount: 1}
		raw, err := json.Marshal(v)
		if err != nil {
			mobileFailure(w, err)
			return
		}
		if size+len(raw)+1 > thinkingEventBudget {
			break
		}
		size += len(raw) + 1
		page.Events = append(page.Events, v)
		page.NextAfterID = e.ID
	}
	page.HasMore = page.NextAfterID < last
	if page.HasMore && len(page.Events) == 0 {
		mobileFailure(w, store.ErrThinkingUnavailable)
		return
	}
	writeNegotiatedJSON(w, r, 200, page)
}
