package api

import (
	"errors"
	"net/http"

	"botsteam/internal/store"
)

func (s *Server) handleTurnUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := s.engine.GetTurnUsage(r.Context(), r.PathValue("id"))
	if err != nil {
		writeUsageError(w, err)
		return
	}
	writeJSON(w, 200, usage)
}

// handleConversationUsage reports all rounds of the conversation that owns the
// given root task, so clients need no separate project/direct scope identifier.
func (s *Server) handleConversationUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := s.engine.GetConversationUsage(r.Context(), r.PathValue("id"))
	if err != nil {
		writeUsageError(w, err)
		return
	}
	if r.URL.Query().Get("summary") == "1" {
		writeJSON(w, 200, map[string]any{
			"rounds":         usage.Rounds,
			"counted_rounds": usage.CountedRounds,
			"complete":       usage.Complete,
			"tokens":         usage.Tokens,
		})
		return
	}
	writeJSON(w, 200, usage)
}

func writeUsageError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, store.ErrUsageTaskNotFound) {
		status = 404
	}
	if errors.Is(err, store.ErrUsageRootRequired) {
		status = 400
	}
	writeError(w, status, err.Error())
}
