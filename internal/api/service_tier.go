package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
)

func serviceTierField(raw json.RawMessage) error {
	var value string
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &value) != nil || value == "" {
		return errors.New("service_tier must be an explicit auto, default or fast string")
	}
	_, err := piruntime.NormalizeServiceTier(value)
	return err
}

func (s *Server) validateEmployeeServiceTier(ctx context.Context, emp *core.Employee) error {
	pref, err := piruntime.NormalizeServiceTier(emp.ServiceTier)
	if err != nil {
		return err
	}
	emp.ServiceTier = pref
	if pref == "auto" {
		return nil
	}
	resolved, err := s.engine.ResolveEmployeeModel(ctx, nil, emp)
	if err != nil {
		return err
	}
	_, err = piruntime.ResolveServiceTier(s.agentDir(), resolved.ProviderID, resolved.ModelID, pref)
	return err
}

func (s *Server) validateEmployeeServiceTierUpdate(ctx context.Context, emp *core.Employee, routingChanged bool) error {
	if routingChanged {
		return s.validateEmployeeServiceTier(ctx, emp)
	}
	// Omitting a field is not a request to reset it, even if its capability was
	// removed since the last edit. The next Run still validates its own snapshot.
	var err error
	emp.ServiceTier, err = piruntime.NormalizeServiceTier(emp.ServiceTier)
	return err
}

func (s *Server) handleServiceTierCapability(w http.ResponseWriter, r *http.Request) {
	snapshot, _ := piruntime.ResolveServiceTier(s.agentDir(), r.URL.Query().Get("provider_id"), r.URL.Query().Get("model_id"), "auto")
	writeJSON(w, 200, snapshot.Capability)
}

// Only called after the existing runtime Broker authenticates the private Run token.
// No run/task identifiers, arbitrary event types, headers or provider text accepted.
func (s *Server) serveServiceTier(w http.ResponseWriter, r *http.Request, run permissions.Run) {
	r.Body = http.MaxBytesReader(w, r.Body, 512)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	var observation piruntime.ServiceTierObservation
	if d.Decode(&observation) != nil || d.Decode(new(any)) != io.EOF || observation.Validate() != nil {
		writeError(w, 400, "invalid bounded service-tier observation")
		return
	}
	if err := s.engine.RecordServiceTierObservation(r.Context(), run.TaskID, run.RunID, observation); err != nil {
		writeError(w, 409, "service-tier observation rejected for this Run")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
