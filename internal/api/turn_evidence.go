package api

import (
	"botsteam/internal/engine"
	"net/http"
)

func (s *Server) handleTurnEvidence(w http.ResponseWriter, r *http.Request) {
	tasks := s.reviewTasks(w, r)
	if len(tasks) == 0 {
		return
	}
	ctx := r.Context()
	events, more, err := s.store.TurnToolEvents(ctx, tasks[0], false)
	if err != nil {
		writeError(w, 500, "cannot read turn events")
		return
	}
	jobs, err := s.store.TurnCommandJobs(ctx, tasks[0])
	if err != nil {
		writeError(w, 500, "cannot read command status")
		return
	}
	impact, err := s.store.TurnRestoreImpact(ctx, tasks[0])
	if err != nil {
		writeError(w, 500, "cannot read restore events")
		return
	}
	evidence := engine.BuildTurnEvidence(tasks, events, jobs, more)
	evidence.ApplyRestoreImpact(impact)
	writeJSON(w, 200, evidence)
}
