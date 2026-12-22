package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

type employeeResponse struct {
	core.Employee
	Enabled                   bool                     `json:"enabled"`
	FastModeSupported         bool                     `json:"fast_mode_supported"`
	FallbackFastModeSupported bool                     `json:"fallback_fast_mode_supported"`
	Capabilities              core.RuntimeCapabilities `json:"capabilities"`
	PresetCopy                *store.PresetCopy        `json:"preset_copy,omitempty"`
}

func (s *Server) handleListEmployees(w http.ResponseWriter, r *http.Request) {
	employees, err := s.store.ListEmployees(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resolver := piruntime.NewFastModeResolver(s.agentDir())
	list := make([]employeeResponse, 0, len(employees))
	for _, emp := range employees {
		list = append(list, s.employeeView(emp, resolver))
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleUpsertEmployee(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var req core.Employee
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &req) != nil || json.Unmarshal(raw, &fields) != nil || fields == nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := core.ValidateToolCapabilities(req.ToolCapabilities); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if v, present := fields["dispatch_focus"]; present && (string(v) == "null" || !utf8.Valid(v)) {
		writeError(w, http.StatusBadRequest, store.ErrInvalidDispatchFocus.Error())
		return
	}
	if string(fields["thinking_level"]) == "null" {
		writeError(w, http.StatusBadRequest, "thinking_level must be a string")
		return
	}
	fallback, err := parseFallbackFields(fields)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fast, err := parseFastModeField(fields)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	status := http.StatusOK
	if id == "" { // collection POST permits a client-provided ID (upsert)
		status = http.StatusCreated
		id = req.ID
		if id == "" {
			id = core.NewID("bot")
		}
	}
	s.employeeMu.Lock()
	defer s.employeeMu.Unlock()
	existing, err := s.store.GetEmployee(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load role configuration")
		return
	}
	primaryChanged := existing == nil
	if existing != nil {
		oldProvider, oldModel := existing.ProviderID, existing.ModelID
		if req.Name != "" {
			existing.Name = req.Name
		}
		if req.Role != "" {
			existing.Role = req.Role
		}
		if req.Avatar != "" {
			existing.Avatar = req.Avatar
		}
		if req.TaskLevel != "" {
			existing.TaskLevel = req.TaskLevel
		}
		if _, present := fields["provider_id"]; present {
			existing.ProviderID = req.ProviderID
		}
		if _, present := fields["model_id"]; present {
			existing.ModelID = req.ModelID
		}
		primaryChanged = oldProvider != existing.ProviderID || oldModel != existing.ModelID
		if _, present := fields["thinking_level"]; present {
			existing.ThinkingLevel = req.ThinkingLevel
		}
		if _, present := fields["instructions"]; present {
			existing.Instructions = req.Instructions
		}
		if _, present := fields["dispatch_focus"]; present {
			existing.DispatchFocus = req.DispatchFocus
		}
		if _, present := fields["tool_capabilities"]; present {
			existing.ToolCapabilities = req.ToolCapabilities
		}
		if _, present := fields["auto_compact"]; present {
			existing.AutoCompact = req.AutoCompact
		}
		if req.CompactThreshold > 0 {
			existing.CompactThreshold = req.CompactThreshold
		}
		req = *existing
	} else if status == http.StatusCreated {
		if req.Name == "" {
			req.Name = "新工程师"
		}
		if req.Role == "" {
			req.Role = "backend"
		}
	}
	req.ID = id
	if value, present := fields["enabled"]; present {
		switch string(value) {
		case "true":
			if !req.HasConfiguredModel() {
				writeError(w, http.StatusBadRequest, "configure a provider and model before enabling this Bot")
				return
			}
			req.Disabled = false
		case "false":
			req.Disabled = true
		default:
			writeError(w, http.StatusBadRequest, "enabled must be a boolean")
			return
		}
	}
	if existing == nil {
		// Apply new fallback settings against an empty profile, not the raw request.
		req.FallbackProviderID, req.FallbackModelID = "", ""
	}
	if err := s.applyEmployeeModelSettings(&req, fields, fast, fallback, primaryChanged); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpsertEmployee(r.Context(), &req); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrInvalidDispatchFocus) || errors.Is(err, store.ErrInvalidFallbackModel) {
			status = http.StatusBadRequest
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, status, s.employeeView(req, piruntime.NewFastModeResolver(s.agentDir())))
}
func (s *Server) handleDeleteEmployee(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "employee ID required")
		return
	}
	s.employeeMu.Lock()
	defer s.employeeMu.Unlock()
	if err := s.store.DeleteEmployee(r.Context(), id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
