// Package mcpconfig owns explicit, project-scoped MCP configuration. No discovery on save.
package mcpconfig

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

const MaxBytes = 128 * 1024

var ErrConflict = errors.New("MCP configuration changed; reload before saving")
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var envPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var headerPattern = regexp.MustCompile("^[A-Za-z0-9-]+$")

type Server struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	Enabled bool              `json:"enabled"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}
type Config struct {
	Revision int      `json:"revision"`
	Servers  []Server `json:"servers"`
}
type Manager struct {
	mu   sync.Mutex
	path string
}

func New(path string) (*Manager, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, errors.New("create private MCP directory failed")
	}
	m := &Manager{path: path}
	_, err := m.read()
	return m, err
}
func (m *Manager) read() (map[string]Config, error) {
	out := map[string]Config{}
	st, err := os.Lstat(m.path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > MaxBytes {
		return nil, errors.New("MCP configuration must be a private regular file <=128 KiB")
	}
	f, err := os.Open(m.path)
	if err != nil {
		return nil, errors.New("read MCP configuration failed")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes || json.Unmarshal(raw, &out) != nil || out == nil {
		return nil, errors.New("invalid MCP configuration")
	}
	for _, c := range out {
		if err := validate(c.Servers); err != nil {
			return nil, err
		}
	}
	return out, nil
}
func redact(c Config) Config {
	if c.Servers == nil {
		c.Servers = []Server{}
	}
	for i := range c.Servers {
		for k := range c.Servers[i].Env {
			c.Servers[i].Env[k] = ""
		}
		for k := range c.Servers[i].Headers {
			c.Servers[i].Headers[k] = ""
		}
	}
	return c
}
func (m *Manager) Get(project string) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return Config{}, err
	}
	return redact(all[project]), nil
}
func (m *Manager) Save(project string, revision int, servers []Server) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return Config{}, err
	}
	old := all[project]
	if revision != old.Revision {
		return Config{}, ErrConflict
	}
	for i := range servers {
		for _, prev := range old.Servers {
			if prev.ID != servers[i].ID || prev.Type != servers[i].Type {
				continue
			}
			for k, v := range servers[i].Env {
				if v == "" {
					servers[i].Env[k] = prev.Env[k]
				}
			}
			for k, v := range servers[i].Headers {
				if v == "" {
					servers[i].Headers[k] = prev.Headers[k]
				}
			}
		}
	}
	if err := validate(servers); err != nil {
		return Config{}, err
	}
	next := Config{Revision: old.Revision + 1, Servers: servers}
	all[project] = next
	raw, err := json.Marshal(all)
	if err != nil || len(raw) > MaxBytes {
		return Config{}, errors.New("MCP configuration exceeds 128 KiB")
	}
	f, err := os.CreateTemp(filepath.Dir(m.path), ".mcp-*")
	if err != nil {
		return Config{}, errors.New("create private MCP file failed")
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if f.Chmod(0600) != nil {
		return Config{}, errors.New("secure MCP file failed")
	}
	if _, err = f.Write(raw); err != nil {
		return Config{}, errors.New("write MCP file failed")
	}
	if f.Sync() != nil || f.Close() != nil {
		return Config{}, errors.New("sync MCP file failed")
	}
	if os.Rename(f.Name(), m.path) != nil {
		return Config{}, errors.New("replace MCP file failed")
	}
	return redact(next), nil
}
func literal(v string) bool {
	return len(v) <= 8192 && !strings.ContainsAny(v, "\x00\r\n") && !strings.Contains(v, "${") && !strings.HasPrefix(strings.TrimSpace(v), "!")
}
func validate(servers []Server) error {
	if len(servers) > 16 {
		return errors.New("at most 16 MCP servers per project")
	}
	seen := map[string]bool{}
	for _, s := range servers {
		if !namePattern.MatchString(s.ID) || strings.Contains(s.ID, "__") || seen[s.ID] {
			return errors.New("MCP IDs must be unique lowercase names without double underscores (1–64 characters)")
		}
		seen[s.ID] = true
		if s.Type != "stdio" && s.Type != "http" {
			return errors.New("MCP transport must be stdio or http")
		}
		if len(s.Args) > 64 || len(s.Env) > 64 || len(s.Headers) > 32 {
			return errors.New("too many MCP arguments or secret fields")
		}
		if s.Type == "stdio" {
			if strings.TrimSpace(s.Command) == "" || !literal(s.Command) || !literal(s.Cwd) || s.URL != "" || len(s.Headers) > 0 {
				return errors.New("stdio needs a literal command and optional cwd, not an HTTP URL")
			}
			if s.Cwd != "" && !filepath.IsAbs(s.Cwd) {
				return errors.New("MCP cwd must be absolute; leave blank to use the project root")
			}
			for _, v := range s.Args {
				if !literal(v) {
					return errors.New("MCP arguments must be literal single-line strings")
				}
			}
		} else {
			u, err := url.Parse(s.URL)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !literal(s.URL) || s.Command != "" || len(s.Args) > 0 || s.Cwd != "" || len(s.Env) > 0 {
				return errors.New("HTTP needs an http(s) URL without credentials/query/fragment; use private headers for tokens")
			}
		}
		for k, v := range s.Env {
			if !envPattern.MatchString(k) || strings.HasPrefix(k, "BOTSTEAM_") || strings.HasPrefix(k, "PI_") || !literal(v) {
				return errors.New("MCP environment fields must be literal; runtime identity variables are reserved")
			}
		}
		seenHeaders := map[string]bool{}
		for k, v := range s.Headers {
			lower := strings.ToLower(k)
			if !headerPattern.MatchString(k) || seenHeaders[lower] || !literal(v) {
				return errors.New("MCP headers must be unique, literal single-line values")
			}
			seenHeaders[lower] = true
		}
	}
	return nil
}

// Snapshot is immutable JSON for native Pi; no private/global/project config is imported.
// With testID only that explicitly selected (even disabled) server is probed.
func (m *Manager) Snapshot(project, root, testID string, revision int) (json.RawMessage, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return nil, nil, err
	}
	c := all[project]
	if testID != "" && revision != c.Revision {
		return nil, nil, ErrConflict
	}
	entries := map[string]any{}
	ids := []string{}
	for _, s := range c.Servers {
		if testID != "" {
			if s.ID != testID {
				continue
			}
		} else if !s.Enabled {
			continue
		}
		entry := map[string]any{"type": s.Type, "enabled": true, "exposure": "direct", "timeout": 15}
		if s.Type == "stdio" {
			cwd := s.Cwd
			if cwd == "" {
				cwd = root
			}
			entry["command"], entry["args"], entry["env"], entry["cwd"] = s.Command, s.Args, s.Env, cwd
		} else {
			entry["url"], entry["headers"] = s.URL, s.Headers
		}
		entries[s.ID] = entry
		ids = append(ids, s.ID)
	}
	if testID != "" && len(ids) != 1 {
		return nil, nil, errors.New("save the MCP server before testing")
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return nil, ids, nil
	}
	raw, err := json.Marshal(map[string]any{"mcpServers": entries, "autoEnableCodemode": false})
	return raw, ids, err
}
