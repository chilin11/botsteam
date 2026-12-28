package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"botsteam/internal/modelcatalog"
	"botsteam/internal/piruntime"
)

func (s *Server) handleGetModels(w http.ResponseWriter, r *http.Request) {
	models, err := piruntime.ListModels(s.agentDir())
	if err != nil {
		models = []piruntime.ModelInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": append(models, s.antigravityModels()...)})
}

func (s *Server) handleSaveProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID         string                `json:"id"`
		API        string                `json:"api"`
		BaseURL    string                `json:"baseUrl"`
		APIKey     string                `json:"apiKey"`
		Models     []piruntime.ModelSpec `json:"models"`
		AuthHeader *bool                 `json:"authHeader"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		writeError(w, http.StatusBadRequest, "provider id required")
		return
	}
	if err := piruntime.ValidateModelSpecs(req.Models); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	dir := s.agentDir()
	mf, err := piruntime.ReadModelsFile(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	id := strings.TrimSpace(req.ID)
	existing, found := mf.Providers[id]
	if found && existing.APIKey != "" && req.APIKey == "" && ((req.API != "" && req.API != existing.API) || (req.BaseURL != "" && strings.TrimRight(req.BaseURL, "/") != strings.TrimRight(existing.BaseURL, "/"))) {
		writeError(w, 400, "endpoint or protocol changed; re-enter the API key before saving")
		return
	}
	if strings.Contains(req.APIKey, "•") {
		writeError(w, 400, "masked API keys cannot be saved")
		return
	}
	if !found {
		apiType := req.API
		if apiType == "" {
			apiType = "openai-completions"
		}
		existing = piruntime.ProviderConfig{
			API: apiType, BaseURL: req.BaseURL, APIKey: req.APIKey, Models: req.Models, AuthHeader: req.AuthHeader,
		}
	} else {
		if req.API != "" {
			existing.API = req.API
		}
		if req.BaseURL != "" {
			existing.BaseURL = req.BaseURL
		}
		if req.APIKey != "" {
			existing.APIKey = req.APIKey
		}
		if req.AuthHeader != nil {
			existing.AuthHeader = req.AuthHeader
		}
		if req.Models != nil {
			existing.Models = req.Models
		}
	}
	mf.Providers[id] = existing
	if err := piruntime.WriteModelsFile(dir, mf); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func (s *Server) handleDeleteProvider(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id required")
		return
	}
	dir := s.agentDir()
	mf, err := piruntime.ReadModelsFile(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	delete(mf.Providers, id)
	if err := piruntime.WriteModelsFile(dir, mf); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

type providerConnection struct {
	ID         string `json:"id"`
	API        string `json:"api"`
	BaseURL    string `json:"baseUrl"`
	APIKey     string `json:"apiKey"`
	AuthHeader *bool  `json:"authHeader"`
}

func (s *Server) resolveConnection(w http.ResponseWriter, req *providerConnection) bool {
	if req.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "baseUrl required")
		return false
	}
	// Never send a masked key. A blank editor field reuses the saved key only
	// for the same endpoint; changing hosts must not leak stored credentials.
	if req.API == "" {
		req.API = "openai-completions"
	}
	if strings.Contains(req.APIKey, "•") {
		writeError(w, 400, "masked API keys cannot be sent")
		return false
	}
	if req.ID != "" {
		mf, err := piruntime.ReadModelsFile(s.agentDir())
		if err != nil {
			writeError(w, 500, "read provider configuration failed")
			return false
		}
		if saved, ok := mf.Providers[req.ID]; ok && strings.TrimRight(saved.BaseURL, "/") == strings.TrimRight(req.BaseURL, "/") && saved.API == req.API {
			if req.APIKey == "" {
				req.APIKey = saved.APIKey
			}
			if req.AuthHeader == nil {
				req.AuthHeader = saved.AuthHeader
			}
		}
	}
	return true
}

func (s *Server) handleTestInference(w http.ResponseWriter, r *http.Request) {
	var req struct {
		providerConnection
		Model     string `json:"model"`
		Confirmed bool   `json:"confirmed"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || !req.Confirmed || req.API == "" || req.ID == "" {
		writeError(w, 400, "explicit confirmation and provider required")
		return
	}
	if !s.resolveConnection(w, &req.providerConnection) {
		return
	}
	result := piruntime.CheckInference(r.Context(), req.API, req.BaseURL, req.APIKey, req.Model, req.AuthHeader != nil && *req.AuthHeader)
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleTestProvider(w http.ResponseWriter, r *http.Request) {
	var req providerConnection
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "baseUrl required")
		return
	}
	if !s.resolveConnection(w, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	models, err := piruntime.ProbeModelsWithAuth(ctx, req.API, req.BaseURL, req.APIKey, req.AuthHeader != nil && *req.AuthHeader)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Model discovery failed: %v", err))
		return
	}
	// Model lists rarely say whether a model reasons; use published catalog
	// metadata only to turn it off. The editor keeps any saved value.
	view := modelcatalog.Default().View()
	for i := range models {
		if models[i].Reasoning && view.NoReasoning(req.ID, req.BaseURL, models[i].ID) {
			models[i].Reasoning = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"models": models,
	})
}
