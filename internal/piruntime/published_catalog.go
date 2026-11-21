package piruntime

import (
	"botsteam/internal/modelcatalog"
	"encoding/json"
)

// ApplyCatalogDefaults updates only the in-memory automatic binding. It never
// enables models or changes explicit top-level capacity/capability overrides.
// The caller owns this parsed file; persistence is always an explicit action.
func ApplyCatalogDefaults(file *ModelsFile) {
	catalog := modelcatalog.Default().View()
	for id, provider := range file.Providers {
		for i := range provider.Models {
			model := &provider.Models[i]
			app := map[string]json.RawMessage{}
			_ = json.Unmarshal(model.raw["botsteam"], &app)
			if app == nil {
				app = map[string]json.RawMessage{}
			}
			delete(app, "capacityDefaults")
			d := catalog.Lookup(id, provider.BaseURL, model.ID)
			if d.ContextWindow > 0 || d.MaxTokens > 0 || len(d.Input) > 0 {
				app["capacityDefaults"], _ = json.Marshal(d)
			}
			model.raw = copyObject(model.raw)
			if len(app) > 0 {
				model.raw["botsteam"], _ = json.Marshal(app)
			} else {
				delete(model.raw, "botsteam")
			}
		}
		file.Providers[id] = provider
	}
}
