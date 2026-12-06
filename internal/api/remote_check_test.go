package api_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/api"
)

// proxy simulates whatever sits between the public HTTPS address and the
// backend: it turns the check's outgoing request into what the backend sees.
type proxy func(r *http.Request) (*http.Response, error)

func (p proxy) RoundTrip(r *http.Request) (*http.Response, error) { return p(r) }

// forward hands the request to target the way a reverse proxy would, with the
// peer address and headers the given proxy produces.
func forward(target http.Handler, peer, host string, headers map[string]string) proxy {
	return func(r *http.Request) (*http.Response, error) {
		in := httptest.NewRequest(r.Method, r.URL.Path, nil)
		in.RemoteAddr, in.Host = peer+":40000", host
		for k, v := range r.Header {
			in.Header[k] = v
		}
		for k, v := range headers {
			in.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		target.ServeHTTP(w, in)
		return w.Result(), nil
	}
}

func runCheck(t *testing.T, srv *api.Server, local func(string, string, *bytes.Reader) *http.Request) map[string]any {
	t.Helper()
	w := serve(srv, local("POST", "/api/remote-access/check", bytes.NewReader(nil)))
	var out map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatal("check failed", w.Code, w.Body.String())
	}
	return out
}

func TestPublicAddressCheckDiagnosesProxies(t *testing.T) {
	srv, m, localRaw := remoteFixture(t)
	local := func(method, path string, body *bytes.Reader) *http.Request { return localRaw(method, path, body) }
	if w := serve(srv, local("POST", "/api/remote-access/check", bytes.NewReader(nil))); w.Code != 409 {
		t.Fatal("check without a saved address", w.Code)
	}
	address := "https://bots.example.com"
	if _, err := m.Configure(m.View().Revision, nil, &address, false); err != nil {
		t.Fatal(err)
	}
	other, _, _ := remoteFixture(t) // another BotsTeam behind the same name
	enableRemote(t, m)
	cf := map[string]string{"X-Forwarded-Proto": "https", "CF-Connecting-IP": "203.0.113.10", "CF-Ray": "x"}
	cases := []struct {
		name   string
		via    proxy
		reason string
	}{
		{"cloudflared on this computer", forward(srv, "127.0.0.1", "bots.example.com", cf), "ok"},
		{"cloudflared / Caddy on another LAN machine", forward(srv, "192.168.1.20", "bots.example.com", map[string]string{"X-Forwarded-Proto": "https"}), "ok"},
		{"proxy on a tailnet machine", forward(srv, "100.101.102.103", "bots.example.com", map[string]string{"X-Forwarded-Proto": "https"}), "ok"},
		{"nginx default Host", forward(srv, "127.0.0.1", "127.0.0.1:8099", map[string]string{"X-Forwarded-For": "203.0.113.10"}), "host_rewritten"},
		{"httpHostHeader localhost", forward(srv, "127.0.0.1", "localhost:8099", cf), "host_rewritten"},
		{"no X-Forwarded-Proto", forward(srv, "127.0.0.1", "bots.example.com", map[string]string{"X-Forwarded-For": "203.0.113.10"}), "missing_https_header"},
		{"proxy on a public server", forward(srv, "203.0.113.5", "bots.example.com", map[string]string{"X-Forwarded-Proto": "https"}), "proxy_not_private"},
		{"a different BotsTeam", forward(other, "127.0.0.1", "bots.example.com", cf), "other_instance"},
		{"tunnel up, backend down", func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 502, Body: http.NoBody, Header: http.Header{}}, nil
		}, "proxy_no_backend"},
		{"Cloudflare Access", func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 302, Body: http.NoBody, Header: http.Header{"Location": {"https://team.cloudflareaccess.com/cdn-cgi/access/login"}}}, nil
		}, "access_login"},
		{"some other site", func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: http.NoBody, Header: http.Header{}}, nil
		}, "not_botsteam"},
		{"DNS", func(*http.Request) (*http.Response, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "bots.example.com"}
		}, "dns"},
		{"refused", func(*http.Request) (*http.Response, error) { return nil, errors.New("weird") }, "network"},
	}
	for _, c := range cases {
		restore := api.SetPublicCheckTransport(c.via)
		out := runCheck(t, srv, local)
		restore()
		if out["reason"] != c.reason || out["ok"] != (c.reason == "ok") || out["url"] != address {
			t.Errorf("%s: got %v, want %s", c.name, out, c.reason)
		}
	}

	// Works before remote access is switched on; nothing else becomes public.
	off := false
	if _, err := m.Update(m.View().Revision, &off, false); err != nil {
		t.Fatal(err)
	}
	restore := api.SetPublicCheckTransport(forward(srv, "127.0.0.1", "bots.example.com", cf))
	defer restore()
	if out := runCheck(t, srv, local); out["reason"] != "ok" {
		t.Fatal("check must work while remote access is off", out)
	}
	if w := serve(srv, remoteRequest("GET", "/api/projects", "")); w.Code != 403 {
		t.Fatal("remote API reachable while disabled", w.Code)
	}
}

func TestPublicProbeEchoesOnlyALiveOneTimeNonce(t *testing.T) {
	srv, m, _ := remoteFixture(t)
	enableRemote(t, m)
	probe := func(nonce string) int {
		r := remoteRequest("GET", "/api/remote-access/probe", "")
		r.Header.Del("Origin")
		if nonce != "" {
			r.Header.Set("X-Botsteam-Probe", nonce)
		}
		return serve(srv, r).Code
	}
	if probe("") != 404 || probe("btq_guess") != 404 {
		t.Fatal("probe answered without the live nonce")
	}
	nonce := m.BeginProbe()
	if code := probe(nonce); code != 200 {
		t.Fatal("live nonce rejected", code)
	}
	if probe(nonce) != 404 {
		t.Fatal("nonce reusable")
	}
	nonce = m.BeginProbe()
	m.EndProbe(nonce)
	if probe(nonce) != 404 {
		t.Fatal("ended check still answers")
	}
	// Cleartext LAN never counts as a working HTTPS address.
	lan := httptest.NewRequest("GET", "/api/remote-access/probe", nil)
	lan.RemoteAddr, lan.Host = "192.168.1.30:5000", "192.168.1.10:8099"
	if _, err := m.ConfigureLAN(m.View().Revision, true); err != nil {
		t.Fatal(err)
	}
	lan.Header.Set("X-Botsteam-Probe", m.BeginProbe())
	if w := serve(srv, lan); w.Code != 404 {
		t.Fatal("probe answered over cleartext LAN", w.Code)
	}
	for _, method := range []string{"POST", "DELETE"} {
		r := remoteRequest(method, "/api/remote-access/probe", "")
		r.Header.Set("X-Botsteam-Probe", m.BeginProbe())
		if w := serve(srv, r); w.Code == 200 || strings.Contains(w.Body.String(), "botsteam_probe") {
			t.Fatal("probe answered", method)
		}
	}
	// The check itself stays local-only.
	if w := serve(srv, remoteRequest("POST", "/api/remote-access/check", "")); w.Code != 403 {
		t.Fatal("remote caller reached the check", w.Code)
	}
}

func TestTailnetPeerReachesDirectLAN(t *testing.T) {
	srv, m, _ := remoteFixture(t)
	enableRemote(t, m)
	if _, err := m.ConfigureLAN(m.View().Revision, true); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/api/session", nil)
	r.RemoteAddr, r.Host = "100.101.102.104:5000", "100.101.102.103:8099"
	if w := serve(srv, r); w.Code != 401 { // reaches remote sign-in instead of the "LAN only" refusal
		t.Fatal("tailnet phone refused before sign-in", w.Code, w.Body.String())
	}
	r = httptest.NewRequest("GET", "/api/session", nil)
	r.RemoteAddr, r.Host = "203.0.113.5:5000", "100.101.102.103:8099"
	if w := serve(srv, r); w.Code != 403 {
		t.Fatal("public peer accepted", w.Code)
	}
}
