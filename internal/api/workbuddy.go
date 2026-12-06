package api

import (
	"errors"
	"net/http"

	"botsteam/internal/piruntime"
	"botsteam/internal/workbuddy"
)

func (s *Server) appendWorkBuddyProviders(views []providerView, mf piruntime.ModelsFile, enabled map[string][]piruntime.ModelSpec) []providerView {
	for _, id := range piruntime.WorkBuddyProviders {
		if _, custom := mf.Providers[id]; custom {
			continue
		}
		v, err := workbuddy.State(piruntime.WorkBuddyDir(s.agentDir()), piruntime.WorkBuddyRegion(id))
		if err != nil || len(v.Accounts) == 0 {
			continue
		}
		views = append(views, providerView{ID: id, Kind: "workbuddy", Models: append([]piruntime.ModelSpec{}, enabled[id]...)})
	}
	return views
}

func (s *Server) workBuddySettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	region := r.PathValue("region")
	id := "workbuddy-cn"
	if region == "global" {
		id = "workbuddy-ai"
	} else if region != "cn" {
		writeError(w, 404, "unknown WorkBuddy region")
		return
	}
	agent := s.agentDir()
	dir := piruntime.WorkBuddyDir(agent)
	mf, err := piruntime.ReadModelsFile(agent)
	if err != nil {
		writeError(w, 500, "could not read provider settings")
		return
	}
	if _, custom := mf.Providers[id]; custom {
		writeError(w, 409, "a custom provider already uses this WorkBuddy provider ID")
		return
	}
	if r.Method == http.MethodGet {
		v, err := workbuddy.State(dir, region)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		catalog, err := workbuddy.Models(dir, region)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		enabled, err := piruntime.SubscriptionModels(agent)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, struct {
			workbuddy.View
			Catalog []workbuddy.Model     `json:"catalog"`
			Models  []piruntime.ModelSpec `json:"models"`
		}{v, append([]workbuddy.Model{}, catalog...), append([]piruntime.ModelSpec{}, enabled[id]...)})
		return
	}
	ctx := r.Context()
	var result any = map[string]bool{"ok": true}
	switch r.PathValue("action") {
	case "login":
		var link string
		link, err = workbuddy.Start(ctx, dir, region)
		result = map[string]string{"url": link}
	case "poll":
		var done bool
		done, err = workbuddy.Poll(ctx, dir, region)
		result = map[string]bool{"done": done}
	case "cancel":
		workbuddy.Cancel(dir, region)
	case "select", "remove":
		var req struct {
			ID string `json:"id"`
		}
		if decode(r, &req) != nil || req.ID == "" {
			writeError(w, 400, "account id required")
			return
		}
		if r.PathValue("action") == "select" {
			err = workbuddy.Select(dir, region, req.ID)
		} else {
			err = workbuddy.Remove(dir, region, req.ID)
		}
	case "rotation":
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if decode(r, &req) != nil || req.Enabled == nil {
			writeError(w, 400, "enabled is required")
			return
		}
		err = workbuddy.Rotation(dir, region, *req.Enabled)
	case "catalog":
		var models []workbuddy.Model
		var req struct {
			IncludePaid bool `json:"includePaid"`
		}
		if decode(r, &req) != nil {
			writeError(w, 400, "invalid catalog scope")
			return
		}
		models, err = workbuddy.Catalog(ctx, dir, region, req.IncludePaid)
		result = map[string]any{"models": models}
	case "models":
		var req struct {
			Models *[]piruntime.ModelSpec `json:"models"`
		}
		if decode(r, &req) != nil || req.Models == nil {
			writeError(w, 400, "model list required")
			return
		}
		var catalog []workbuddy.Model
		catalog, err = workbuddy.Models(dir, region)
		if err != nil {
			break
		}
		previous, readErr := piruntime.SubscriptionModels(agent)
		if readErr != nil {
			err = readErr
			break
		}
		known := make(map[string]piruntime.ModelSpec)
		for _, m := range previous[id] {
			known[m.ID] = m
		}
		byID := make(map[string]workbuddy.Model, len(catalog))
		for _, m := range catalog {
			byID[m.ID] = m
		}
		models := make([]piruntime.ModelSpec, 0, len(*req.Models))
		for _, row := range *req.Models {
			m, ok := byID[row.ID]
			if !ok {
				// Keep a previously enabled model when switching to an account that
				// doesn't offer it. Run admission still requires a matching account.
				if saved, exists := known[row.ID]; exists {
					models = append(models, saved)
					continue
				}
				err = errors.New("model not in current WorkBuddy catalog; refresh the catalog")
				break
			}
			models = append(models, piruntime.WorkBuddySpec(m))
		}
		if err == nil {
			err = piruntime.SaveSubscriptionModels(agent, id, models)
		}
	default:
		writeError(w, 404, "unknown WorkBuddy action")
		return
	}
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, result)
}
