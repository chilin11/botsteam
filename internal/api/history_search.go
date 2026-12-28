package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"botsteam/internal/store"
)

func (s *Server) handleRecentConversations(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("include_status") == "1" {
		s.handleRecentStatus(w, r)
		return
	}
	list, err := s.store.RecentConversations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read recent conversations")
		return
	}
	writeNegotiatedJSON(w, r, http.StatusOK, list)
}

func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get("project_id")
	if projectID == "" {
		writeError(w, http.StatusBadRequest, "project_id required")
		return
	}
	archived := r.URL.Query().Get("archived") == "1"
	if r.URL.Query().Get("include_activity") == "1" {
		list, err := s.store.ListConversationsWithActivity(r.Context(), projectID, archived)
		if err != nil {
			writeError(w, 500, "could not read conversation activity")
			return
		}
		writeNegotiatedJSON(w, r, http.StatusOK, list)
		return
	}
	list, err := s.store.ListConversations(r.Context(), projectID, archived)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeNegotiatedJSON(w, r, http.StatusOK, list)
}

func (s *Server) handleHistorySearch(w http.ResponseWriter, r *http.Request) {
	before := int64(0)
	if raw := r.URL.Query().Get("before"); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			writeError(w, http.StatusBadRequest, "invalid search cursor")
			return
		}
		before = value
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := s.store.SearchHistory(ctx, r.URL.Query().Get("q"), r.URL.Query().Get("project_id"), before)
	if errors.Is(err, store.ErrHistoryQuery) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "history search unavailable; retry or narrow the project scope")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	item, err := s.store.GetConversation(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "conversation unavailable")
		return
	}
	if item == nil || item.ProjectID != r.URL.Query().Get("project_id") {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleHistoryProject(w http.ResponseWriter, r *http.Request) {
	item, err := s.store.GetProject(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "project unavailable")
		return
	}
	if item == nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	writeJSON(w, http.StatusOK, item)
}
