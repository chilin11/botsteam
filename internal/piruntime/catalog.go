package piruntime

import (
	"encoding/json"
)

type CapacityDefaults struct {
	ContextWindow int      `json:"contextWindow,omitempty"`
	MaxTokens     int      `json:"maxTokens,omitempty"`
	Input         []string `json:"input,omitempty"`
	Source        string   `json:"source,omitempty"`
}

func (m ModelSpec) CapacityDefaults() CapacityDefaults {
	var app struct {
		Capacity CapacityDefaults `json:"capacityDefaults"`
	}
	_ = json.Unmarshal(m.raw["botsteam"], &app)
	return app.Capacity
}
func (m ModelSpec) EffectiveCapacity() (int, int) {
	d := m.CapacityDefaults()
	context, output := m.ContextWindow, m.MaxTokens
	if context == 0 {
		context = d.ContextWindow
	}
	if output == 0 {
		output = d.MaxTokens
	}
	return context, output
}

// EffectiveInput is the explicit Pi "input" when present (respected as-is,
// including text-only), else the published catalog modalities. Pi treats a
// model without "input" as text-only and drops every image, including file
// reads and Browser/Computer Use screenshots. nil leaves the model unchanged.
func (m ModelSpec) EffectiveInput() json.RawMessage {
	if raw, ok := m.raw["input"]; ok {
		return raw
	}
	if input := m.CapacityDefaults().Input; len(input) > 0 {
		raw, _ := json.Marshal(input)
		return raw
	}
	return nil
}

// Extensions use native notify events: direct stdout writes are redirected by Pi RPC.
func inspectionPayload(event EventRecord, wanted string) json.RawMessage {
	if event.Type != "extension_ui_request" {
		return nil
	}
	var notification struct {
		Method  string `json:"method"`
		Message string `json:"message"`
	}
	if json.Unmarshal(event.Raw, &notification) != nil || notification.Method != "notify" {
		return nil
	}
	var result struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal([]byte(notification.Message), &result) != nil || result.Type != wanted {
		return nil
	}
	return result.Data
}
