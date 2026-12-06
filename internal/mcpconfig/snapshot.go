package mcpconfig

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MaxRunServers bounds one Run's merged global+project allowlist; control.ts
// enforces the same limit.
const MaxRunServers = 32

// Snapshot is immutable JSON for native Pi; nothing from ~/.pi or project
// .pi/mcp.json is imported. A Run gets enabled project servers plus global
// servers that are on for this project (project IDs override global IDs).
// With testID only that explicitly selected (even disabled) project server is probed.
func (m *Manager) Snapshot(project, root, testID string, revision int) (json.RawMessage, []string, error) {
	if err := validProject(project); err != nil {
		return nil, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return nil, nil, err
	}
	c := all[project]
	if testID != "" {
		if revision != c.Revision {
			return nil, nil, ErrConflict
		}
		return m.single(c.Servers, testID, root)
	}
	own := map[string]bool{}
	selected := []Server{}
	for _, s := range c.Servers {
		own[s.ID] = true
		if s.Enabled {
			selected = append(selected, s)
		}
	}
	for _, g := range all[GlobalKey].Servers {
		on := g.Enabled
		if v, ok := c.GlobalEnabled[g.ID]; ok {
			on = v
		}
		if on && !own[g.ID] {
			selected = append(selected, g)
		}
	}
	return m.build(selected, root)
}

// SnapshotGlobal returns a probe snapshot of one global server. root may be
// empty when no project is selected; ${workspaceFolder} then fails clearly.
func (m *Manager) SnapshotGlobal(root, testID string, revision int) (json.RawMessage, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return nil, nil, err
	}
	c := all[GlobalKey]
	if revision != c.Revision {
		return nil, nil, ErrConflict
	}
	return m.single(c.Servers, testID, root)
}
func (m *Manager) single(servers []Server, id, root string) (json.RawMessage, []string, error) {
	for _, s := range servers {
		if s.ID == id {
			return m.build([]Server{s}, root)
		}
	}
	return nil, nil, errors.New("save the MCP server before testing")
}
func (m *Manager) build(servers []Server, root string) (json.RawMessage, []string, error) {
	if len(servers) > MaxRunServers {
		return nil, nil, errors.New("too many enabled MCP servers for one task (max 32)")
	}
	entries := map[string]any{}
	filters := map[string][]string{}
	ids := []string{}
	oauth := false
	for _, s := range servers {
		entry, err := native(s, root)
		if err != nil {
			return nil, nil, err
		}
		entries[s.ID] = entry
		if len(s.AllowedTools) > 0 {
			filters[s.ID] = s.AllowedTools
		}
		ids = append(ids, s.ID)
		oauth = oauth || usesOAuth(s)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return nil, ids, nil
	}
	payload := map[string]any{"mcpServers": entries, "autoEnableCodemode": false}
	if len(filters) > 0 {
		payload["botsteamAllowedTools"] = filters
	}
	if oauth && m.EnsureOAuthStore() == nil {
		// BotsTeam-private token store (never ~/.pi); read by control.ts only.
		payload["botsteamOAuthStore"] = m.OAuthStorePath()
	}
	raw, err := json.Marshal(payload)
	return raw, ids, err
}

// usesOAuth mirrors native Pi: HTTP servers without an Authorization header.
func usesOAuth(s Server) bool {
	if s.Type != "http" {
		return false
	}
	for k := range s.Headers {
		if strings.EqualFold(k, "authorization") {
			return false
		}
	}
	return true
}

// native converts one stored server to a Pi mcpServers entry. ~/ and the
// workspace placeholders are resolved here because BotsTeam's stdio transport
// spawns without a shell; nothing else is expanded.
func native(s Server, root string) (map[string]any, error) {
	exposure := s.Exposure
	if exposure == "" {
		exposure = "direct"
	}
	timeout := s.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	entry := map[string]any{"type": s.Type, "enabled": true, "exposure": exposure, "timeout": timeout}
	if s.Type == "http" {
		u, err := url.Parse(s.URL)
		if err != nil {
			return nil, errors.New("invalid MCP URL")
		}
		if len(s.Query) > 0 {
			values := url.Values{}
			for k, v := range s.Query {
				values.Set(k, v)
			}
			u.RawQuery = values.Encode()
		}
		entry["url"] = u.String()
		if len(s.Headers) > 0 { // native Pi rejects "headers": null
			entry["headers"] = s.Headers
		}
		return entry, nil
	}
	var missing bool
	expand := func(v string) string {
		if placeholderPattern.MatchString(v) {
			if root == "" {
				missing = true
			}
			v = placeholderPattern.ReplaceAllLiteralString(v, root)
		}
		return expandHome(v)
	}
	args := make([]string, len(s.Args))
	for i, v := range s.Args {
		args[i] = expand(v)
	}
	env := map[string]string{}
	for k, v := range s.Env {
		env[k] = placeholderPattern.ReplaceAllLiteralString(v, root)
		missing = missing || (root == "" && placeholderPattern.MatchString(v))
	}
	cwd := expand(s.Cwd)
	if cwd == "" {
		cwd = root
	} else if !filepath.IsAbs(cwd) {
		if root == "" {
			missing = true
		}
		cwd = filepath.Join(root, cwd)
	}
	if missing {
		return nil, errors.New("this MCP server uses ${workspaceFolder} or a relative cwd; select a project with a folder to test it")
	}
	entry["command"], entry["args"], entry["env"], entry["cwd"] = expandHome(s.Command), args, env, cwd
	return entry, nil
}

// expandHome resolves a leading "~" or "~/" (also "~\" on Windows) like native Pi.
func expandHome(v string) string {
	if v != "~" && !strings.HasPrefix(v, "~/") && !(filepath.Separator == '\\' && strings.HasPrefix(v, `~\`)) {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return v
	}
	if v == "~" {
		return home
	}
	return filepath.Join(home, v[2:])
}
