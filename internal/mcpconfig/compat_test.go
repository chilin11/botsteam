package mcpconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func nativeEntry(t *testing.T, raw json.RawMessage, id string) map[string]any {
	t.Helper()
	var parsed struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	return parsed.Servers[id]
}

func TestLegacyFileLoadsAndGlobalIsAdditive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	legacy := `{"A":{"revision":3,"servers":[{"id":"docs","type":"stdio","enabled":true,"command":"/bin/echo"}]}}`
	if err := writePrivate(path, json.RawMessage(legacy)); err != nil {
		t.Fatal(err)
	}
	m, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Get("A")
	if err != nil || c.Revision != 3 || len(c.Servers) != 1 {
		t.Fatalf("legacy load %+v %v", c, err)
	}
	g, _ := m.GetGlobal()
	if g.Revision != 0 || len(g.Servers) != 0 {
		t.Fatalf("empty global %+v", g)
	}
	if _, err = m.SaveGlobal(0, []Server{{ID: "shared", Type: "stdio", Enabled: true, Command: "/bin/cat"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Get(GlobalKey); err == nil {
		t.Fatal("reserved key reachable as a project")
	}
	if _, err = m.SaveGlobal(0, nil); !errors.Is(err, ErrConflict) {
		t.Fatal("stale global save accepted")
	}
	raw, _ := os.ReadFile(path)
	var file map[string]json.RawMessage
	if json.Unmarshal(raw, &file) != nil || file["A"] == nil || file[GlobalKey] == nil {
		t.Fatalf("file layout %s", raw)
	}
}

func TestGlobalMergeOverridesAndProjectPrecedence(t *testing.T) {
	m, _ := New(filepath.Join(t.TempDir(), "mcp.json"))
	if _, err := m.SaveGlobal(0, []Server{
		{ID: "on", Type: "stdio", Enabled: true, Command: "/bin/on"},
		{ID: "off", Type: "stdio", Enabled: false, Command: "/bin/off"},
		{ID: "same", Type: "stdio", Enabled: true, Command: "/bin/global"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SaveProject("A", 0, []Server{{ID: "same", Type: "stdio", Enabled: true, Command: "/bin/project"}}, map[string]bool{"on": false, "off": true}); err != nil {
		t.Fatal(err)
	}
	raw, ids, err := m.Snapshot("A", "/root", "", 0)
	if err != nil || strings.Join(ids, ",") != "off,same" || nativeEntry(t, raw, "same")["command"] != "/bin/project" {
		t.Fatalf("merge %v %s %v", ids, raw, err)
	}
	// Old clients omit global_enabled: overrides survive their saves.
	if _, err = m.Save("A", 1, []Server{}); err != nil {
		t.Fatal(err)
	}
	c, _ := m.Get("A")
	if c.GlobalEnabled["on"] != false || c.GlobalEnabled["off"] != true || len(c.GlobalEnabled) != 2 {
		t.Fatalf("overrides lost %+v", c.GlobalEnabled)
	}
	_, ids, _ = m.Snapshot("A", "/root", "", 0)
	if strings.Join(ids, ",") != "off,same" {
		t.Fatalf("after project removal, global same/off apply: %v", ids)
	}
	// Explicit empty map clears overrides; other projects use global defaults.
	if _, err = m.SaveProject("A", 2, []Server{}, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	_, ids, _ = m.Snapshot("A", "/root", "", 0)
	_, other, _ := m.Snapshot("B", "/root", "", 0)
	if strings.Join(ids, ",") != "on,same" || strings.Join(other, ",") != "on,same" {
		t.Fatalf("defaults %v %v", ids, other)
	}
	if _, err = m.SaveProject("A", 3, nil, map[string]bool{"Bad-ID": true}); err == nil {
		t.Fatal("invalid override accepted")
	}
}

func TestSnapshotExpandsHomeWorkspaceAndRelativeCwd(t *testing.T) {
	home, _ := os.UserHomeDir()
	m, _ := New(filepath.Join(t.TempDir(), "mcp.json"))
	s := Server{ID: "tool", Type: "stdio", Enabled: true, Command: "~/bin/tool", Args: []string{"~/data", "--root=${workspaceFolder}", "${workspaceRoot}/x", "a~/b"}, Cwd: "sub/dir", Env: map[string]string{"ROOT": "${workspaceFolder}"}, Timeout: 120, Exposure: "deferred"}
	if _, err := m.Save("A", 0, []Server{s}); err != nil {
		t.Fatal(err)
	}
	raw, _, err := m.Snapshot("A", "/proj", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	e := nativeEntry(t, raw, "tool")
	args, _ := json.Marshal(e["args"])
	want, _ := json.Marshal([]string{filepath.Join(home, "data"), "--root=/proj", "/proj/x", "a~/b"})
	if e["command"] != filepath.Join(home, "bin/tool") || string(args) != string(want) || e["cwd"] != filepath.Join("/proj", "sub/dir") || e["timeout"] != float64(120) || e["exposure"] != "deferred" {
		t.Fatalf("expanded entry %s", raw)
	}
	if env, _ := e["env"].(map[string]any); env["ROOT"] != "/proj" {
		t.Fatalf("env placeholder %v", e["env"])
	}
	// Probing a global server without a project cannot resolve the placeholder.
	if _, err = m.SaveGlobal(0, []Server{s}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = m.SnapshotGlobal("", "tool", 1); err == nil || !strings.Contains(err.Error(), "workspaceFolder") {
		t.Fatalf("missing root accepted: %v", err)
	}
	defaults, _ := m.SaveGlobal(1, []Server{{ID: "plain", Type: "stdio", Command: "/bin/x"}})
	raw, _, _ = m.SnapshotGlobal("/proj", "plain", defaults.Revision)
	if e := nativeEntry(t, raw, "plain"); e["timeout"] != float64(DefaultTimeout) || e["exposure"] != "direct" || e["cwd"] != "/proj" {
		t.Fatalf("defaults %s", raw)
	}
}

func TestValidationOfNewFields(t *testing.T) {
	bad := []Server{
		{ID: "a", Type: "stdio", Command: "x", Timeout: 601},
		{ID: "a", Type: "stdio", Command: "x", Timeout: -1},
		{ID: "a", Type: "stdio", Command: "x", Exposure: "codemode"},
		{ID: "a", Type: "stdio", Command: "x", Args: []string{"${HOME}"}},
		{ID: "a", Type: "stdio", Command: "x", Args: []string{"${env:TOKEN}"}},
		{ID: "a", Type: "stdio", Command: "${workspaceFolder}/bin"},
		{ID: "a", Type: "stdio", Command: "x", Query: map[string]string{"k": "v"}},
		{ID: "a", Type: "http", URL: "https://x/mcp", Query: map[string]string{"bad key": "v"}},
		{ID: "a", Type: "http", URL: "https://x/mcp", Query: map[string]string{"k": "${TOKEN}"}},
		{ID: "a", Type: "http", URL: "https://x/mcp?apiKey=inline"},
	}
	for _, s := range bad {
		if validate([]Server{s}) == nil {
			t.Fatalf("accepted %+v", s)
		}
	}
	good := []Server{
		{ID: "a", Type: "stdio", Command: "~/x", Cwd: "rel", Timeout: 1, Exposure: "direct", Args: []string{"${workspaceFolder}"}},
		{ID: "b", Type: "http", URL: "https://x/mcp", Query: map[string]string{"api_key": "v", "tavilyApiKey": ""}, Timeout: 600, Exposure: "deferred"},
	}
	if err := validate(good); err != nil {
		t.Fatal(err)
	}
}

func TestQuerySecretsRedactedPreservedAndEncoded(t *testing.T) {
	m, _ := New(filepath.Join(t.TempDir(), "mcp.json"))
	s := Server{ID: "search", Type: "http", Enabled: true, URL: "https://api.example.com/mcp", Query: map[string]string{"apiKey": "q-secret value&x"}}
	saved, err := m.Save("A", 0, []Server{s})
	if err != nil || saved.Servers[0].Query["apiKey"] != "" {
		t.Fatalf("redaction %+v %v", saved, err)
	}
	got, _ := m.Get("A")
	out, _ := json.Marshal(got)
	if strings.Contains(string(out), "q-secret") {
		t.Fatal("GET leaked query secret")
	}
	if _, err = m.Save("A", 1, got.Servers); err != nil { // blank keeps the stored value
		t.Fatal(err)
	}
	raw, _, _ := m.Snapshot("A", "/p", "", 0)
	if u := nativeEntry(t, raw, "search")["url"]; u != "https://api.example.com/mcp?apiKey=q-secret+value%26x" {
		t.Fatalf("encoded url %v", u)
	}
	if strings.Contains(string(raw), "botsteamOAuthStore") == false {
		t.Fatal("OAuth-capable HTTP server lacks the private store path")
	}
}

func TestOAuthStoreKeysSignedInAndSignOut(t *testing.T) {
	m, _ := New(filepath.Join(t.TempDir(), "mcp.json"))
	if err := m.EnsureOAuthStore(); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(m.OAuthStorePath())
	dir, _ := os.Stat(m.OAuthDir())
	if !st.Mode().IsRegular() || !dir.IsDir() || (runtime.GOOS != "windows" && (st.Mode().Perm() != 0600 || dir.Mode().Perm() != 0700)) {
		t.Fatalf("store modes %v %v", st.Mode(), dir.Mode())
	}
	store := map[string]any{
		"mcp__docs|https://docs.example.com/mcp":   map[string]any{"tokens": map[string]any{"access_token": "a"}},
		"https://legacy.example.com/":              map[string]any{"tokens": map[string]any{"access_token": "b"}},
		"mcp__other|https://docs.example.com/mcp":  map[string]any{"tokens": map[string]any{"access_token": "c"}},
		"mcp__noauth|https://docs.example.com/mcp": map[string]any{"clientInformation": map[string]any{}},
	}
	raw, _ := json.Marshal(store)
	_ = os.WriteFile(m.OAuthStorePath(), raw, 0600)
	servers := []Server{
		{ID: "docs", Type: "http", URL: "https://DOCS.example.com:443/mcp"},
		{ID: "legacy", Type: "http", URL: "https://legacy.example.com"},
		{ID: "noauth", Type: "http", URL: "https://docs.example.com/mcp"},
		{ID: "bearer", Type: "http", URL: "https://docs.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer x"}},
	}
	// Normalized URL match; legacy bare-URL keys (pre-namespace Pi) count too;
	// tokens of another name, client-only state and bearer servers do not.
	if got := strings.Join(m.SignedIn(servers), ","); got != "docs,legacy" {
		t.Fatalf("signed in %q", got)
	}
	if removed, err := m.SignOut("docs", "https://docs.example.com/mcp"); err != nil || !removed {
		t.Fatalf("sign out %v %v", removed, err)
	}
	raw, _ = os.ReadFile(m.OAuthStorePath())
	if strings.Contains(string(raw), "mcp__docs|") || !strings.Contains(string(raw), "mcp__other|") {
		t.Fatalf("wrong keys removed: %s", raw)
	}
	if st, _ := os.Stat(m.OAuthStorePath()); !st.Mode().IsRegular() || (runtime.GOOS != "windows" && st.Mode().Perm() != 0600) {
		t.Fatal("store mode changed")
	}
	if _, err := os.Stat(m.OAuthStorePath() + ".lock"); !os.IsNotExist(err) {
		t.Fatal("lock left behind")
	}
	if _, _, err := m.SignInTarget("project", "A", "bearer", 0); err == nil {
		t.Fatal("unsaved server accepted")
	}
	if _, err := m.Save("A", 0, servers[3:]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SignInTarget("project", "A", "bearer", 1); err == nil || !strings.Contains(err.Error(), "Authorization") {
		t.Fatalf("bearer server accepted for OAuth: %v", err)
	}
}

func TestRunServerLimit(t *testing.T) {
	m, _ := New(filepath.Join(t.TempDir(), "mcp.json"))
	many := func(prefix string) []Server {
		out := []Server{}
		for i := 0; i < 16; i++ {
			out = append(out, Server{ID: prefix + string(rune('a'+i)), Type: "stdio", Enabled: true, Command: "/bin/x"})
		}
		return out
	}
	if _, err := m.SaveGlobal(0, many("g")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Save("A", 0, many("p")); err != nil {
		t.Fatal(err)
	}
	if _, ids, err := m.Snapshot("A", "/r", "", 0); err != nil || len(ids) != MaxRunServers {
		t.Fatalf("32 servers %d %v", len(ids), err)
	}
}
