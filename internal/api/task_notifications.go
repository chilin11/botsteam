package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"botsteam/internal/store"
)

// Journal installation is done explicitly at startup before Engine recovery.
func (s *Server) registerTaskNotificationRoutes() {
	s.mux.HandleFunc("GET /api/task-notifications", s.handleTaskNotifications)
}

func (s *Server) handleTaskNotifications(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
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
