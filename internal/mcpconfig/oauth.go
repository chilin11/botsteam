package mcpconfig

import (
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// OAuth tokens for remote MCP servers live in a BotsTeam-private store, never
// in ~/.pi. The file uses native Pi's mcp-auth.json layout so `pi mcp login`
// (run with PI_CODING_AGENT_DIR=OAuthDir) writes it and Runs refresh it in
// place. Locks are proper-lockfile compatible "<file>.lock" directories.

// OAuthDir is the private agent directory used only for MCP sign-in.
func (m *Manager) OAuthDir() string { return filepath.Join(filepath.Dir(m.path), "mcp-oauth") }

// OAuthStorePath is the private token file shared by sign-in and Runs.
func (m *Manager) OAuthStorePath() string { return filepath.Join(m.OAuthDir(), "mcp-auth.json") }

// EnsureOAuthStore creates the private directory and an empty 0600 store, so
// lock paths resolve identically in Go, the Pi CLI and control.ts.
func (m *Manager) EnsureOAuthStore() error {
	if err := os.MkdirAll(m.OAuthDir(), 0700); err != nil || os.Chmod(m.OAuthDir(), 0700) != nil {
		return errors.New("create private MCP sign-in directory failed")
	}
	f, err := os.OpenFile(m.OAuthStorePath(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, err = f.WriteString("{}")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	} else if os.IsExist(err) {
		err = nil
	}
	if err != nil {
		return errors.New("create private MCP token store failed")
	}
	return nil
}

// SignInTarget returns the saved native entry of an OAuth-capable HTTP server.
// scope is "global" or "project". The revision must match (same as testing).
func (m *Manager) SignInTarget(scope, project, id string, revision int) (string, map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.read()
	if err != nil {
		return "", nil, err
	}
	key := project
	if scope == "global" {
		key = GlobalKey
	} else if err := validProject(project); err != nil {
		return "", nil, err
	}
	c := all[key]
	if revision != c.Revision {
		return "", nil, ErrConflict
	}
	for _, s := range c.Servers {
		if s.ID != id {
			continue
		}
		if !usesOAuth(s) {
			return "", nil, errors.New("sign-in applies only to HTTP servers without an Authorization header")
		}
		entry, err := native(s, "")
		if err != nil {
			return "", nil, err
		}
		return entry["url"].(string), entry, nil
	}
	return "", nil, errors.New("save the MCP server before signing in")
}

// SignedIn lists IDs of OAuth-capable HTTP servers with stored tokens.
func (m *Manager) SignedIn(servers []Server) []string {
	states := m.readTokens()
	out := []string{}
	for _, s := range servers {
		if !usesOAuth(s) {
			continue
		}
		entry, err := native(s, "")
		if err != nil {
			continue
		}
		for _, key := range matchingKeys(states, s.ID, entry["url"].(string)) {
			var state struct {
				Tokens map[string]any `json:"tokens"`
			}
			if json.Unmarshal(states[key], &state) == nil && state.Tokens["access_token"] != nil {
				out = append(out, s.ID)
				break
			}
		}
	}
	return out
}

// SignOut deletes stored credentials for one server name and URL.
func (m *Manager) SignOut(id, rawURL string) (bool, error) {
	if err := m.EnsureOAuthStore(); err != nil {
		return false, err
	}
	path := m.OAuthStorePath()
	unlock, err := lockFile(path, 10*time.Second, 5*time.Second)
	if err != nil {
		return false, err
	}
	defer unlock()
	states := m.readTokens()
	keys := matchingKeys(states, id, rawURL)
	if len(keys) == 0 {
		return false, nil
	}
	for _, key := range keys {
		delete(states, key)
	}
	raw, _ := json.MarshalIndent(states, "", "  ")
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcp-auth-*")
	if err != nil {
		return false, errors.New("update private MCP token store failed")
	}
	defer os.Remove(tmp.Name())
	if tmp.Chmod(0600) != nil || func() error { _, e := tmp.Write(append(raw, '\n')); return e }() != nil || tmp.Sync() != nil || tmp.Close() != nil || os.Rename(tmp.Name(), path) != nil {
		_ = tmp.Close()
		return false, errors.New("update private MCP token store failed")
	}
	return true, nil
}
func (m *Manager) readTokens() map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	st, err := os.Lstat(m.OAuthStorePath())
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4*1024*1024 {
		return out
	}
	f, err := os.Open(m.OAuthStorePath())
	if err != nil {
		return out
	}
	defer f.Close()
	raw, _ := io.ReadAll(io.LimitReader(f, 4*1024*1024))
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]json.RawMessage{}
	}
	return out
}

// matchingKeys finds native Pi store keys "mcp__<name>|<url>" (and the legacy
// bare URL key) for a server, comparing URLs in normalized form.
func matchingKeys(states map[string]json.RawMessage, id, rawURL string) []string {
	want := normalizeURL(rawURL)
	namespace := "mcp__" + strings.ReplaceAll(id, "-", "_")
	keys := []string{}
	for key := range states {
		name, address, ok := strings.Cut(key, "|")
		if !ok {
			name, address = namespace, key
		}
		if name == namespace && want != "" && normalizeURL(address) == want {
			keys = append(keys, key)
		}
	}
	return keys
}

// normalizeURL approximates WHATWG serialization (String(new URL(u))).
func normalizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if (u.Scheme == "https" && strings.HasSuffix(u.Host, ":443")) || (u.Scheme == "http" && strings.HasSuffix(u.Host, ":80")) {
		u.Host = u.Host[:strings.LastIndex(u.Host, ":")]
	}
	if u.Path == "" {
		u.Path = "/"
	}
	u.Fragment = ""
	return u.String()
}

// lockFile acquires a proper-lockfile compatible lock ("<realpath>.lock" dir).
func lockFile(path string, stale, wait time.Duration) (func(), error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, errors.New("private MCP token store unavailable")
	}
	lock := real + ".lock"
	deadline := time.Now().Add(wait)
	for {
		if err := os.Mkdir(lock, 0700); err == nil {
			return func() { _ = os.Remove(lock) }, nil
		} else if !os.IsExist(err) {
			return nil, errors.New("lock private MCP token store failed")
		}
		if st, err := os.Stat(lock); err == nil && time.Since(st.ModTime()) > stale {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("private MCP token store is busy; try again")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
