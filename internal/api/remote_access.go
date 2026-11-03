package api

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"botsteam/internal/remoteaccess"
)

// Cross-site links may open the remote login document, never an API or write.
func remoteLoginNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet || r.Header.Get("Sec-Fetch-Mode") != "navigate" || r.Header.Get("Sec-Fetch-Dest") != "document" {
		return false
	}
	switch r.URL.Path {
	case "/", "/index.html", "/remote-login.html":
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
		Enabled   *bool   `json:"enabled"`
		Revision  uint64  `json:"revision"`
		PublicURL *string `json:"public_url"`
	}
	if decode(r, &req) != nil || (r.Method == http.MethodPut && req.Enabled == nil && req.PublicURL == nil) || (r.Method == http.MethodPost && (req.Enabled != nil || req.PublicURL != nil)) {
		writeError(w, 400, "expected current revision and enabled/public_url (PUT), or revision only (rotate)")
		return
	}
	view, err := m.Configure(req.Revision, req.Enabled, req.PublicURL, r.Method == http.MethodPost)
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

func remoteCookie(value string, expires time.Time, maxAge int) *http.Cookie {
	return &http.Cookie{Name: remoteCookieName, Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: maxAge}
}

func (s *Server) serveRemote(w http.ResponseWriter, r *http.Request) {
	m := s.services.RemoteAccess
	if m == nil || !m.View().Enabled {
		writeError(w, 403, "remote access is disabled; enable it in the local App settings")
		return
	}
	// Failing closed here also catches an unsafe cloudflared httpHostHeader.
	if localHost(r.Host) || strings.ContainsAny(r.Host, " /\\@\t\r\n") || r.Host == "" {
		writeError(w, 403, "remote requests require a public Host; do not rewrite the tunnel Host to localhost")
		return
	}
	// A LAN reverse proxy may terminate TLS, but direct cleartext clients must
	// not send the Token or establish an insecure remote Cookie.
	if proto := r.Header.Get("X-Forwarded-Proto"); (proto != "" && proto != "https") || (r.TLS == nil && proto != "https") {
		writeError(w, 403, "remote access requires HTTPS")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "https://"+r.Host {
		writeError(w, 403, "remote access requires a same-origin HTTPS request")
		return
	}
	clean := path.Clean(r.URL.Path)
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
		cookie, identity, err := m.Login(r.Host, req.Token)
		if errors.Is(err, remoteaccess.ErrRateLimited) {
			w.Header().Set("Retry-After", "60")
			writeError(w, 429, err.Error())
			return
		}
		if err != nil {
			writeError(w, 401, "invalid remote Token")
			return
		}
		http.SetCookie(w, remoteCookie(cookie, identity.Expires, int(remoteaccess.SessionLifetime.Seconds())))
		writeJSON(w, 200, map[string]any{"csrf": identity.CSRF, "remote": true})
		return
	}
	// Internal engine/host identities and local Token management never cross the
	// public boundary, including cleaned-path aliases that ServeMux redirects.
	for _, prefix := range []string{"/api/runtime", "/api/browser-host", "/api/credential-host", "/api/remote-access"} {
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
	if values := r.Header.Values("Authorization"); len(values) == 1 && strings.HasPrefix(values[0], "Bearer ") {
		bearer = strings.TrimPrefix(values[0], "Bearer ")
	}
	identity, authenticated := m.Authenticate(r.Host, cookie, bearer)
	loginAsset := clean == r.URL.Path && (clean == "/remote-login.html" || clean == "/remote-login.js" || clean == "/remote-access.css")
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
		writeJSON(w, 200, map[string]any{"csrf": identity.CSRF, "remote": true})
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" && !identity.Bearer && !equal(r.Header.Get("X-Botsteam-CSRF"), identity.CSRF) {
		writeError(w, 403, "CSRF token required")
		return
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	}
	if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/preview/") {
		s.handlePreviewAsset(w, r)
		return
	}
	if clean == "/api/events" {
		// Revoke already-open SSE connections on disable/reset, not just their
		// next reconnect. Cookie sessions also stop at their signed expiry.
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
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
			case <-expired:
				cancel()
			case <-ctx.Done():
			}
		}()
		r = r.WithContext(ctx)
	}
	s.mux.ServeHTTP(w, r)
}
