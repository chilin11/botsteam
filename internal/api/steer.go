package api

import (
	"net/http"

	"botsteam/internal/engine"
)

func (s *Server) handleSteerTask(w http.ResponseWriter, r *http.Request) {
	var req engine.SteerRequest
	fields := map[string]any{"message": &req.Message, "expected_run_id": &req.ExpectedRunID, "attachment_ids": &req.AttachmentIDs, "target_task_id": &req.TargetTaskID, "target_run_id": &req.TargetRunID}
	if !decodeNotificationObject(w, r, fields) || (fields["target_task_id"] == nil || fields["target_run_id"] == nil) && req.TargetTaskID == "" {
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
