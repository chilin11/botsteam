package acp

// Capabilities describes host readiness, not permission for a particular Run.
type Capabilities struct {
	IsolationStatus
	AccountIsolation    string `json:"account_isolation"`
	LocalAccount        string `json:"local_account"`
	HostOS              string `json:"host_os"`
	LocalACP            bool   `json:"local_acp"`
	AccountMode         string `json:"account_mode"`
	LocalAccountConsent bool   `json:"local_account_consent"`
	SSHACP              bool   `json:"ssh_acp"`
	SSHReason           string `json:"ssh_reason"`
	BrowserPreferred    string `json:"browser_preferred"`
	HeadlessState       string `json:"headless_state"`
	HeadlessReason      string `json:"headless_reason"`
}

func (m *Manager) capabilities(panel bool) Capabilities {
	r := m.root()
	host := r.host()
	c := Capabilities{HostOS: host, AccountMode: "unavailable", BrowserPreferred: "none", HeadlessState: "unavailable"}
	r.pool.mu.Lock()
	c.LocalAccountConsent = r.consentLocked()
	blocked := r.pool.blocked() != nil
	r.pool.mu.Unlock()
	switch host {
	case "darwin":
		c.AccountMode, c.AccountIsolation, c.LocalAccount = "isolated", "encrypted_sandbox", "hidden"
	case "windows":
		c.AccountMode, c.AccountIsolation, c.LocalAccount = "isolated", "separate_profile", "consent"
	}
	c.IsolationStatus = r.isolationStatus()
	_, v, installed := r.Executable()
	active := installed == nil && r.suspension() == nil && !blocked
	c.LocalACP = active && c.AccountMode != "unavailable" && (host != "windows" || c.LocalAccountConsent || c.IsolationState == "ready")
	c.SSHACP = active && verifiedSSHAgentHost(host, v)
	if !c.SSHACP {
		c.SSHReason = "SSH ACP requires a verified Antigravity version on this host; SSH Pi is unaffected"
	}
	switch {
	case installed != nil:
		c.HeadlessReason = "install Antigravity first"
	default:
		p, err := r.headlessRuntime()
		if err != nil {
			c.HeadlessReason = err.Error()
		} else if p.entry == "" {
			c.HeadlessState = "preparable"
		} else {
			c.HeadlessState = "ready"
		}
	}
	if c.LocalACP {
		if panel {
			c.BrowserPreferred = "panel"
		} else if c.HeadlessState != "unavailable" {
			c.BrowserPreferred = "headless"
		}
	}
	return c
}

// StatusForWorkbench adds the non-authoritative desktop panel availability to
// the host snapshot. The broker and endpoint are checked again for every Run.
func (m *Manager) StatusForWorkbench(panel bool) Status {
	s := m.Status()
	if panel && s.Capabilities.LocalACP {
		s.Capabilities.BrowserPreferred = "panel"
	}
	return s
}

// BrowserPreference takes the fast panel path without probing Node/Chrome.
func (m *Manager) BrowserPreference(panel bool) string {
	if _, _, err := m.Executable(); err != nil || m.suspension() != nil || (m.host() == "windows" && !m.accountPolicyReady()) {
		return "none"
	}
	if panel && (m.host() == "darwin" || m.host() == "windows") {
		return "panel"
	}
	if m.BrowserMode() == "headless" {
		return "headless"
	}
	return "none"
}
