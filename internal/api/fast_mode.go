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

func parseFastModeField(fields map[string]json.RawMessage) (*bool, error) {
	raw, ok := fields["fast_mode"]
	if !ok {
		return nil, nil
	}
	switch string(raw) {
	case "true":
		return new(true), nil
	case "false":
		return new(false), nil
	default:
		return nil, errors.New("fast_mode must be a boolean")
	}
}

func (s *Server) applyEmployeeFastMode(emp *core.Employee, primaryChanged bool, fast *bool) error {
	if fast != nil {
		emp.FastMode = *fast
	}
	if !emp.FastMode || (!primaryChanged && fast == nil) {
		return nil
	}
	cap := piruntime.NewFastModeResolver(s.agentDir()).Capability(emp.ProviderID, emp.ModelID)
	if cap.Supported {
		return nil
	}
	// Switching a Bot to a non-GPT or non-Responses model without explicitly
	// requesting fast_mode clears the old flag instead of blocking the model edit.
	if fast == nil {
		emp.FastMode = false
		return nil
	}
	if !cap.IsGPT {
		return fmt.Errorf("GPT Fast mode is only available for GPT models; %q is not a GPT model", emp.ModelID)
	}
	return fmt.Errorf("GPT Fast mode requires OpenAI Responses or Codex subscription protocol; model %q uses %q", emp.ModelID, cap.API)
}
