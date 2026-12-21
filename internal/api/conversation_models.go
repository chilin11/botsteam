package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func (s *Server) handleConversationModel(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ProjectID  string          `json:"project_id"`
		EmployeeID string          `json:"employee_id"`
		Revision   int             `json:"revision"`
		Selection  json.RawMessage `json:"selection"`
	}
	if decode(r, &input) != nil || input.ProjectID == "" || input.EmployeeID == "" {
		writeError(w, http.StatusBadRequest, "project_id, employee_id and model settings required")
		return
	}
	var selection *core.ModelSelection
	if len(input.Selection) == 0 || json.Unmarshal(input.Selection, &selection) != nil {
		writeError(w, http.StatusBadRequest, "explicit model selection or null required")
		return
	}
	conversation, err := s.store.GetConversation(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load conversation")
		return
	}
	if conversation == nil || conversation.ProjectID != input.ProjectID {
		writeError(w, http.StatusNotFound, store.ErrConversationNotFound.Error())
		return
	}
	if selection != nil && core.IsACPProvider(selection.ProviderID) {
		writeError(w, http.StatusBadRequest, "Antigravity is chosen on the Bot itself (Settings → Bots), not per conversation")
		return
	}
	if selection != nil {
		models, err := piruntime.ListModels(s.agentDir())
		if err != nil {
			writeError(w, http.StatusBadRequest, "could not load enabled models")
			return
		}
		if selection.FastMode != nil && *selection.FastMode && !piruntime.NewFastModeResolver(s.agentDir()).Capability(selection.ProviderID, selection.ModelID).Supported {
			writeError(w, http.StatusBadRequest, "Fast mode is not supported for this model")
			return
		}
		model, found := piruntime.ThinkingModel(models, selection.ProviderID, selection.ModelID)
		if !found || !model.SupportsThinking(selection.ThinkingLevel) {
			writeError(w, http.StatusBadRequest, "choose an enabled model and a supported reasoning level")
			return
		}
	}
	updated, err := s.store.UpdateConversationModel(r.Context(), conversation.ID, input.ProjectID, input.EmployeeID, input.Revision, selection)
	switch {
	case errors.Is(err, store.ErrConversationNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrConversationModelRevision), errors.Is(err, store.ErrConversationModelReadOnly):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSON(w, http.StatusOK, updated)
	}
}
