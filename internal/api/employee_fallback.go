package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

// errLegacyFallbackBot rejects the retired "fallback Bot" setting explicitly.
var errLegacyFallbackBot = errors.New("fallback_employee_id is no longer supported: fallback is now a model of the same Bot; set fallback_provider_id and fallback_model_id instead")

type fallbackFields struct {
	model, fast, fastValue bool
	provider, modelID      string
}

// parseFallbackFields validates field shapes before any profile is loaded.
func parseFallbackFields(fields map[string]json.RawMessage) (fallbackFields, error) {
	var out fallbackFields
	if _, legacy := fields["fallback_employee_id"]; legacy {
		return out, errLegacyFallbackBot
	}
	provider, hasProvider := fields["fallback_provider_id"]
	model, hasModel := fields["fallback_model_id"]
	if hasProvider != hasModel {
		return out, errors.New("set fallback_provider_id and fallback_model_id together (both empty turns the fallback model off)")
	}
	if hasProvider {
		if json.Unmarshal(provider, &out.provider) != nil || json.Unmarshal(model, &out.modelID) != nil || string(provider) == "null" || string(model) == "null" {
			return out, errors.New("fallback_provider_id and fallback_model_id must be strings")
		}
		out.model = true
		out.provider, out.modelID = strings.TrimSpace(out.provider), strings.TrimSpace(out.modelID)
	}
	if raw, ok := fields["fallback_fast_mode"]; ok {
		switch string(raw) {
		case "true", "false":
			out.fast, out.fastValue = true, string(raw) == "true"
		default:
			return out, errors.New("fallback_fast_mode must be a boolean")
		}
	}
	return out, nil
}

// applyEmployeeModelSettings applies the primary model's Fast switch, then
// this Bot's fallback model, once the merged primary model is final.
func (s *Server) applyEmployeeModelSettings(emp *core.Employee, fields map[string]json.RawMessage, fastPresent, fastValue bool, fallback fallbackFields, created bool) error {
	if err := s.applyEmployeeFastMode(emp, fields, fastPresent, fastValue); err != nil {
		return err
	}
	_, provider := fields["provider_id"]
	_, model := fields["model_id"]
	return s.applyEmployeeFallback(emp, fallback, provider || model || created)
}

// applyEmployeeFallback merges and validates the fallback model of this same
// Bot after the primary model is final.
func (s *Server) applyEmployeeFallback(emp *core.Employee, in fallbackFields, primaryChanged bool) error {
	if in.model {
		emp.FallbackProviderID, emp.FallbackModelID = in.provider, in.modelID
	}
	if in.fast {
		emp.FallbackFastMode = in.fastValue
	}
	if emp.FallbackProviderID == "" && emp.FallbackModelID == "" {
		if in.fast && in.fastValue {
			return errors.New("choose a fallback model before enabling its GPT Fast mode")
		}
		emp.FallbackFastMode = false
		return nil
	}
	if emp.FallbackProviderID == "" || emp.FallbackModelID == "" {
		return errors.New("set fallback_provider_id and fallback_model_id together (both empty turns the fallback model off)")
	}
	if emp.FallbackProviderID == emp.ProviderID && emp.FallbackModelID == emp.ModelID {
		if !in.model && primaryChanged { // the new primary is the old fallback: nothing left to fall back to
			emp.FallbackProviderID, emp.FallbackModelID, emp.FallbackFastMode = "", "", false
			return nil
		}
		return errors.New("the fallback model must differ from this Bot's primary model")
	}
	if emp.IsCoordinator() && core.IsACPProvider(emp.FallbackProviderID) {
		return errors.New("choose Antigravity as the coordinator's default model, not its fallback")
	}
	if in.model && !s.catalogHasModel(emp.FallbackProviderID, emp.FallbackModelID) {
		return fmt.Errorf("fallback model %q of provider %q is not in the model catalog", emp.FallbackModelID, emp.FallbackProviderID)
	}
	if !emp.FallbackFastMode {
		return nil
	}
	cap := piruntime.NewFastModeResolver(s.agentDir()).Capability(emp.FallbackProviderID, emp.FallbackModelID)
	switch {
	case cap.Supported:
		return nil
	case !in.fast: // a fallback model change quietly clears an inapplicable switch
		emp.FallbackFastMode = false
		return nil
	case !cap.IsGPT:
		return fmt.Errorf("GPT Fast mode is only available for GPT models; fallback %q is not a GPT model", emp.FallbackModelID)
	}
	return fmt.Errorf("GPT Fast mode requires OpenAI Responses or Codex subscription protocol; fallback model %q uses %q", emp.FallbackModelID, cap.API)
}

// catalogHasModel is the /api/models catalog: Pi models plus Antigravity's.
func (s *Server) catalogHasModel(provider, model string) bool {
	models, _ := piruntime.ListModels(s.agentDir())
	for _, m := range append(models, s.antigravityModels()...) {
		if m.Provider == provider && m.ID == model {
			return true
		}
	}
	return false
}
