package api

import (
	"errors"
	"net/http"

	"botsteam/internal/store"
)

func (s *Server) handleTurnUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := s.engine.GetTurnUsage(r.Context(), r.PathValue("id"))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrUsageTaskNotFound) {
			status = 404
		}
		if errors.Is(err, store.ErrUsageRootRequired) {
			status = 400
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, 200, usage)
}
