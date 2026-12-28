package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"botsteam/internal/engine"
	"botsteam/internal/remoteaccess"
)

// Cross-site links may open the remote login document, never an API or write.
func remoteLoginNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet || r.Header.Get("Sec-Fetch-Mode") != "navigate" || r.Header.Get("Sec-Fetch-Dest") != "document" {
		return false
	}
	switch r.URL.Path {
	case "/", "/index.html", "/remote-login.html", "/remote-pair.html":
		return true
	}
	return false
}

// Any proxy evidence makes a loopback connection untrusted for seamless login.
// Tunnel ingress MUST retain a public Host, never rewrite it to localhost.
func proxiedRequest(r *http.Request) bool {
	for _, name := range []string{"Via", "Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "CF-Connecting-IP", "CF-Ray", "CF-Visitor", "True-Client-IP"} {
		if len(r.Header.Values(name)) != 0 {
			return true
		}
	}
	return false
}

func (s *Server) remoteAccessRoutes() {
	s.mux.HandleFunc("GET /api/remote-access", s.handleRemoteAccess)
	s.mux.HandleFunc("PUT /api/remote-access", s.handleRemoteAccess)
	s.mux.HandleFunc("POST /api/remote-access/rotate", s.handleRemoteAccess)
	s.mux.HandleFunc("GET /api/remote-access/pairing", s.handleRemotePairing)
	s.mux.HandleFunc("POST /api/remote-access/pairing", s.handleRemotePairing)
	s.mux.HandleFunc("DELETE /api/remote-access/pairing", s.handleRemotePairing)
	s.mux.HandleFunc("POST /api/remote-access/check", s.handleRemoteCheck)
	s.mux.HandleFunc("GET /api/remote-access/devices", s.handleRemoteDevices)
	s.mux.HandleFunc("DELETE /api/remote-access/devices/{id}", s.handleRemoteDevices)
}

// Only the local security branch reaches these routes. Neither the remote
// cookie nor the remote Token is accepted as a local desktop identity.
func (s *Server) handleRemoteAccess(w http.ResponseWriter, r *http.Request) {
	m := s.services.RemoteAccess
	if m == nil {
		writeError(w, 503, "remote access settings unavailable")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, m.View())
		return
	}
	var req struct {
		Enabled    *bool   `json:"enabled"`
		Revision   uint64  `json:"revision"`
		PublicURL  *string `json:"public_url"`
		LANEnabled *bool   `json:"lan_enabled"`
	}
	if decode(r, &req) != nil || (r.Method == http.MethodPut && req.Enabled == nil && req.PublicURL == nil && req.LANEnabled == nil) || (r.Method == http.MethodPost && (req.Enabled != nil || req.PublicURL != nil || req.LANEnabled != nil)) || (req.LANEnabled != nil && (req.Enabled != nil || req.PublicURL != nil)) {
		writeError(w, 400, "expected current revision and enabled/public_url or lan_enabled alone (PUT), or revision only (rotate)")
		return
	}
	var view remoteaccess.Config
	var err error
	if req.LANEnabled != nil {
		view, err = m.ConfigureLAN(req.Revision, *req.LANEnabled)
	} else {
		view, err = m.Configure(req.Revision, req.Enabled, req.PublicURL, r.Method == http.MethodPost)
	}
	if errors.Is(err, remoteaccess.ErrConflict) {
		writeError(w, 409, err.Error())
		return
	}
	if errors.Is(err, remoteaccess.ErrInvalidPublicURL) {
		writeError(w, 400, err.Error())
		return
	}
	if err != nil {
		writeError(w, 500, "could not save remote access settings")
		return
	}
	writeJSON(w, 200, view)
}

const remoteCookieName = "botsteam_remote_session"

func remoteCookie(value string, expires time.Time, maxAge int, secure bool) *http.Cookie {
	return &http.Cookie{Name: remoteCookieName, Value: value, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: maxAge}
}

// lanDirect is a direct, cleartext request from another machine on the
// private network addressed to this computer's private IP: no TLS, no proxy
// evidence, a non-loopback private peer and an IP-literal Host (a DNS name
// would let a rebinding website pose as the computer).
func lanDirect(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	peer := net.ParseIP(host)
	return err == nil && peer != nil && !peer.IsLoopback() && r.TLS == nil && !proxiedRequest(r) && remoteaccess.IsLANHost(r.Host)
}

// Over cleartext LAN nobody may type secrets (provider keys, MCP env, SSH
// passwords): they would cross the network unencrypted. Use the computer or HTTPS.
func lanSecretWrite(method, clean string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return false
	}
	for _, prefix := range []string{"/api/providers", "/api/mcp", "/api/ssh/credentials"} {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			return true
		}
	}
	return clean == "/api/ssh/connections" || clean == "/api/ssh/profiles"
}

func (s *Server) serveRemote(w http.ResponseWriter, r *http.Request) {
	m := s.services.RemoteAccess
	clean := path.Clean(r.URL.Path)
	// The public-address check may run before remote access is switched on:
	// it passes every proxy check below and only echoes a one-time nonce.
	probe := clean == "/api/remote-access/probe" && r.URL.Path == clean && r.Method == http.MethodGet
	if m == nil || (!m.View().Enabled && !probe) {
		writeError(w, 403, "remote access is disabled; enable it in the local App settings")
		return
	}
	// Failing closed here also catches an unsafe cloudflared httpHostHeader.
	if localHost(r.Host) || strings.ContainsAny(r.Host, " /\\@\t\r\n") || r.Host == "" {
		writeError(w, 403, "remote requests require a public Host; do not rewrite the tunnel Host to localhost")
		return
	}
	// A LAN reverse proxy may terminate TLS. Direct cleartext is accepted only
	// from the private network when the user opted in to LAN access.
	lan := false
	if proto := r.Header.Get("X-Forwarded-Proto"); (proto != "" && proto != "https") || (r.TLS == nil && proto != "https") {
		if !lanDirect(r) || !m.View().LANEnabled {
			writeError(w, 403, "remote access requires HTTPS (or turn on LAN access on the computer)")
			return
		}
		lan = true
	}
	scheme := "https"
	if lan {
		scheme = "http"
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != scheme+"://"+r.Host {
		writeError(w, 403, "remote access requires a same-origin request")
		return
	}
	if probe {
		if lan || !m.MatchProbe(r.Header.Get(probeHeader)) {
			writeError(w, 404, "not found")
			return
		}
		writeJSON(w, 200, map[string]any{"botsteam_probe": true})
		return
	}
	if clean == "/api/remote-access/login" && r.URL.Path == clean {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, 405, "POST required")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		var req struct {
			Token string `json:"token"`
		}
		if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") || decode(r, &req) != nil {
			writeError(w, 400, "expected JSON with a remote Token")
			return
		}
		cookie, identity, err := m.LoginWith(r.Host, req.Token, !lan) // only paired devices over cleartext LAN
		if errors.Is(err, remoteaccess.ErrRateLimited) {
			w.Header().Set("Retry-After", "60")
			writeError(w, 429, err.Error())
			return
		}
		if err != nil {
			writeError(w, 401, "invalid remote Token")
			return
		}
		http.SetCookie(w, remoteCookie(cookie, identity.Expires, int(remoteaccess.SessionLifetime.Seconds()), !lan))
		writeJSON(w, 200, map[string]any{"csrf": identity.CSRF, "remote": true})
		return
	}
	if clean == "/api/remote-access/pair" && r.URL.Path == clean {
		s.redeemRemotePairing(w, r, m)
		return
	}
	// Internal engine/host identities and local Token management never cross the
	// public boundary, including cleaned-path aliases that ServeMux redirects.
	for _, prefix := range []string{"/api/runtime", "/api/browser-host", "/api/credential-host", "/api/remote-access", "/api/computer-use", "/api/antigravity", "/api/web-search", "/api/workbuddy", "/api/storage"} {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			writeError(w, 403, "local-only endpoint")
			return
		}
	}
	cookie := ""
	if c, err := r.Cookie(remoteCookieName); err == nil {
		cookie = c.Value
	}
	bearer := ""
	if values := r.Header.Values("Authorization"); !lan && len(values) == 1 && strings.HasPrefix(values[0], "Bearer ") {
		bearer = strings.TrimPrefix(values[0], "Bearer ")
	}
	identity, authenticated := m.Authenticate(r.Host, cookie, bearer)
	loginAsset := clean == r.URL.Path && (clean == "/remote-login.html" || clean == "/remote-login.js" || clean == "/remote-access.css" || clean == "/remote-pair.html" || clean == "/remote-pair.js")
	if !authenticated {
		if loginAsset && (r.Method == "GET" || r.Method == "HEAD") {
			s.mux.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(clean, "/api/") && (r.Method == "GET" || r.Method == "HEAD") {
			http.Redirect(w, r, "/remote-login.html", http.StatusSeeOther)
			return
		}
		writeError(w, 401, "remote login required")
		return
	}
	if clean == "/api/session" && (r.Method == "GET" || r.Method == "POST") {
		// This only reads an already authenticated identity, never creates a
		// remote session through the local no-Token bootstrap.
		s.writeSession(w, r, identity.CSRF, true)
		return
	}
	if lan && lanSecretWrite(r.Method, clean) {
		writeError(w, 403, "secrets cannot be entered over a cleartext LAN connection; use the computer or the HTTPS address")
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" && !identity.Bearer && !equal(r.Header.Get("X-Botsteam-CSRF"), identity.CSRF) {
		writeError(w, 403, "CSRF token required")
		return
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, requestBodyLimit(r))
	}
	if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/preview/") {
		s.handlePreviewAsset(w, r)
		return
	}
	if strings.HasSuffix(clean, "/plan/decision") {
		r = r.WithContext(context.WithValue(r.Context(), planRemoteKey{}, !identity.Bearer && identity.CSRF != "" && equal(r.Header.Get("X-Botsteam-CSRF"), identity.CSRF)))
	}
	if clean == notificationPresencePath {
		var lanOff <-chan struct{}
		if lan {
			lanOff = m.LANChanged()
		}
		r = r.WithContext(context.WithValue(r.Context(), notificationAuthKey{}, remoteNotificationAuth(identity, lanOff)))
	}
	if clean == "/api/side-chat" || strings.HasPrefix(clean, "/api/side-chat/") {
		principal := remoteNotificationAuth(identity, nil).principal
		if identity.Bearer {
			principal += ":" + fileVersion([]byte(bearer))
		}
		r = r.WithContext(context.WithValue(r.Context(), sideChatRemoteKey{}, principal))
	}
	if clean == "/api/events" || clean == "/api/mobile/events" || clean == "/api/side-chat" && r.Method == http.MethodPost {
		// Revoke already-open SSE connections on disable/reset, not just their
		// next reconnect. Cookie sessions also stop at their signed expiry.
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		var lanOff <-chan struct{}
		if lan {
			lanOff = m.LANChanged() // switching LAN access ends cleartext streams at once
			if !m.View().LANEnabled {
				writeError(w, 403, "LAN access disabled")
				return
			}
		}
		go func() {
			var expired <-chan time.Time
			if !identity.Expires.IsZero() {
				timer := time.NewTimer(time.Until(identity.Expires))
				defer timer.Stop()
				expired = timer.C
			}
			select {
			case <-identity.Changed:
				cancel()
			case <-identity.Revoked: // nil for shared-Token sessions
				cancel()
			case <-lanOff:
				cancel()
			case <-expired:
				cancel()
			case <-ctx.Done():
			}
		}()
		r = r.WithContext(ctx)
	}
	// The phone and web workbench use a signed session cookie. This marks
	// user-submitted work after TLS/LAN and CSRF checks, not a raw API bearer.
	// Runtime and Antigravity management routes remain local-only above.
	if !identity.Bearer {
		r = r.WithContext(engine.InteractiveWorkbenchRequest(r.Context()))
	}
	s.serveWorkbench(w, r)
}
