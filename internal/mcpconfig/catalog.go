package mcpconfig

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Only a completed single-server probe may supply a catalog. Never accept
// schemas from a settings DTO or a project-local file.
type catalogRecord struct {
	Fingerprint string          `json:"fingerprint"`
	Catalog     json.RawMessage `json:"catalog"`
}

func (m *Manager) catalogPath(project, id string) string {
	return fmt.Sprintf("%s.tools-%x", m.path, sha256.Sum256([]byte(project+"\x00"+id)))
}

func fingerprint(entry json.RawMessage, allowed []string) string {
	raw, _ := json.Marshal([]any{entry, allowed})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func normalizeCatalog(raw json.RawMessage) json.RawMessage {
	var c struct {
		Initialize struct {
			Protocol string `json:"protocolVersion"`
			Server   struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
			Capabilities map[string]json.RawMessage `json:"capabilities"`
		} `json:"initialize"`
		Tools []map[string]json.RawMessage `json:"tools"`
	}
	if len(raw) > 96<<10 || json.Unmarshal(raw, &c) != nil || len(c.Tools) == 0 || len(c.Tools) > 128 {
		return nil
	}
	init := c.Initialize
	if init.Protocol == "" || init.Server.Name == "" || init.Server.Version == "" || len(init.Capabilities) != 1 || !strings.HasPrefix(string(init.Capabilities["tools"]), "{") {
		return nil
	}
	seen := map[string]bool{}
	for _, tool := range c.Tools {
		var name string
		var schema struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(tool["name"], &name) != nil || !toolNamePattern.MatchString(name) || seen[name] || json.Unmarshal(tool["inputSchema"], &schema) != nil || schema.Type != "object" {
			return nil
		}
		seen[name] = true
	}
	sort.Slice(c.Tools, func(i, j int) bool { return string(c.Tools[i]["name"]) < string(c.Tools[j]["name"]) })
	result, _ := json.Marshal(c)
	return result
}

// RememberCatalog is best effort: a missing or oversized cache must never
// prevent a normal eager connection. The fingerprint covers the expanded cwd,
// command, argv, environment and other native configuration.
func (m *Manager) RememberCatalog(project, id string, snapshot, raw json.RawMessage) {
	var probe struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
		Allowed map[string][]string        `json:"botsteamAllowedTools"`
	}
	var entry struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(snapshot, &probe) != nil || len(probe.Servers) != 1 || json.Unmarshal(probe.Servers[id], &entry) != nil || entry.Type != "stdio" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	path := m.catalogPath(project, id)
	catalog := normalizeCatalog(raw)
	if catalog == nil || writePrivate(path, catalogRecord{fingerprint(probe.Servers[id], probe.Allowed[id]), catalog}) != nil {
		_ = os.Remove(path)
	}
}

func (m *Manager) withCatalogs(project string, c Config, raw json.RawMessage) json.RawMessage {
	var doc map[string]json.RawMessage
	var servers map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(doc["mcpServers"], &servers) != nil {
		return raw
	}
	catalogs := map[string]json.RawMessage{}
	// Leave uncacheable entries eager rather than dropping other servers or
	// exceeding the existing private Run snapshot limit.
	remaining := MaxBytes - len(raw) - len(`,"botsteamCatalogs":{}`)
	for _, s := range c.Servers {
		if s.Type != "stdio" || servers[s.ID] == nil || strings.HasPrefix(s.ID, "botsteam") {
			continue
		}
		data, err := readPrivate(m.catalogPath(project, s.ID))
		var rec catalogRecord
		if err != nil || json.Unmarshal(data, &rec) != nil || rec.Fingerprint != fingerprint(servers[s.ID], s.AllowedTools) {
			continue
		}
		if catalog := normalizeCatalog(rec.Catalog); catalog != nil && len(catalog)+len(s.ID)+4 <= remaining {
			remaining -= len(catalog) + len(s.ID) + 4
			catalogs[s.ID] = catalog
		}
	}
	if len(catalogs) == 0 {
		return raw
	}
	doc["botsteamCatalogs"], _ = json.Marshal(catalogs)
	if out, err := json.Marshal(doc); err == nil && len(out) <= MaxBytes {
		return out
	}
	return raw
}
