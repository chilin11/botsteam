package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"botsteam/internal/remoteaccess"
)

// Public-address check: the computer fetches its own saved HTTPS address and
// expects the request to come back through the user's tunnel / reverse proxy
// to this very process. It works for any proxy (cloudflared, Caddy, nginx,
// Tailscale Serve…) and names the one setting that is wrong, without BotsTeam
// managing or reading the proxy configuration.

const probeHeader = "X-Botsteam-Probe"

// publicCheckTransport is replaced in tests; nil uses a clone of the default.
var publicCheckTransport http.RoundTripper

type publicCheckResult struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason"`           // ok or a stable code the UI explains
	Status int    `json:"status,omitempty"` // HTTP status seen, when any
	URL    string `json:"url"`
	Millis int64  `json:"ms"`
}

func (s *Server) handleRemoteCheck(w http.ResponseWriter, r *http.Request) {
	m := s.services.RemoteAccess
	if m == nil {
		writeError(w, 503, "remote access settings unavailable")
		return
	}
	origin := m.View().PublicURL
	if origin == "" {
		writeError(w, 409, "save an HTTPS address first")
		return
	}
	nonce := m.BeginProbe()
	defer m.EndProbe(nonce)
	ctx, cancel := context.WithTimeout(r.Context(), remoteaccess.ProbeLifetime-5*time.Second)
	defer cancel()
	started := time.Now()
	result := checkPublicAddress(ctx, origin, nonce)
	result.URL, result.Millis = origin, time.Since(started).Milliseconds()
	writeJSON(w, 200, result)
}

func checkPublicAddress(ctx context.Context, origin, nonce string) publicCheckResult {
	transport := publicCheckTransport
	if transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/remote-access/probe", nil)
	if err != nil {
		return publicCheckResult{Reason: "network"}
	}
	req.Header.Set(probeHeader, nonce)
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return publicCheckResult{Reason: transportReason(err)}
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
	out := publicCheckResult{Status: res.StatusCode}
	var parsed struct {
		Probe bool   `json:"botsteam_probe"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &parsed)
	switch {
	case res.StatusCode == 200 && parsed.Probe:
		out.OK, out.Reason = true, "ok"
	case res.StatusCode >= 300 && res.StatusCode < 400:
		out.Reason = "redirect"
		if location, err := url.Parse(res.Header.Get("Location")); err == nil && strings.HasSuffix(strings.ToLower(location.Hostname()), "cloudflareaccess.com") {
			out.Reason = "access_login" // a Cloudflare Access login wall in front of the App
		}
	case strings.Contains(parsed.Error, "do not rewrite the tunnel Host"):
		out.Reason = "host_rewritten"
	case strings.Contains(parsed.Error, "remote access requires HTTPS"):
		out.Reason = "missing_https_header"
	case strings.Contains(parsed.Error, "loopback or private LAN access only"):
		out.Reason = "proxy_not_private"
	case res.StatusCode == 404 && parsed.Error == "not found":
		out.Reason = "other_instance" // a BotsTeam answered, but not this one (or not in time)
	case res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504 || (res.StatusCode >= 520 && res.StatusCode <= 530):
		out.Reason = "proxy_no_backend"
	default:
		out.Reason = "not_botsteam"
	}
	return out
}

func transportReason(err error) string {
	var dns *net.DNSError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verify *tls.CertificateVerificationError
	var netErr net.Error
	switch {
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &unknownAuthority), errors.As(err, &hostname), errors.As(err, &invalid), errors.As(err, &verify):
		return "certificate"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	}
	return "network"
}
