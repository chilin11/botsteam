package api

import (
	"errors"
	"net/http"

	"botsteam/internal/store"
)

func (s *Server) storageStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.store.StorageStatus(r.Context())
	if err != nil {
		writeError(w, 500, "storage status unavailable")
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) storageSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Auto *bool `json:"auto_prune"`
	}
	if decode(r, &req) != nil || req.Auto == nil {
		writeError(w, 400, "auto_prune must be a boolean")
		return
	}
	if err := s.store.SetAutoPrune(r.Context(), *req.Auto); err != nil {
		writeError(w, 500, "storage settings unavailable")
		return
	}
	writeJSON(w, 200, req)
}

func (s *Server) storagePrune(w http.ResponseWriter, r *http.Request) {
	var req *struct{}
	if decode(r, &req) != nil || req == nil {
		writeError(w, 400, "expected an empty JSON object")
		return
	}
	result, err := s.store.PruneStorage(r.Context())
	if errors.Is(err, store.ErrStorageBusy) {
		writeError(w, 409, "storage maintenance in progress")
		return
	}
	if err != nil {
		writeError(w, 500, "storage cleanup failed")
		return
	}
	writeJSON(w, 200, result)
}
