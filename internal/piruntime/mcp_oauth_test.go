//go:build darwin || linux

package piruntime_test

import (
	"botsteam/internal/mcpconfig"
	"botsteam/internal/piruntime"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// oauthFixture is a tiny OAuth 2.1 authorization server (RFC 8414 metadata,
// RFC 7591 registration, PKCE S256, refresh rotation) in front of a protected
// Streamable HTTP MCP endpoint (RFC 9728 resource metadata + 401 challenge).
type oauthFixture struct {
	mu        sync.Mutex
	challenge string
	access    map[string]bool
	refresh   string
	refreshes int
	srv       *httptest.Server
}

func newOAuthFixture(t *testing.T) *oauthFixture {
	f := &oauthFixture{access: map[string]bool{}}
	mux := http.NewServeMux()
	base := func() string { return f.srv.URL }
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"resource": base() + "/mcp", "authorization_servers": []string{base()}})
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"resource": base() + "/mcp", "authorization_servers": []string{base()}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"issuer": base(), "authorization_endpoint": base() + "/authorize", "token_endpoint": base() + "/token", "registration_endpoint": base() + "/register", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}, "authorization_response_iss_parameter_supported": true})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		body["client_id"] = "fixture-client"
		body["token_endpoint_auth_method"] = "none"
		w.WriteHeader(201)
		writeJSON(w, body)
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		f.challenge = q.Get("code_challenge")
		f.mu.Unlock()
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=fixture-code&state="+q.Get("state")+"&iss="+base(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "fixture-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
				w.WriteHeader(400)
				writeJSON(w, map[string]string{"error": "invalid_grant"})
				return
			}
			f.access["access-1"], f.refresh = true, "refresh-1"
			// Already expired (inside Pi's 30 s skew): the next Run must refresh.
			writeJSON(w, map[string]any{"access_token": "access-1", "token_type": "Bearer", "expires_in": 1, "refresh_token": "refresh-1"})
		case "refresh_token":
			if r.Form.Get("refresh_token") != f.refresh {
				w.WriteHeader(400)
				writeJSON(w, map[string]string{"error": "invalid_grant"})
				return
			}
			f.refreshes++
			f.access["access-2"], f.refresh = true, "refresh-2"
			writeJSON(w, map[string]any{"access_token": "access-2", "token_type": "Bearer", "expires_in": 3600, "refresh_token": "refresh-2"})
		default:
			w.WriteHeader(400)
		}
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		ok := f.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		f.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base()+`/.well-known/oauth-protected-resource/mcp"`)
			w.WriteHeader(401)
			return
		}
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-26", "serverInfo": map[string]string{"name": "oauth-fixture", "version": "1"}, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "whoami", "inputSchema": map[string]any{"type": "object"}}}}
		}
		writeJSON(w, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// End to end: Settings sign-in via native `pi mcp login` into BotsTeam's private
// store, a later Run-equivalent probe uses (and refreshes) those tokens without
// a browser, sign-out makes the probe report "sign-in required".
func TestMCPOAuthSignInPrivateStoreRefreshAndSignOut(t *testing.T) {
	pi := piruntime.ResolvePiPath()
	if _, err := os.Stat(pi); err != nil {
		t.Skip("standalone Pi unavailable")
	}
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	f := newOAuthFixture(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	bin := filepath.Join(dir, "bin")
	_ = os.MkdirAll(home, 0700)
	_ = os.MkdirAll(bin, 0700)
	opened := filepath.Join(dir, "opened-url")
	// Fake system browser: record the authorization URL; the test "approves" it.
	for _, name := range []string{"open", "xdg-open"} {
		_ = os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nprintf '%s' \"$1\" > '"+opened+"'\n"), 0700)
	}
	manager, err := mcpconfig.New(filepath.Join(dir, "data", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = manager.SaveGlobal(0, []mcpconfig.Server{{ID: "oauth_fixture", Type: "http", Enabled: true, URL: f.srv.URL + "/mcp", Timeout: 5}}); err != nil {
		t.Fatal(err)
	}
	probe := func() piruntime.MCPProbeServer {
		t.Helper()
		snapshot, _, err := manager.SnapshotGlobal("", "oauth_fixture", 1)
		if err != nil || !strings.Contains(string(snapshot), "botsteamOAuthStore") {
			t.Fatalf("snapshot %s %v", snapshot, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		result, err := piruntime.ProbeMCP(ctx, pi, extension, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		return result.Servers[0]
	}
	if s := probe(); s.State != "unavailable" || !s.NeedsSignIn || !strings.Contains(s.Reason, "Sign-in required") {
		t.Fatalf("before sign-in: %+v", s)
	}
	if _, err := os.Stat(opened); !os.IsNotExist(err) {
		t.Fatal("probe opened a browser")
	}
	_, entry, err := manager.SignInTarget("global", "", "oauth_fixture", 1)
	if err != nil || manager.EnsureOAuthStore() != nil {
		t.Fatal(err)
	}
	approved := make(chan error, 1)
	go func() {
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			raw, err := os.ReadFile(opened)
			if err != nil || len(raw) == 0 {
				continue
			}
			response, err := http.Get(string(raw)) // follows the redirect to Pi's loopback callback
			if err == nil {
				response.Body.Close()
			}
			approved <- err
			return
		}
		approved <- os.ErrDeadlineExceeded
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	err = piruntime.MCPSignIn(ctx, pi, manager.OAuthDir(), "oauth_fixture", entry, 30*time.Second, map[string]string{"PATH": bin + ":" + os.Getenv("PATH"), "HOME": home})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-approved; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(manager.OAuthDir(), "mcp.json")); !os.IsNotExist(err) {
		t.Fatal("temporary sign-in config left behind")
	}
	st, err := os.Stat(manager.OAuthStorePath())
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("token store %v %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".pi")); !os.IsNotExist(err) {
		t.Fatal("sign-in wrote under ~/.pi")
	}
	global, _ := manager.GetGlobal()
	if ids := manager.SignedIn(global.Servers); len(ids) != 1 {
		t.Fatalf("signed in: %v", ids)
	}
	_ = os.Remove(opened)
	if s := probe(); s.State != "connected" || strings.Join(s.Tools, ",") != "whoami" {
		t.Fatalf("after sign-in: %+v", s)
	}
	raw, _ := os.ReadFile(manager.OAuthStorePath())
	f.mu.Lock()
	refreshes := f.refreshes
	f.mu.Unlock()
	if refreshes != 1 || !strings.Contains(string(raw), "refresh-2") {
		t.Fatalf("run did not refresh into the private store (refreshes=%d)", refreshes)
	}
	if _, err := os.Stat(opened); !os.IsNotExist(err) {
		t.Fatal("run-equivalent probe opened a browser")
	}
	if removed, err := manager.SignOut("oauth_fixture", f.srv.URL+"/mcp"); err != nil || !removed {
		t.Fatalf("sign out %v %v", removed, err)
	}
	f.mu.Lock()
	f.access = map[string]bool{} // server revokes too
	f.mu.Unlock()
	if s := probe(); s.State != "unavailable" || !s.NeedsSignIn {
		t.Fatalf("after sign-out: %+v", s)
	}
}
