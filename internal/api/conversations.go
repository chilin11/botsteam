package api

import (
	"errors"
	"net/http"

	"botsteam/internal/store"
)

func (s *Server) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID string `json:"project_id"`
		Title     string `json:"title"`
	}
	if decode(r, &req) != nil || req.ProjectID == "" {
		writeError(w, http.StatusBadRequest, "project_id required")
		return
	}
	c, err := s.store.CreateConversation(r.Context(), req.ProjectID, req.Title)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleUpdateConversation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID string  `json:"project_id"`
		Title     *string `json:"title"`
		Archived  *bool   `json:"archived"`
	}
	if decode(r, &req) != nil || req.ProjectID == "" || (req.Title == nil && req.Archived == nil) {
		writeError(w, http.StatusBadRequest, "project_id and title or archived required")
		return
	}
	c, err := s.store.UpdateConversation(r.Context(), r.PathValue("id"), req.ProjectID, req.Title, req.Archived)
	if errors.Is(err, store.ErrConversationNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c)
}
