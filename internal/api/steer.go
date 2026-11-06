package api

import (
	"net/http"

	"botsteam/internal/engine"
)

func (s *Server) handleSteerTask(w http.ResponseWriter, r *http.Request) {
	var req engine.SteerRequest
	if decode(r, &req) != nil {
		writeError(w, http.StatusBadRequest, "invalid steering request")
		return
	}
	receipt, err := s.engine.SteerTask(r.Context(), r.PathValue("id"), req)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}
