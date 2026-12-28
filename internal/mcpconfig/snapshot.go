package mcpconfig

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MaxRunServers bounds one Run's merged global+project allowlist; control.ts
// enforces the same limit.
const MaxRunServers = 32

const RunServerLimit = "run_server_limit"

type SkippedServer struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type RunSelection struct {
	SelectedIDs []string        `json:"selected_ids"`
	Skipped     []SkippedServer `json:"skipped"`
}

// ProjectStatus reads the two scopes and effective selection from one revision
// of the private file. Computing status never builds entries or opens tokens.
func (m *Manager) ProjectStatus(project string) (Config, Config, RunSelection, error) {
	if err := validProject(project); err != nil {
		return Config{}, Config{}, RunSelection{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return Config{}, Config{}, RunSelection{}, err
	}
	c, g := all[project], all[GlobalKey]
	_, selection := selectForRun(c, g)
	g.GlobalEnabled = nil
	return redact(c), redact(g), selection, nil
}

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
		_, runSelection := selectForRun(c, all[GlobalKey])
		return m.single(c.Servers, testID, root, &runSelection)
	}
	selected, selection := selectForRun(c, all[GlobalKey])
	if len(selection.Skipped) != 0 {
		slog.Warn("MCP servers skipped in Run snapshot", "project_id", project, "selected_ids", selection.SelectedIDs, "skipped", selection.Skipped)
	}
	raw, ids, err := m.build(selected, selection, nil, root)
	if err == nil && len(raw) > 0 {
		raw = m.withCatalogs(project, c, raw)
	}
	return raw, ids, err
}

func selectForRun(c, global Config) ([]Server, RunSelection) {
	own := map[string]bool{}
	selected := []Server{}
	for _, s := range c.Servers {
		own[s.ID] = true
		if s.Enabled {
			selected = append(selected, s)
		}
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].ID < selected[j].ID })
	projectCount := len(selected)
	for _, g := range global.Servers {
		on := g.Enabled
		if v, ok := c.GlobalEnabled[g.ID]; ok {
			on = v
		}
		if on && !own[g.ID] {
			selected = append(selected, g)
		}
	}
	inherited := selected[projectCount:]
	sort.Slice(inherited, func(i, j int) bool { return inherited[i].ID < inherited[j].ID })
	selection := RunSelection{SelectedIDs: []string{}, Skipped: []SkippedServer{}}
	for i, s := range selected {
		if i < MaxRunServers {
			selection.SelectedIDs = append(selection.SelectedIDs, s.ID)
		} else {
			selection.Skipped = append(selection.Skipped, SkippedServer{ID: s.ID, Reason: RunServerLimit})
		}
	}
	return selected[:len(selection.SelectedIDs)], selection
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
	return m.single(c.Servers, testID, root, nil)
}
func (m *Manager) single(servers []Server, id, root string, runSelection *RunSelection) (json.RawMessage, []string, error) {
	for _, s := range servers {
		if s.ID == id {
			return m.build([]Server{s}, RunSelection{SelectedIDs: []string{s.ID}, Skipped: []SkippedServer{}}, runSelection, root)
		}
	}
	return nil, nil, errors.New("save the MCP server before testing")
}
func (m *Manager) build(servers []Server, selection RunSelection, runSelection *RunSelection, root string) (json.RawMessage, []string, error) {
	entries := map[string]any{}
	filters := map[string][]string{}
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
		oauth = oauth || usesOAuth(s)
	}
	if len(selection.SelectedIDs) == 0 {
		return nil, selection.SelectedIDs, nil
	}
	payload := map[string]any{"mcpServers": entries, "autoEnableCodemode": false, "botsteamSelection": selection}
	if runSelection != nil {
		// A confirmed single-server test is independent of the Run cap. Report
		// the project's Run selection separately, from the same config read.
		payload["botsteamRunSelection"] = runSelection
	}
	if len(filters) > 0 {
		payload["botsteamAllowedTools"] = filters
	}
	if oauth && m.EnsureOAuthStore() == nil {
		// BotsTeam-private token store (never ~/.pi); read by control.ts only.
		payload["botsteamOAuthStore"] = m.OAuthStorePath()
	}
	raw, err := json.Marshal(payload)
	// Preserve the existing caller-facing allowlist ordering; Selection records
	// the priority order used for truncation and is exposed in the DTO.
	ids := append([]string(nil), selection.SelectedIDs...)
	sort.Strings(ids)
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
