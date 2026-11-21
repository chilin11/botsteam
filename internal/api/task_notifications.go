package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"botsteam/internal/store"
)

// Call once from Server.routes; existing UI authentication middleware applies.
// Initialization is synchronous so no accepted task can outrun the journal.
func (s *Server) registerTaskNotificationRoutes() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := s.store.InitTaskNotifications(ctx)
	cancel()
	s.mux.HandleFunc("GET /api/task-notifications", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "task notifications unavailable; restart to retry initialization")
			return
		}
		s.handleTaskNotifications(w, r)
	})
}

func (s *Server) handleTaskNotifications(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if len(query) > 1 || len(query["cursor"]) > 1 || len(query) == 1 && query["cursor"] == nil {
		writeError(w, http.StatusBadRequest, "only a single global cursor is supported")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	page, err := s.store.TaskNotifications(ctx, query.Get("cursor"))
	if errors.Is(err, store.ErrTaskNotificationCursor) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "task notifications unavailable; retry later")
		return
	}
	writeJSON(w, http.StatusOK, page)
}
