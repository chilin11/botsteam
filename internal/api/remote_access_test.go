package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/remoteaccess"
)

func remoteFixture(t *testing.T) (*api.Server, *remoteaccess.Manager, func(string, string, io.Reader) *http.Request) {
	t.Helper()
	srv, db, local := setupTestServer(t)
	t.Cleanup(func() { db.Close() })
	m, err := remoteaccess.New(filepath.Join(t.TempDir(), "remote-access.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{RemoteAccess: m})
	return srv, m, local
}
func remoteRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:12345"
	r.Host = "bots.example.com"
	r.Header.Set("Origin", "https://bots.example.com")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("CF-Connecting-IP", "203.0.113.10")
	r.Header.Set("Content-Type", "application/json")
	return r
}
func serve(s *api.Server, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}
func enableRemote(t *testing.T, m *remoteaccess.Manager) remoteaccess.Config {
	t.Helper()
	on := true
	view, err := m.Update(m.View().Revision, &on, false)
	if err != nil {
		t.Fatal(err)
	}
	return view
}
func loginRemote(t *testing.T, s *api.Server, token string) (*http.Cookie, string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"token": token})
	w := serve(s, remoteRequest("POST", "/api/remote-access/login", string(raw)))
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "botsteam_remote_session" || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].MaxAge <= 0 {
		t.Fatal("unsafe remote cookie")
	}
	var result struct {
		CSRF   string `json:"csrf"`
		Remote bool   `json:"remote"`
	}
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.CSRF == "" || !result.Remote {
		t.Fatal("missing remote identity")
	}
	if strings.Contains(w.Body.String(), token) {
		t.Fatal("Token leaked in login response")
	}
	return cookies[0], result.CSRF
}

func TestRemoteAccessLocalUnchangedAndProxyCannotBootstrap(t *testing.T) {
	srv, m, local := remoteFixture(t)
	r := local("POST", "/api/session", nil)
	r.Header.Del("Authorization")
	w := serve(srv, r)
	if w.Code != 200 {
		t.Fatal("local seamless login broken")
	}
	localCookies := w.Result().Cookies()
	if w = serve(srv, remoteRequest("GET", "/api/session", "")); w.Code != 403 {
		t.Fatal("remote default must be disabled")
	}
	view := enableRemote(t, m)
	for _, method := range []string{"GET", "POST"} {
		r = remoteRequest(method, "/api/session", "")
		r.AddCookie(localCookies[0])
		r.Header.Set("Authorization", "Bearer "+srv.LoginToken())
		if w = serve(srv, r); w.Code != 401 {
			t.Fatal("local credentials bootstrapped remote", w.Code)
		}
	}
	for _, header := range []string{"Via", "Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "CF-Connecting-IP", "CF-Ray"} {
		r = local("POST", "/api/session", nil)
		r.Header.Del("Authorization")
		r.Header.Set(header, "proxy")
		if w = serve(srv, r); w.Code != 403 {
			t.Fatalf("proxy %s with local Host bypassed local boundary", header)
		}
	}
	r = remoteRequest("GET", "/api/status", "")
	r.RemoteAddr = "203.0.113.10:9999"
	r.Header.Set("Authorization", "Bearer "+view.Token)
	if w = serve(srv, r); w.Code != 403 {
		t.Fatal("non-loopback transport was admitted")
	}
}

func TestRemoteAccessAuthenticationCSRFAndLocalOnlyRoutes(t *testing.T) {
	srv, m, _ := remoteFixture(t)
	view := enableRemote(t, m)
	if w := serve(srv, remoteRequest("POST", "/api/remote-access/login", `{"token":"wrong"}`)); w.Code != 401 || len(w.Result().Cookies()) != 0 {
		t.Fatal("wrong Token accepted")
	}
	cookie, csrf := loginRemote(t, srv, view.Token)
	for _, endpoint := range []string{"/api/status", "/api/projects", "/api/employees", "/api/conversations?project_id=proj_botsteam", "/api/session"} {
		r := remoteRequest("GET", endpoint, "")
		r.AddCookie(cookie)
		if w := serve(srv, r); w.Code != 200 {
			t.Fatalf("shared route %s: %d %s", endpoint, w.Code, w.Body.String())
		}
	}
	for _, endpoint := range []string{"/api/antigravity", "/api/antigravity/refresh", "/api/x/../antigravity/login", "/api/remote-access", "/api/remote-access/rotate", "/api/runtime/questions", "/api/browser-host/poll", "/api/x/../remote-access", "/api//runtime/questions", "/api/computer-use/permissions", "/api/x/../computer-use/permissions", "/api/web-search/settings", "/api/x/../web-search/settings"} {
		r := remoteRequest("GET", endpoint, "")
		r.AddCookie(cookie)
		r.Header.Set("Authorization", "Bearer "+view.Token)
		w := serve(srv, r)
		if w.Code != 403 || strings.Contains(w.Body.String(), view.Token) {
			t.Fatalf("local-only route exposed: %s %d", endpoint, w.Code)
		}
	}
	body := `{"employee_id":"bot_leader"}`
	r := remoteRequest("POST", "/api/direct", body)
	r.AddCookie(cookie)
	if w := serve(srv, r); w.Code != 403 {
		t.Fatal("cookie mutation without CSRF accepted")
	}
	r = remoteRequest("POST", "/api/direct", body)
	r.AddCookie(cookie)
	r.Header.Set("X-Botsteam-CSRF", csrf)
	if w := serve(srv, r); w.Code != 200 {
		t.Fatalf("CSRF-authenticated mutation failed: %d %s", w.Code, w.Body.String())
	}
	r = remoteRequest("GET", "/api/status", "")
	r.AddCookie(cookie)
	r.Header.Set("Origin", "https://evil.example")
	if w := serve(srv, r); w.Code != 403 {
		t.Fatal("cross origin accepted")
	}
	r = remoteRequest("GET", "/api/status", "")
	r.Header.Set("Authorization", "Bearer "+view.Token)
	if w := serve(srv, r); w.Code != 200 {
		t.Fatal("remote bearer failed")
	}
}

func TestRemoteAccessLocalManagementAndRotation(t *testing.T) {
	srv, m, local := remoteFixture(t)
	before := m.View()
	w := serve(srv, local("GET", "/api/remote-access", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), before.Token) {
		t.Fatal("local Token is not readable")
	}
	raw, _ := json.Marshal(map[string]any{"revision": before.Revision, "enabled": true})
	w = serve(srv, local("PUT", "/api/remote-access", bytes.NewReader(raw)))
	if w.Code != 200 {
		t.Fatal("local enable failed", w.Body.String())
	}
	cookie, _ := loginRemote(t, srv, before.Token)
	raw, _ = json.Marshal(map[string]any{"revision": m.View().Revision})
	w = serve(srv, local("POST", "/api/remote-access/rotate", bytes.NewReader(raw)))
	if w.Code != 200 || m.View().Token == before.Token {
		t.Fatal("local reset failed")
	}
	r := remoteRequest("GET", "/api/status", "")
	r.AddCookie(cookie)
	if w = serve(srv, r); w.Code != 401 {
		t.Fatal("old cookie survived reset")
	}
	if w = serve(srv, local("POST", "/api/remote-access/rotate", bytes.NewReader(raw))); w.Code != 409 {
		t.Fatal("stale reset accepted")
	}
	// The local settings routes still require the existing local CSRF contract.
	r = local("POST", "/api/session", nil)
	r.Header.Del("Authorization")
	cookies := serve(srv, r).Result().Cookies()
	r = local("PUT", "/api/remote-access", bytes.NewReader(raw))
	r.Header.Del("Authorization")
	r.AddCookie(cookies[0])
	if w = serve(srv, r); w.Code != 403 {
		t.Fatal("local setting mutation bypassed CSRF")
	}
}

type streamRecorder struct {
	*httptest.ResponseRecorder
	ready chan struct{}
}

func (w *streamRecorder) Flush() {
	w.ResponseRecorder.Flush()
	select {
	case w.ready <- struct{}{}:
	default:
	}
}
func TestRemoteAccessSSERevokedOnReset(t *testing.T) {
	srv, m, local := remoteFixture(t)
	view := enableRemote(t, m)
	// Resolve a real directoryless project without starting Pi or calling a model.
	w := serve(srv, local("POST", "/api/direct", strings.NewReader(`{"employee_id":"bot_leader"}`)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var direct struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(w.Body.Bytes(), &direct) != nil || direct.ID == "" {
		t.Fatal("missing project", w.Body.String())
	}
	cookie, _ := loginRemote(t, srv, view.Token)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r := remoteRequest("GET", "/api/events?project_id="+direct.ID, "").WithContext(ctx)
	r.AddCookie(cookie)
	recorder := &streamRecorder{ResponseRecorder: httptest.NewRecorder(), ready: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() { srv.ServeHTTP(recorder, r); close(done) }()
	select {
	case <-recorder.ready:
	case <-done:
		t.Fatal("stream did not open")
	case <-ctx.Done():
		t.Fatal("stream did not flush")
	}
	if _, err := m.Update(view.Revision, nil, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reset did not disconnect SSE")
	}
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), "stream_ready") {
		t.Fatal("SSE replay checkpoint missing")
	}
}

func TestRemoteAccessViaCannotReadLocalTokenEvenWhenDisabled(t *testing.T) {
	srv, m, local := remoteFixture(t)
	login := local("POST", "/api/session", nil)
	login.Header.Del("Authorization")
	cookie := serve(srv, login).Result().Cookies()[0]
	for _, endpoint := range []string{"/api/session", "/api/remote-access"} {
		r := local("GET", endpoint, nil)
		r.AddCookie(cookie)
		r.Header.Set("Via", "1.1 test-proxy")
		w := serve(srv, r)
		if w.Code != 403 || strings.Contains(w.Body.String(), m.View().Token) {
			t.Fatalf("Via-only request reached local route: %s %d", endpoint, w.Code)
		}
	}
}

func TestRemoteAccessCrossSiteNavigationOnlyAdmitsLogin(t *testing.T) {
	srv, m, local := remoteFixture(t)
	enableRemote(t, m)
	for _, endpoint := range []string{"/", "/index.html", "/remote-login.html", "/api/session", "/api/status", "/api/remote-access"} {
		r := remoteRequest("GET", endpoint, "")
		r.Header.Del("Origin") // Real top-level link navigations do not carry Origin.
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
		r.Header.Set("Sec-Fetch-Dest", "document")
		w := serve(srv, r)
		if strings.HasPrefix(endpoint, "/api/") {
			if w.Code != 403 {
				t.Fatalf("cross-site API admitted: %s %d", endpoint, w.Code)
			}
		} else if endpoint == "/remote-login.html" {
			// This fixture only embeds index.html; the login asset is intentionally 404, not forbidden.
			if w.Code != 404 {
				t.Fatalf("cross-site login navigation rejected: %d", w.Code)
			}
		} else if w.Code != 303 || w.Header().Get("Location") != "/remote-login.html" {
			t.Fatalf("cross-site root did not reach login: %s %d", endpoint, w.Code)
		}
	}
	r := local("GET", "/", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	r.Header.Set("Sec-Fetch-Dest", "document")
	if w := serve(srv, r); w.Code != 403 {
		t.Fatal("local cross-site boundary changed")
	}
}

func TestRemoteAccessLANUsesRemoteAuthentication(t *testing.T) {
	srv, m, local := remoteFixture(t)
	for _, peer := range []string{"192.168.1.10:12345", "10.0.0.10:12345", "172.16.1.10:12345", "[fd00::10]:12345"} {
		r := remoteRequest("GET", "/api/status", "")
		r.RemoteAddr = peer
		if w := serve(srv, r); w.Code != 403 {
			t.Fatalf("disabled LAN access admitted: %s %d", peer, w.Code)
		}
	}
	view := enableRemote(t, m)
	for _, peer := range []string{"192.168.1.10:12345", "10.0.0.10:12345", "172.16.1.10:12345", "[fd00::10]:12345"} {
		r := remoteRequest("GET", "/api/session", "")
		r.RemoteAddr = peer
		if w := serve(srv, r); w.Code != 401 {
			t.Fatalf("LAN bootstrapped without Token: %s %d", peer, w.Code)
		}
		raw, _ := json.Marshal(map[string]string{"token": view.Token})
		r = remoteRequest("POST", "/api/remote-access/login", string(raw))
		r.RemoteAddr = peer
		w := serve(srv, r)
		if w.Code != 200 || len(w.Result().Cookies()) != 1 || !w.Result().Cookies()[0].Secure {
			t.Fatalf("LAN proxy Token login: %s %d %s", peer, w.Code, w.Body.String())
		}
		r = remoteRequest("GET", "/api/status", "")
		r.RemoteAddr = peer
		r.AddCookie(w.Result().Cookies()[0])
		if w := serve(srv, r); w.Code != 200 {
			t.Fatalf("LAN authenticated status: %s %d", peer, w.Code)
		}
		for _, endpoint := range []string{"/api/session", "/api/remote-access", "/api/runtime/questions", "/api/browser-host/poll"} {
			// Forged loopback Host, valid local credentials and no proxy evidence
			// still cannot turn a LAN transport into a local desktop identity.
			r = local("GET", endpoint, nil)
			r.RemoteAddr = peer
			if w := serve(srv, r); w.Code != 403 || strings.Contains(w.Body.String(), view.Token) {
				t.Fatalf("LAN forged local Host admitted: %s %s %d", peer, endpoint, w.Code)
			}
			r = remoteRequest("GET", endpoint, "")
			r.RemoteAddr = peer
			r.Header.Set("Authorization", "Bearer "+view.Token)
			want := 403
			if endpoint == "/api/session" {
				want = 200
			}
			if w := serve(srv, r); w.Code != want {
				t.Fatalf("LAN internal identity boundary: %s %s %d", peer, endpoint, w.Code)
			}
		}
	}
}

func TestRemoteAccessLANRejectsCleartextLogin(t *testing.T) {
	srv, m, _ := remoteFixture(t)
	view := enableRemote(t, m)
	raw, _ := json.Marshal(map[string]string{"token": view.Token})
	for _, origin := range []string{"", "http://bots.example.com"} {
		r := remoteRequest("POST", "/api/remote-access/login", string(raw))
		r.RemoteAddr = "192.168.1.10:12345"
		r.Header.Del("X-Forwarded-Proto")
		r.Header.Set("Origin", origin)
		w := serve(srv, r)
		if w.Code != 403 || len(w.Result().Cookies()) != 0 {
			t.Fatalf("cleartext LAN login admitted: %d", w.Code)
		}
	}
}
