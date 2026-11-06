package api

import (
	"context"
	"net/http"
	"sort"
	"time"

	"botsteam/internal/imagegen"
	"botsteam/internal/piruntime"
)

type imageSettingsResponse struct {
	imagegen.Config
	Capabilities imagegen.Capabilities `json:"capabilities"`
}

func imageSettings(config imagegen.Config) imageSettingsResponse {
	return imageSettingsResponse{config, imagegen.ModelCapabilities(config.Protocol, config.ModelID)}
}

// A catalog read uses only the saved provider. The browser cannot override its
// endpoint/authentication, and neither discovery nor selection enables chat models.
func (s *Server) handleImageModels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProviderID string `json:"provider_id"`
		Protocol   string `json:"protocol"`
	}
	if decode(r, &req) != nil {
		writeError(w, 400, "select a saved image provider and protocol")
		return
	}
	config := imagegen.Config{ProviderID: req.ProviderID, ModelID: "catalog", Protocol: req.Protocol}
	if err := config.Validate(); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	provider, err := s.imageProvider(config)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	apiType := "openai-responses"
	if req.Protocol == imagegen.Gemini {
		apiType = "google-generative-ai"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	models, err := piruntime.ProbeModelsWithAuth(ctx, apiType, provider.BaseURL, provider.Key, provider.Bearer)
	if err != nil {
		writeError(w, 502, "could not load image model catalog; check the saved provider and image API protocol (existing configuration is unchanged)")
		return
	}
	type entry struct {
		ID             string                `json:"id"`
		Name           string                `json:"name"`
		ImageCandidate bool                  `json:"image_candidate"`
		Capabilities   imagegen.Capabilities `json:"capabilities"`
	}
	entries := make([]entry, 0, len(models))
	for _, model := range models {
		// Image settings have a tighter ID bound than the generic chat catalog.
		if (imagegen.Config{ProviderID: req.ProviderID, ModelID: model.ID, Protocol: req.Protocol}).Validate() != nil {
			continue
		}
		entries = append(entries, entry{model.ID, model.Name, imagegen.ImageCandidate(model.ID), imagegen.ModelCapabilities(req.Protocol, model.ID)})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].ImageCandidate != entries[j].ImageCandidate {
			return entries[i].ImageCandidate
		}
		return entries[i].ID < entries[j].ID
	})
	writeJSON(w, 200, map[string]any{"models": entries})
}
