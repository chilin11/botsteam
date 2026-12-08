package api_test

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"botsteam/internal/acp"
	"botsteam/internal/api"
)

func TestAntigravityConsentRequiresLocalCSRFAndReportsHostCapability(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	srv.ConfigureServices(api.Services{Antigravity: acp.NewManager(t.TempDir())})
	get := func(path string) map[string]json.RawMessage {
		t.Helper()
		w := serve(srv, request("GET", path, nil))
		var result map[string]json.RawMessage
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
		}
		return result
	}
	var caps acp.Capabilities
	if err := json.Unmarshal(get("/api/antigravity")["capabilities"], &caps); err != nil || caps.HostOS != runtime.GOOS || caps.LocalAccountConsent || caps.LocalACP || caps.BrowserPreferred != "none" {
		t.Fatalf("initial capabilities: %+v %v", caps, err)
	}
	var csrf string
	if err := json.Unmarshal(get("/api/session")["csrf"], &csrf); err != nil || csrf == "" {
		t.Fatal("missing session CSRF", err)
	}
	attempt := func(body, header, origin string) int {
		r := request("POST", "/api/antigravity/consent", strings.NewReader(body))
		r.Header.Set("X-Botsteam-CSRF", header)
		r.Header.Set("Origin", origin)
		return serve(srv, r).Code
	}
	if got := attempt(`{"consented":true}`, "", ""); got != 403 {
		t.Fatalf("missing CSRF: %d", got)
	}
	if got := attempt(`{"consented":true}`, csrf, "https://example.invalid"); got != 403 {
		t.Fatalf("foreign origin: %d", got)
	}
	if got := attempt(`{}`, csrf, ""); got != 400 {
		t.Fatalf("missing consent value: %d", got)
	}
	if runtime.GOOS != "windows" {
		if got := attempt(`{"consented":true}`, csrf, ""); got != 409 {
			t.Fatalf("unexpected shared-account opt-in: %d", got)
		}
		return
	}
	if got := attempt(`{"consented":true}`, csrf, ""); got != 200 {
		t.Fatalf("grant: %d", got)
	}
	if err := json.Unmarshal(get("/api/antigravity")["capabilities"], &caps); err != nil || !caps.LocalAccountConsent || caps.AccountMode != "isolated" || caps.AccountIsolation != "separate_profile" || caps.LocalAccount != "consent" || caps.IsolationState != "not_installed" {
		t.Fatalf("consented capabilities: %+v %v", caps, err)
	}
	if got := attempt(`{"consented":false}`, csrf, ""); got != 200 {
		t.Fatalf("revoke: %d", got)
	}
}
