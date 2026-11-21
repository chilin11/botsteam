package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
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

// ReadNativeCatalog reads the standalone binary's built-in registry without user
// credentials, provider requests, a prompt, or auto-enabling any model.
func ReadNativeCatalog(ctx context.Context, piPath, extension string) ([]ModelInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "botsteam-model-catalog-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	c, err := NewClient(Config{PiPath: piPath, WorkDir: root, ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_MODEL_CATALOG": "1"}})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	events := make(chan EventRecord, 16)
	c.SubscribeEvents(events)
	if c.Start(ctx) != nil {
		return nil, errors.New("native model catalog unavailable")
	}
	for {
		select {
		case <-ctx.Done():
			return nil, errors.New("native model catalog timed out")
		case event, ok := <-events:
			if !ok {
				return nil, errors.New("native model catalog closed")
			}
			payload := inspectionPayload(event, "botsteam_model_catalog")
			if len(payload) == 0 {
				continue
			}
			var models []ModelInfo
			if json.Unmarshal(payload, &models) != nil {
				return nil, errors.New("invalid native model catalog")
			}
			return models, nil
		}
	}
}

// Exact IDs only; disagreeing provider-specific limits are not guessed.
func NativeCapacity(models []ModelInfo, id string) CapacityDefaults {
	d := CapacityDefaults{Source: "pi-native"}
	found := false
	for _, m := range models {
		if m.ID != id || m.ContextWindow <= 0 || m.MaxTokens <= 0 {
			continue
		}
		if found && (d.ContextWindow != m.ContextWindow || d.MaxTokens != m.MaxTokens) {
			return CapacityDefaults{}
		}
		d.ContextWindow, d.MaxTokens = m.ContextWindow, m.MaxTokens
		found = true
	}
	if !found {
		return CapacityDefaults{}
	}
	return d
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
