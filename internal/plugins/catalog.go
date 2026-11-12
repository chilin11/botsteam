package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
)

// The catalog is what a Bot sees. It carries only what helps choose and call a
// tool: no digest, command line or enable state. It never drops an enabled
// plugin silently; a large catalog degrades to an index that names every
// plugin and tool, and one plugin's full detail is read with its id.
const (
	catalogFullBytes  = 12 << 10
	catalogIndexBytes = 32 << 10
)

type CatalogTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}
type CatalogPlugin struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Version      string        `json:"version"`
	Description  string        `json:"description,omitempty"`
	Capabilities []string      `json:"capabilities,omitempty"`
	Tools        []CatalogTool `json:"tools,omitempty"`
	ToolNames    []string      `json:"tool_names,omitempty"`
}
type Catalog struct {
	// Detail is "full" (tool descriptions and input schemas) or "index".
	Detail  string          `json:"detail"`
	Plugins []CatalogPlugin `json:"plugins"`
	Note    string          `json:"note,omitempty"`
}

func catalogEntry(p Info) CatalogPlugin {
	entry := CatalogPlugin{ID: p.ID, Name: p.Name, Version: p.Version, Description: p.Description, Capabilities: p.Capabilities}
	for _, tool := range p.Tools {
		item := CatalogTool{Name: tool.Name, Description: tool.Description}
		if len(tool.InputSchema) > 0 {
			var compact bytes.Buffer
			if json.Compact(&compact, tool.InputSchema) == nil {
				item.InputSchema = compact.Bytes()
			}
		}
		entry.Tools = append(entry.Tools, item)
	}
	return entry
}

// Catalog lists enabled plugins for a Bot. With pluginID it returns that one
// plugin in full; otherwise everything in full when small enough, else an index.
func (m *Manager) Catalog(pluginID string) (Catalog, error) {
	if pluginID != "" {
		m.mu.Lock()
		p, ok := m.plugins[pluginID]
		m.mu.Unlock()
		if !ok || !p.Enabled || p.Error != "" {
			return Catalog{}, errors.New("plugin not enabled; call plugin_list without plugin_id for the enabled ids")
		}
		return Catalog{Detail: "full", Plugins: []CatalogPlugin{catalogEntry(p)}}, nil
	}
	full := Catalog{Detail: "full", Plugins: []CatalogPlugin{}}
	for _, p := range m.List() {
		if p.Enabled {
			full.Plugins = append(full.Plugins, catalogEntry(p))
		}
	}
	if raw, err := json.Marshal(full); err == nil && len(raw) <= catalogFullBytes {
		return full, nil
	}
	index := Catalog{Detail: "index", Plugins: make([]CatalogPlugin, 0, len(full.Plugins)), Note: "Large catalog: call plugin_list with plugin_id to read one plugin's tool descriptions and input schemas before plugin_call."}
	for _, p := range full.Plugins {
		entry := CatalogPlugin{ID: p.ID, Name: p.Name, Version: p.Version, Description: clipRunes(p.Description, 160), Capabilities: p.Capabilities}
		for _, tool := range p.Tools {
			entry.ToolNames = append(entry.ToolNames, tool.Name)
		}
		index.Plugins = append(index.Plugins, entry)
	}
	if raw, err := json.Marshal(index); err != nil || len(raw) > catalogIndexBytes {
		// Still name every enabled plugin; only the per-plugin summaries go.
		for i := range index.Plugins {
			index.Plugins[i].Description, index.Plugins[i].ToolNames, index.Plugins[i].Capabilities = "", nil, nil
		}
		index.Note = "Very large catalog: only ids and names are listed. Call plugin_list with plugin_id for a plugin's tools."
	}
	return index, nil
}

func clipRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return text
}
