package api

import (
	"botsteam/internal/modelcatalog"
	"net/http"
)

func (s *Server) handleModelMetadata(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs        []string `json:"ids"`
		ProviderID string   `json:"providerId"`
		BaseURL    string   `json:"baseUrl"`
	}
	if decode(r, &req) != nil || len(req.IDs) > 10000 || len(req.ProviderID) > 256 || len(req.BaseURL) > 4096 {
		writeError(w, 400, "bounded exact model IDs and provider context required")
		return
	}
	defaults := map[string]modelcatalog.Defaults{}
	for _, id := range req.IDs {
		if id == "" || len(id) > 1024 {
			writeError(w, 400, "invalid model ID")
			return
		}
		d := modelcatalog.Default().Lookup(req.ProviderID, req.BaseURL, id)
		if d.ContextWindow > 0 || d.MaxTokens > 0 {
			defaults[id] = d
		}
	}
	writeJSON(w, 200, map[string]any{"defaults": defaults, "catalog": modelcatalog.Default().Status()})
}
func (s *Server) handleModelCatalogStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, modelcatalog.Default().Status())
}
func (s *Server) handleModelCatalogRefresh(w http.ResponseWriter, r *http.Request) {
	status, err := modelcatalog.Default().Refresh(r.Context())
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, status)
}
