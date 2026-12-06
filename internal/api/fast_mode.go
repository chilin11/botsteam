package api

import (
	"encoding/json"
	"errors"
	"fmt"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func (s *Server) employeeView(emp core.Employee, resolver piruntime.FastModeResolver) employeeResponse {
	supported := resolver.Capability(emp.ProviderID, emp.ModelID).Supported
	if !supported {
		emp.FastMode = false
	}
	fallbackSupported := resolver.Capability(emp.FallbackProviderID, emp.FallbackModelID).Supported
	if !fallbackSupported {
		emp.FallbackFastMode = false // inert unless the fallback is a GPT Responses model
	}
	return employeeResponse{
		Employee:                  emp,
		Enabled:                   emp.IsEnabled(),
		FastModeSupported:         supported,
		FallbackFastModeSupported: fallbackSupported,
		Capabilities:              core.RuntimeCapabilitiesForProvider(emp.ProviderID),
		PresetCopy:                store.EmployeePresetCopy(emp),
	}
}

func parseFastModeField(fields map[string]json.RawMessage) (value bool, present bool, err error) {
	raw, ok := fields["fast_mode"]
	if !ok {
		return false, false, nil
	}
	switch string(raw) {
	case "true":
		return true, true, nil
	case "false":
		return false, true, nil
	default:
		return false, true, errors.New("fast_mode must be a boolean")
	}
}

func (s *Server) applyEmployeeFastMode(emp *core.Employee, fields map[string]json.RawMessage, fastPresent, fastValue bool) error {
	if fastPresent {
		emp.FastMode = fastValue
	}
	if !emp.FastMode {
		return nil
	}
	cap := piruntime.NewFastModeResolver(s.agentDir()).Capability(emp.ProviderID, emp.ModelID)
	if cap.Supported {
		return nil
	}
	// Switching a Bot to a non-GPT or non-Responses model without explicitly
	// requesting fast_mode clears the old flag instead of blocking the model edit.
	if !fastPresent {
		if _, p := fields["provider_id"]; p || fields["model_id"] != nil {
			emp.FastMode = false
		}
		return nil
	}
	if !cap.IsGPT {
		return fmt.Errorf("GPT Fast mode is only available for GPT models; %q is not a GPT model", emp.ModelID)
	}
	return fmt.Errorf("GPT Fast mode requires OpenAI Responses or Codex subscription protocol; model %q uses %q", emp.ModelID, cap.API)
}
