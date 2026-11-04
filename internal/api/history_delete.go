package api

import (
	"errors"
	"net/http"
	"strings"

	"botsteam/internal/store"
)

func writeHistoryDeleteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrHistoryNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrHistoryBusy):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "could not confirm history deletion; refresh to verify before retrying")
	}
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || strings.HasPrefix(id, "direct_") {
		writeError(w, http.StatusBadRequest, "choose a project folder, not a directoryless Bot chat")
		return
	}
	// Match project opening/updating so a stale UI save cannot recreate this ID.
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	if err := s.engine.DeleteHistory(r.Context(), id, ""); err != nil {
		writeHistoryDeleteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	id, projectID := r.PathValue("id"), r.URL.Query().Get("project_id")
	if id == "" || projectID == "" {
		writeError(w, http.StatusBadRequest, "project_id and conversation ID required")
		return
	}
	if err := s.engine.DeleteHistory(r.Context(), projectID, id); err != nil {
		writeHistoryDeleteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "project_id": projectID})
}
