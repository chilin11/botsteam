package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/acp"
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

// Antigravity (Settings → Providers → Antigravity): Google's official agy runs
// as an ACP agent for single-Bot chats. BotsTeam installs the official binary,
// starts agy's own sign-in and reads agy's model list and subscription quota;
// it never parses tokens or calls Google APIs itself (internal/acp).

func (s *Server) registerAntigravityRoutes() {
	s.mux.HandleFunc("GET /api/antigravity", s.handleAntigravityStatus)
	s.mux.HandleFunc("POST /api/antigravity/isolation/check", s.handleAntigravityIsolationCheck)
	s.mux.HandleFunc("POST /api/antigravity/consent", s.handleAntigravityConsent)
	s.mux.HandleFunc("POST /api/antigravity/accounts", s.handleAntigravityCreateAccount)
	s.mux.HandleFunc("POST /api/antigravity/accounts/select", s.handleAntigravitySelectAccount)
	s.mux.HandleFunc("POST /api/antigravity/accounts/new", s.handleAntigravityNewAccount)
	s.mux.HandleFunc("POST /api/antigravity/accounts/delete", s.handleAntigravityDeleteAccount)
	s.mux.HandleFunc("POST /api/antigravity/rotation", s.handleAntigravityRotation)
	s.mux.HandleFunc("POST /api/antigravity/install", s.handleAntigravityInstall)
	s.mux.HandleFunc("POST /api/antigravity/uninstall", s.handleAntigravityUninstall)
	s.mux.HandleFunc("POST /api/antigravity/login", s.handleAntigravityLogin)
	s.mux.HandleFunc("POST /api/antigravity/login/cancel", s.handleAntigravityLoginCancel)
	s.mux.HandleFunc("POST /api/antigravity/refresh", s.handleAntigravityRefresh)
	s.mux.HandleFunc("POST /api/antigravity/quota", s.handleAntigravityQuota)
	s.mux.HandleFunc("POST /api/antigravity/clear-suspension", s.handleAntigravityClearSuspension)
}

func (s *Server) antigravity(w http.ResponseWriter) *acp.Manager {
	if s.services.Antigravity == nil {
		writeError(w, http.StatusServiceUnavailable, "Antigravity is not available in this build")
	}
	return s.services.Antigravity
}

// Share only this readiness bit with paired clients, not local account details.
func (s *Server) acpSSHReady(ctx context.Context) bool {
	m := s.services.Antigravity
	// The engine check covers the host platform and managed installation; the
	// account check reads only the last probe (this runs on every 3 s status poll).
	return m != nil && s.services.Remote != nil && s.engine.ACPSSHMCPAvailable(ctx) && m.AccountReady()
}

func (s *Server) handleAntigravityStatus(w http.ResponseWriter, r *http.Request) {
	if m := s.antigravity(w); m != nil {
		s.writeAntigravityStatus(w, m)
	}
}

func (s *Server) handleAntigravityIsolationCheck(w http.ResponseWriter, r *http.Request) {
	m := s.antigravity(w)
	if m == nil {
		return
	}
	snapshot, err := m.RecheckIsolation()
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.writeAntigravityStatusSnapshot(w, m, &snapshot)
}

// Resolve the same account for both its label and its status. Never label a
// probe, suspension, or login URL from another account as the active account.
func (s *Server) writeAntigravityStatus(w http.ResponseWriter, m *acp.Manager) {
	s.writeAntigravityStatusSnapshot(w, m, nil)
}

func (s *Server) writeAntigravityStatusSnapshot(w http.ResponseWriter, m *acp.Manager, isolation *acp.IsolationStatus) {
	accounts, active, err := m.AccountSummaries()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	scoped, err := m.AccountForAction(active)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	status := scoped.StatusForWorkbench(s.services.Browser.Available() && appBrowserHost(s.services.AppBaseURL) != "")
	if isolation != nil {
		status.Capabilities.IsolationStatus = *isolation
		if isolation.IsolationState != "ready" && !status.Capabilities.LocalAccountConsent {
			status.Capabilities.LocalACP = false
			status.Capabilities.SSHACP = false
			status.Capabilities.SSHReason = "Antigravity account isolation is being checked"
			status.Capabilities.BrowserPreferred = "none"
		}
	}
	scrubAntigravityLocalIdentity(&status, accounts, active)
	writeJSON(w, http.StatusOK, struct {
		acp.Status
		Accounts               []acp.AccountSummary `json:"accounts"`
		ActiveAccount          string               `json:"active_account"`
		AutoRotate             bool                 `json:"auto_rotate"`
		NativeQuota            bool                 `json:"native_quota"`
		NativeQuotaNewAccounts bool                 `json:"native_quota_new_accounts,omitempty"`
		CompatibleRuntime      string               `json:"compatible_runtime,omitempty"`
	}{status, accounts, active, m.AutoRotate(), scoped.ManagedQuota() || (active == "local" && status.Capabilities.LocalAccountConsent), m.NativeQuotaForNewAccounts(), m.CompatibleWindowsRuntimeVersion()})
}

// The account list can precede a concurrent consent revocation. Use the
// same final consent bit for the serialized capability and every local probe.
func scrubAntigravityLocalIdentity(status *acp.Status, accounts []acp.AccountSummary, active string) {
	if status.Capabilities.LocalAccount != "consent" || status.Capabilities.LocalAccountConsent {
		return
	}
	for i := range accounts {
		if accounts[i].ID == "local" {
			accounts[i].Email, accounts[i].SignedIn, accounts[i].CheckedAt, accounts[i].Quota = "", nil, nil, nil
		}
	}
	if active == "local" {
		status.Account, status.SignedIn, status.CheckedAt, status.CheckError = "", nil, nil, ""
		status.NativeBrowser, status.Login, status.Quota = nil, nil, nil
		status.Models = []acp.Model{}
		status.NeedsAccount = true
	}
}

var acpAccountID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (s *Server) handleAntigravityCreateAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name   string `json:"name"`
		Select bool   `json:"select"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if err := decode(r, &body); err != nil || strings.IndexFunc(body.Name, unicode.IsControl) >= 0 {
		writeError(w, http.StatusBadRequest, "invalid account name")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > 48 {
		writeError(w, http.StatusBadRequest, "account name must be 1–48 characters")
		return
	}
	s.antigravityAction(w, r, false, func(m *acp.Manager) error {
		a, err := m.CreateAccount(name)
		if err != nil || !body.Select {
			return err
		}
		if err = m.SelectAccount(a.ID); err != nil {
			return fmt.Errorf("account added, but it was not selected: %w", err)
		}
		return nil
	})
}

// One click: add an isolated account, select it and open Google's OAuth.
func (s *Server) handleAntigravityNewAccount(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	var body struct{}
	if err := decode(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	s.antigravityAction(w, r, false, func(m *acp.Manager) error { return m.NewAccountAndLogin() })
}

func (s *Server) handleAntigravityDeleteAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if err := decode(r, &body); err != nil || !acpAccountID.MatchString(body.ID) {
		writeError(w, http.StatusBadRequest, "invalid account id")
		return
	}
	s.antigravityAction(w, r, false, func(m *acp.Manager) error { return m.DeleteAccount(body.ID) })
}

// Default-off, user-accepted: switch to another signed-in account after a quota
// or rate-limit stop. /api/antigravity is local-only.
func (s *Server) handleAntigravityRotation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if err := decode(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	s.antigravityAction(w, r, false, func(m *acp.Manager) error { return m.SetAutoRotate(body.Enabled) })
}

func (s *Server) handleAntigravitySelectAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if err := decode(r, &body); err != nil || !acpAccountID.MatchString(body.ID) {
		writeError(w, http.StatusBadRequest, "invalid account id")
		return
	}
	s.antigravityAction(w, r, false, func(m *acp.Manager) error { return m.SelectAccount(body.ID) })
}

func (s *Server) antigravityAction(w http.ResponseWriter, r *http.Request, accountScoped bool, action func(*acp.Manager) error) {
	m := s.antigravity(w)
	if m == nil {
		return
	}
	target := m
	if accountScoped {
		const key = "X-BotsTeam-ACP-Account"
		expected := r.Header.Get(key)
		if values := r.Header.Values(key); len(values) != 0 && (len(values) != 1 || !acpAccountID.MatchString(expected)) {
			writeError(w, http.StatusBadRequest, "invalid expected account id")
			return
		}
		var err error
		target, err = m.AccountForAction(expected) // absent header is the legacy local account only
		if err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
	}
	if err := action(target); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.writeAntigravityStatus(w, m)
}

func (s *Server) handleAntigravityInstall(w http.ResponseWriter, r *http.Request) {
	s.antigravityAction(w, r, false, func(m *acp.Manager) error { return m.StartInstall() })
}
func (s *Server) handleAntigravityUninstall(w http.ResponseWriter, r *http.Request) {
	s.antigravityAction(w, r, false, func(m *acp.Manager) error { return m.Uninstall() })
}
func (s *Server) handleAntigravityLogin(w http.ResponseWriter, r *http.Request) {
	s.antigravityAction(w, r, true, func(m *acp.Manager) error { return m.StartLogin() })
}
func (s *Server) handleAntigravityLoginCancel(w http.ResponseWriter, r *http.Request) {
	s.antigravityAction(w, r, true, func(m *acp.Manager) error { m.CancelLogin(); return nil })
}
func (s *Server) handleAntigravityClearSuspension(w http.ResponseWriter, r *http.Request) {
	s.antigravityAction(w, r, true, func(m *acp.Manager) error { return m.ClearSuspension() })
}

type antigravityQuotaRefresh func(*acp.Manager, context.Context, bool) (acp.QuotaSnapshot, error)

// Refresh reads sign-in state and models without a prompt, then optionally quota.
func (s *Server) handleAntigravityRefresh(w http.ResponseWriter, r *http.Request) {
	s.serveAntigravityRefresh(w, r, (*acp.Manager).Refresh, (*acp.Manager).RefreshNativeQuota)
}

func (s *Server) serveAntigravityRefresh(w http.ResponseWriter, r *http.Request, refresh func(*acp.Manager, context.Context) (acp.Status, error), refreshQuota antigravityQuotaRefresh) {
	s.antigravityAction(w, r, true, func(m *acp.Manager) error {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		state, err := refresh(m, ctx)
		if err == nil && state.SignedIn != nil && *state.SignedIn && acp.SupportsQuota(state.Version) {
			// The exclusive model check has released its lease. Use a shared
			// quota lease now; quota failures must not fail the model check.
			_, _ = refreshQuota(m, ctx, false)
		}
		return err
	})
}

// Covered by the same local-only route prefix, authentication and CSRF rules
// as account management. Unlike legacy actions, quota always requires a scope.
func (s *Server) handleAntigravityQuota(w http.ResponseWriter, r *http.Request) {
	s.serveAntigravityQuota(w, r, (*acp.Manager).RefreshNativeQuota)
}

func (s *Server) serveAntigravityQuota(w http.ResponseWriter, r *http.Request, refresh antigravityQuotaRefresh) {
	const key = "X-BotsTeam-ACP-Account"
	expected := r.Header.Get(key)
	if len(r.Header.Values(key)) != 1 || !acpAccountID.MatchString(expected) {
		writeError(w, http.StatusBadRequest, "a valid expected Antigravity account id is required")
		return
	}
	var body struct {
		Force  *bool `json:"force"`
		ViaACP bool  `json:"via_acp"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid quota request")
		return
	}
	m := s.antigravity(w)
	if m == nil {
		return
	}
	target, err := m.AccountForAction(expected)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	var quota acp.QuotaSnapshot
	if body.ViaACP {
		if body.Force == nil || !*body.Force {
			writeError(w, http.StatusBadRequest, "ACP quota retry must be explicit")
			return
		}
		quota, err = target.RetryQuotaViaACP(r.Context())
	} else {
		quota, err = refresh(target, r.Context(), body.Force == nil || *body.Force)
	}
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	// A switch can race the CLI or a joined/cached result. Do not return
	// any account data if this request no longer names the selected handle.
	current, err := m.AccountForAction(expected)
	if err != nil || current != target {
		writeError(w, http.StatusConflict, "Antigravity account changed; refresh and try again")
		return
	}
	if expected == "local" && !target.Status().Capabilities.LocalAccountConsent {
		writeError(w, http.StatusConflict, acp.ErrLocalAccountConsent.Error())
		return
	}
	writeJSON(w, http.StatusOK, struct {
		AccountID     string            `json:"account_id"`
		Quota         acp.QuotaSnapshot `json:"quota"`
		ACPQuotaRetry bool              `json:"acp_quota_retry,omitempty"`
	}{expected, quota, target.Status().ACPQuotaRetry})
}

// antigravityModels lists agy's last reported models for Bot settings. They
// accept no reasoning level: agy encodes effort in the model ID itself.
func (s *Server) antigravityModels() []piruntime.ModelInfo {
	if s.services.Antigravity == nil {
		return nil
	}
	var out []piruntime.ModelInfo
	for _, m := range s.services.Antigravity.Models() {
		out = append(out, piruntime.ModelInfo{ID: m.ID, Name: m.Name, Provider: core.ACPProviderID, SupportedThinkingLevels: []string{"off"}, DefaultThinkingLevel: "off"})
	}
	return out
}

func (s *Server) antigravityProviderView() (providerView, bool) {
	if s.services.Antigravity == nil {
		return providerView{}, false
	}
	if _, _, err := s.services.Antigravity.Executable(); err != nil {
		return providerView{}, false
	}
	models := []piruntime.ModelSpec{}
	for _, m := range s.services.Antigravity.Models() {
		models = append(models, piruntime.ModelSpec{ID: m.ID, Name: m.Name})
	}
	return providerView{ID: core.ACPProviderID, Kind: "acp", Models: models}, true
}
