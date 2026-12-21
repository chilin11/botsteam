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
	thinking               *string
	provider, modelID      string
}

// parseFallbackFields validates field shapes before any profile is loaded.
func parseFallbackFields(fields map[string]json.RawMessage) (fallbackFields, error) {
	var out fallbackFields
	if _, legacy := fields["fallback_employee_id"]; legacy {
		return out, errLegacyFallbackBot
	}
	if value, ok := fields["fallback_thinking_level"]; ok {
		if json.Unmarshal(value, &out.thinking) != nil || out.thinking == nil {
			return out, errors.New("fallback_thinking_level must be a string")
		}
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

func (s *Server) applyEmployeeModelSettings(emp *core.Employee, fields map[string]json.RawMessage, fast *bool, fallback fallbackFields, primaryChanged bool) error {
	_, explicit := fields["thinking_level"]
	fallbackChanged := fallback.model && (emp.FallbackProviderID != fallback.provider || emp.FallbackModelID != fallback.modelID)
	var models []piruntime.ModelInfo
	if explicit || primaryChanged || fallbackChanged || fallback.thinking != nil {
		models, _ = piruntime.ListModels(s.agentDir())
	}
	if explicit || primaryChanged {
		if m, ok := piruntime.ThinkingModel(models, emp.ProviderID, emp.ModelID); ok {
			if explicit && emp.ThinkingLevel != "" && !m.SupportsThinking(emp.ThinkingLevel) {
				return fmt.Errorf("thinking_level %q is not supported by %q", emp.ThinkingLevel, emp.ModelID)
			}
			emp.ThinkingLevel = m.ResolveThinking(emp.ThinkingLevel)
		}
	}
	if err := s.applyEmployeeFastMode(emp, primaryChanged, fast); err != nil {
		return err
	}
	return s.applyEmployeeFallback(emp, fallback, primaryChanged, fallbackChanged, models)
}

func (s *Server) applyEmployeeFallback(emp *core.Employee, in fallbackFields, primaryChanged, changed bool, models []piruntime.ModelInfo) error {
	if in.model {
		emp.FallbackProviderID, emp.FallbackModelID = in.provider, in.modelID
	}
	if primaryChanged && !changed && emp.FallbackProviderID == emp.ProviderID && emp.FallbackModelID == emp.ModelID {
		emp.FallbackProviderID, emp.FallbackModelID = "", ""
	}
	if changed {
		emp.FallbackThinkingLevel = ""
	}
	if in.thinking != nil {
		emp.FallbackThinkingLevel = *in.thinking
	}
	if in.fast {
		emp.FallbackFastMode = in.fastValue
	}
	if emp.FallbackProviderID == "" && emp.FallbackModelID == "" {
		if in.thinking != nil && *in.thinking != "" {
			return errors.New("choose a fallback model before setting fallback_thinking_level")
		}
		if in.fast && in.fastValue {
			return errors.New("choose a fallback model before enabling its GPT Fast mode")
		}
		emp.FallbackThinkingLevel, emp.FallbackFastMode = "", false
		return nil
	}
	if emp.FallbackProviderID == "" || emp.FallbackModelID == "" {
		return errors.New("set fallback_provider_id and fallback_model_id together (both empty turns the fallback model off)")
	}
	if emp.FallbackProviderID == emp.ProviderID && emp.FallbackModelID == emp.ModelID {
		return errors.New("the fallback model must differ from this Bot's primary model")
	}
	if emp.IsCoordinator() && core.IsACPProvider(emp.FallbackProviderID) {
		return errors.New("choose Antigravity as the coordinator's default model, not its fallback")
	}
	m, known := piruntime.ThinkingModel(models, emp.FallbackProviderID, emp.FallbackModelID)
	if changed && (!known || core.IsACPProvider(emp.FallbackProviderID) && !s.hasAntigravityModel(emp.FallbackProviderID, emp.FallbackModelID)) {
		return fmt.Errorf("fallback model %q of provider %q is not in the model catalog", emp.FallbackModelID, emp.FallbackProviderID)
	}
	if in.thinking != nil && *in.thinking != "" && known && !m.SupportsThinking(*in.thinking) {
		return fmt.Errorf("fallback_thinking_level %q is not supported by %q", *in.thinking, emp.FallbackModelID)
	}
	if !emp.FallbackFastMode || (!changed && !in.fast) {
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

func (s *Server) hasAntigravityModel(provider, model string) bool {
	for _, m := range s.antigravityModels() {
		if m.Provider == provider && m.ID == model {
			return true
		}
	}
	return false
}
