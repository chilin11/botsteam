// Package mcpconfig owns explicit MCP configuration: global servers shared by
// every project plus project-scoped servers and per-project on/off overrides
// of global servers. No discovery on save.
package mcpconfig

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"botsteam/internal/safefile"
)

const MaxBytes = 128 * 1024

// GlobalKey is the reserved top-level key of the private file. The original
// format is map[projectID]Config; the global entry is purely additive, so old
// files load unchanged and need no migration. Project IDs never start with "@".
const GlobalKey = "@global"

// DefaultTimeout matches native Pi's per-request default (seconds).
const DefaultTimeout = 60

var ErrConflict = errors.New("MCP configuration changed; reload before saving")
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var envPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var headerPattern = regexp.MustCompile("^[A-Za-z0-9-]+$")
var queryPattern = regexp.MustCompile(`^[A-Za-z0-9_.\-\[\]]{1,128}$`)
var placeholderPattern = regexp.MustCompile(`\$\{(workspaceFolder|workspaceRoot)\}`)
var toolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

type Server struct {
	ID           string            `json:"id"`
	Type         string            `json:"type"`
	Enabled      bool              `json:"enabled"`
	Command      string            `json:"command,omitempty"`
	Args         []string          `json:"args,omitempty"`
	Cwd          string            `json:"cwd,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	URL          string            `json:"url,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Query        map[string]string `json:"query,omitempty"`         // private URL query parameters (API keys); redacted like headers
	Timeout      int               `json:"timeout,omitempty"`       // seconds per request, 1–600; 0 = DefaultTimeout
	Exposure     string            `json:"exposure,omitempty"`      // "" or "direct" (declared), "deferred" (Pi tool_search)
	AllowedTools []string          `json:"allowed_tools,omitempty"` // advertised tool names; absent/empty preserves unrestricted legacy configuration
}
type Config struct {
	Revision int      `json:"revision"`
	Servers  []Server `json:"servers"`
	// Project only: explicit on/off per global server ID; absent = global default.
	GlobalEnabled map[string]bool `json:"global_enabled,omitempty"`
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
func readPrivate(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !safefile.PrivateRegular(path, st) || st.Size() > MaxBytes {
		return nil, errors.New("MCP configuration must be a private regular file <=128 KiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("read MCP configuration failed")
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(st, opened) {
		return nil, errors.New("MCP configuration changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes {
		return nil, errors.New("invalid MCP configuration")
	}
	return raw, nil
}
func (m *Manager) read() (map[string]Config, error) {
	out := map[string]Config{}
	raw, err := readPrivate(m.path)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return out, nil
	}
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return nil, errors.New("invalid MCP configuration")
	}
	for _, c := range out {
		// Old/imported files may exceed today's save limit. Keep validating
		// every entry; only the private file size and Run limit bound their use.
		if err := validateEntries(c.Servers); err != nil {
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
		for _, fields := range []map[string]string{c.Servers[i].Env, c.Servers[i].Headers, c.Servers[i].Query} {
			for k := range fields {
				fields[k] = ""
			}
		}
	}
	return c
}
func validProject(project string) error {
	if project == "" || strings.HasPrefix(project, "@") {
		return errors.New("invalid MCP project")
	}
	return nil
}
func (m *Manager) Get(project string) (Config, error) {
	if err := validProject(project); err != nil {
		return Config{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return Config{}, err
	}
	return redact(all[project]), nil
}

// GetGlobal returns the redacted servers shared by every project.
func (m *Manager) GetGlobal() (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return Config{}, err
	}
	c := redact(all[GlobalKey])
	c.GlobalEnabled = nil
	return c, nil
}

// Save keeps the project's existing global overrides (backward-compatible API).
func (m *Manager) Save(project string, revision int, servers []Server) (Config, error) {
	return m.SaveProject(project, revision, servers, nil)
}

// SaveProject replaces project servers; a nil globalEnabled keeps the stored overrides.
func (m *Manager) SaveProject(project string, revision int, servers []Server, globalEnabled map[string]bool) (Config, error) {
	if err := validProject(project); err != nil {
		return Config{}, err
	}
	if len(globalEnabled) > 32 {
		return Config{}, errors.New("too many global MCP overrides")
	}
	for id := range globalEnabled {
		if !namePattern.MatchString(id) {
			return Config{}, errors.New("invalid global MCP override")
		}
	}
	return m.save(project, revision, servers, globalEnabled)
}

// SaveGlobal replaces the servers shared by every project.
func (m *Manager) SaveGlobal(revision int, servers []Server) (Config, error) {
	c, err := m.save(GlobalKey, revision, servers, nil)
	c.GlobalEnabled = nil
	return c, err
}
func (m *Manager) save(key string, revision int, servers []Server, globalEnabled map[string]bool) (Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return Config{}, err
	}
	old := all[key]
	if revision != old.Revision {
		return Config{}, ErrConflict
	}
	for i := range servers {
		for _, prev := range old.Servers {
			if prev.ID == servers[i].ID && servers[i].AllowedTools == nil {
				// Old clients omit the new field. Only an explicit [] removes a restriction.
				servers[i].AllowedTools = prev.AllowedTools
			}
			if prev.ID != servers[i].ID || prev.Type != servers[i].Type {
				continue
			}
			keep := func(next, before map[string]string) {
				for k, v := range next {
					if v == "" {
						next[k] = before[k]
					}
				}
			}
			keep(servers[i].Env, prev.Env)
			keep(servers[i].Headers, prev.Headers)
			keep(servers[i].Query, prev.Query)
		}
	}
	if err := validate(servers); err != nil {
		return Config{}, err
	}
	if globalEnabled == nil {
		globalEnabled = old.GlobalEnabled
	}
	if len(globalEnabled) == 0 || key == GlobalKey {
		globalEnabled = nil
	}
	next := Config{Revision: old.Revision + 1, Servers: servers, GlobalEnabled: globalEnabled}
	all[key] = next
	if err := writePrivate(m.path, all); err != nil {
		return Config{}, err
	}
	return redact(next), nil
}
func writePrivate(path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > MaxBytes {
		return errors.New("MCP configuration exceeds 128 KiB")
	}
	f, err := safefile.CreatePrivateTemp(filepath.Dir(path), ".mcp-")
	if err != nil {
		return errors.New("create private MCP file failed")
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(raw); err != nil {
		return errors.New("write MCP file failed")
	}
	if f.Sync() != nil || f.Close() != nil {
		return errors.New("sync MCP file failed")
	}
	if os.Rename(f.Name(), path) != nil {
		return errors.New("replace MCP file failed")
	}
	return nil
}
func literal(v string) bool {
	return len(v) <= 8192 && !strings.ContainsAny(v, "\x00\r\n") && !strings.Contains(v, "${") && !strings.HasPrefix(strings.TrimSpace(v), "!")
}

// templated allows only the ${workspaceFolder}/${workspaceRoot} placeholders,
// which Go replaces with the project root at snapshot time. No environment or
// command expansion ever happens.
func templated(v string) bool { return literal(placeholderPattern.ReplaceAllString(v, "")) }
func validate(servers []Server) error {
	if len(servers) > 16 {
		return errors.New("at most 16 MCP servers per scope")
	}
	return validateEntries(servers)
}

func validateEntries(servers []Server) error {
	seen := map[string]bool{}
	for _, s := range servers {
		if !namePattern.MatchString(s.ID) || strings.Contains(s.ID, "__") || seen[s.ID] {
			return errors.New("MCP IDs must be unique lowercase names without double underscores (1–64 characters)")
		}
		seen[s.ID] = true
		if s.Type != "stdio" && s.Type != "http" {
			return errors.New("MCP transport must be stdio or http")
		}
		if s.Timeout != 0 && (s.Timeout < 1 || s.Timeout > 600) {
			return errors.New("MCP timeout must be 1–600 seconds")
		}
		if s.Exposure != "" && s.Exposure != "direct" && s.Exposure != "deferred" {
			return errors.New("MCP exposure must be direct or deferred")
		}
		if len(s.AllowedTools) > 128 {
			return errors.New("at most 128 allowed MCP tools per server")
		}
		tools := map[string]bool{}
		for _, name := range s.AllowedTools {
			if !toolNamePattern.MatchString(name) || tools[name] {
				return errors.New("allowed MCP tools must be unique literal tool names")
			}
			tools[name] = true
		}
		if len(s.Args) > 64 || len(s.Env) > 64 || len(s.Headers) > 32 || len(s.Query) > 16 {
			return errors.New("too many MCP arguments or secret fields")
		}
		if s.Type == "stdio" {
			if strings.TrimSpace(s.Command) == "" || !literal(s.Command) || !templated(s.Cwd) || s.URL != "" || len(s.Headers) > 0 || len(s.Query) > 0 {
				return errors.New("stdio needs a literal command and optional cwd, not an HTTP URL")
			}
			for _, v := range s.Args {
				if !templated(v) {
					return errors.New("MCP arguments must be literal single-line strings (only ${workspaceFolder} is replaced)")
				}
			}
		} else {
			u, err := url.Parse(s.URL)
			if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !literal(s.URL) || s.Command != "" || len(s.Args) > 0 || s.Cwd != "" || len(s.Env) > 0 {
				return errors.New("HTTP needs an http(s) URL without credentials/query/fragment; use private headers or query fields for tokens")
			}
			for k, v := range s.Query {
				if !queryPattern.MatchString(k) || !literal(v) {
					return errors.New("MCP query fields must be simple names with literal single-line values")
				}
			}
		}
		for k, v := range s.Env {
			if !envPattern.MatchString(k) || strings.HasPrefix(k, "BOTSTEAM_") || strings.HasPrefix(k, "PI_") || !templated(v) {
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
