package api

import (
	"botsteam/internal/acp"
	"botsteam/internal/browserhost"
	"botsteam/internal/computeruse"
	"botsteam/internal/engine"
	"botsteam/internal/worktree"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"botsteam/internal/mcpconfig"
	"botsteam/internal/permissions"
	"botsteam/internal/plugins"

	"botsteam/internal/remoteaccess"
)

type Services struct {
	Worktrees     *worktree.Manager
	Permissions   *permissions.Broker
	Plugins       *plugins.Manager
	DataDir       string
	MCP           *mcpconfig.Manager
	PiPath        string
	ExtensionPath string
	Computer      *computeruse.Service
	Browser       *browserhost.Host
	Remote        *RemoteService

	RemoteAccess *remoteaccess.Manager
	// ListenAddr is the backend listen address; LAN pairing needs a non-loopback bind.
	ListenAddr string
	// Antigravity runs Google's official agy over ACP for single-Bot chats; nil disables it.
	Antigravity *acp.Manager
	// AppBaseURL is the loopback backend origin the desktop Browser guest uses
	// (BrowserPreview's /preview/ host). Empty keeps ACP Runs on agy's headless browser.
	AppBaseURL string
	// AppVersion / AppBuild identify the running build (shown in Settings and on the phone).
	AppVersion, AppBuild string
}

func (s *Server) ConfigureServices(services Services) {
	if services.Browser == nil {
		services.Browser = s.services.Browser
	}
	if services.Remote != nil {
		services.Remote.autoReconnect = func(ctx context.Context, authority string) error { return s.reconnectAuthority(ctx, authority, false) }
	}
	s.services = services
}

type securityState struct {
	token, session, csrf, preview string
}

func secret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func newSecurityState() *securityState {
	return &securityState{token: secret(), session: secret(), csrf: secret(), preview: secret()}
}

// LoginToken is for the local startup URL fragment. Never put it in logs/events/prompts.
func (s *Server) LoginToken() string { return s.security.token }
func equal(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func localHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	return h == "localhost" || (net.ParseIP(h) != nil && net.ParseIP(h).IsLoopback())
}
func (s *Server) serveSecure(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-src 'self' http: https:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("Cache-Control", "no-store")
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	peer := net.ParseIP(remote)
	// Tailscale peers (100.64/10) count as private like the LAN hosts accepted
	// by remoteaccess.IsLANHost; public addresses never reach the workbench.
	if err != nil || peer == nil || (!peer.IsLoopback() && !remoteaccess.PrivatePeer(peer)) {
		writeError(w, 403, "loopback or private LAN access only")
		return
	}
	// Host and proxy headers alone must never let a LAN peer bootstrap a local
	// session or reach the private runtime/desktop-host identities.
	local := peer.IsLoopback() && localHost(r.Host) && !proxiedRequest(r)
	if local && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/preview/") {
		s.handlePreviewAsset(w, r)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host != r.Host || (u.Scheme != "http" && u.Scheme != "https") {
			writeError(w, 403, "cross-origin request denied")
			return
		}
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" && (local || !remoteLoginNavigation(r)) {
		writeError(w, 403, "cross-site request denied")
		return
	}
	if !local {
		s.serveRemote(w, r)
		return
	}
	// The Electron main bridge is a separate trust domain: never accept UI
	// cookies/login tokens or model run identities here. Keep origin/loopback
	// checks above it; do not widen authentication for any other API.
	if strings.HasPrefix(r.URL.Path, "/api/browser-host/") || strings.HasPrefix(r.URL.Path, "/api/credential-host/") {
		auth := r.Header.Get("Authorization")
		if len(r.Header.Values("Authorization")) != 1 || !strings.HasPrefix(auth, "Bearer ") || !s.services.Browser.Authenticate(strings.TrimPrefix(auth, "Bearer ")) {
			writeError(w, 401, "dedicated Browser host identity required")
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, browserhost.MaxResultBytes+(8<<10))
		}
		s.mux.ServeHTTP(w, r)
		return
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, requestBodyLimit(r))
	}
	if strings.HasPrefix(r.URL.Path, "/api/runtime/") {
		if s.services.Permissions == nil {
			writeError(w, 503, "runtime bridge unavailable")
			return
		}
		run, err := s.services.Permissions.Lookup(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil {
			writeError(w, 401, "invalid or expired run identity")
			return
		}
		s.serveRuntime(w, r, run)
		return
	}
	if r.URL.Path == "/api/session" && (r.Method == http.MethodPost || r.Method == http.MethodGet) {
		if r.Method == http.MethodPost && r.Body != nil {
			var req struct {
				Token string `json:"token"`
			}
			_ = decode(r, &req)
			if req.Token != "" && !equal(req.Token, s.security.token) {
				writeError(w, 401, "invalid login token")
				return
			}
		}
		http.SetCookie(w, &http.Cookie{Name: "botsteam_session", Value: s.security.session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil})
		writeJSON(w, 200, map[string]string{"csrf": s.security.csrf})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/health" {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		bearerOK := equal(bearer, s.security.token)
		cookie, cookieErr := r.Cookie("botsteam_session")
		cookieOK := cookieErr == nil && equal(cookie.Value, s.security.session)
		if !bearerOK && !cookieOK {
			writeError(w, 401, "login required")
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" && !bearerOK && !equal(r.Header.Get("X-Botsteam-CSRF"), s.security.csrf) {
			writeError(w, 403, "CSRF token required")
			return
		}
		if r.URL.Path == notificationPresencePath {
			principal := "local-session"
			if bearerOK {
				principal = "local-bearer"
			}
			r = r.WithContext(context.WithValue(r.Context(), notificationAuthKey{}, notificationAuth{principal: principal, desktop: true}))
		}
	}
	// Local authenticated workbench requests may originate interactive ACP tasks.
	r = r.WithContext(engine.InteractiveWorkbenchRequest(r.Context()))
	s.serveWorkbench(w, r)
}
func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
