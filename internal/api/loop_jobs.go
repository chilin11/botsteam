package api

import (
	"errors"
	"net/http"

	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func (s *Server) routeLoopJobs() {
	s.mux.HandleFunc("GET /api/loops", func(w http.ResponseWriter, r *http.Request) {
		rows, err := s.store.ListLoopJobs(r.Context(), r.URL.Query().Get("project_id"))
		if err != nil {
			writeError(w, 500, "could not load Loops")
			return
		}
		writeJSON(w, http.StatusOK, rows)
	})
	s.mux.HandleFunc("POST /api/loops", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
		var req engine.CreateLoopJobRequest
		if decode(r, &req) != nil {
			writeError(w, 400, "invalid Loop request")
			return
		}
		if req.PlanFirst {
			planError(w, 400, "plan_first_unsupported_mode")
			return
		}
		job, err := s.engine.CreateLoopJob(r.Context(), req)
		if err != nil {
			writeLoopError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, job)
	})
	s.mux.HandleFunc("POST /api/loops/{id}", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		var req struct {
			Revision int   `json:"revision"`
			Active   *bool `json:"active"`
		}
		if decode(r, &req) != nil || req.Active == nil || req.Revision < 1 {
			writeError(w, 400, "revision and active required")
			return
		}
		job, err := s.engine.SetLoopJobActive(r.Context(), r.PathValue("id"), req.Revision, *req.Active)
		if err != nil {
			writeLoopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, job)
	})
}

func writeLoopError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrLoopNotFound):
		writeError(w, 404, err.Error())
	case errors.Is(err, store.ErrLoopConflict), errors.Is(err, store.ErrHistoryBusy), errors.Is(err, engine.ErrProjectStopping):
		writeError(w, 409, err.Error())
	case errors.Is(err, engine.ErrClosed):
		writeError(w, 503, err.Error())
	default:
		writeError(w, 400, err.Error())
	}
}
