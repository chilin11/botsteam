package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/acp"
	"botsteam/internal/process"
)

func TestAntigravityRefreshQuotaIsBestEffortAndNotForced(t *testing.T) {
	for _, tc := range []struct {
		name, version string
		modelErr      error
		quota         acp.QuotaSnapshot
		quotaErr      error
		signedOut     bool
		wantQuota     bool
		wantStatus    int
	}{
		{name: "supported", version: "1.5.22", quota: acp.QuotaSnapshot{Status: "ok"}, wantQuota: true, wantStatus: 200},
		{name: "quota probe failed", version: "1.5.22", quota: acp.QuotaSnapshot{Status: "error", ReasonCode: "probe_failed"}, wantQuota: true, wantStatus: 200},
		{name: "quota cleanup unconfirmed", version: "1.5.22", quotaErr: process.ErrCleanupUnknown, wantQuota: true, wantStatus: 200},
		{name: "signed out", version: "1.5.27", signedOut: true, wantStatus: 200},
		{name: "runtime too old", version: "1.5.21", wantStatus: 200},
		{name: "model check failed", version: "1.5.22", modelErr: acp.ErrBusy, wantStatus: 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := acp.NewManager(t.TempDir())
			s := &Server{services: Services{Antigravity: m}}
			target, err := m.AccountForAction("local")
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/api/antigravity/refresh", strings.NewReader(`{}`))
			r.Header.Set("X-BotsTeam-ACP-Account", "local")
			w := httptest.NewRecorder()
			modelCalls, quotaCalls := 0, 0
			s.serveAntigravityRefresh(w, r, func(h *acp.Manager, _ context.Context) (acp.Status, error) {
				modelCalls++
				if h != target {
					t.Fatal("model refresh targeted the wrong account")
				}
				signed := !tc.signedOut
				return acp.Status{Version: tc.version, SignedIn: &signed}, tc.modelErr
			}, func(h *acp.Manager, _ context.Context, force bool) (acp.QuotaSnapshot, error) {
				quotaCalls++
				if h != target || modelCalls != 1 || force {
					t.Fatalf("quota refresh before model check, wrong account, or forced: models=%d, force=%t", modelCalls, force)
				}
				return tc.quota, tc.quotaErr
			})
			if w.Code != tc.wantStatus || modelCalls != 1 || quotaCalls > 1 || (quotaCalls == 1) != tc.wantQuota {
				t.Fatalf("status=%d, model calls=%d, quota calls=%d: %s", w.Code, modelCalls, quotaCalls, w.Body)
			}
			if w.Code == http.StatusOK {
				var view struct {
					Active string `json:"active_account"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || view.Active != "local" || strings.Contains(w.Body.String(), process.ErrCleanupUnknown.Error()) {
					t.Fatalf("expected successful status snapshot, got %s (%v)", w.Body, err)
				}
			}
		})
	}
}

func TestAntigravityQuotaCleanupConflict(t *testing.T) {
	m := acp.NewManager(t.TempDir())
	s := &Server{services: Services{Antigravity: m}}
	r := httptest.NewRequest(http.MethodPost, "/api/antigravity/quota", nil)
	r.Header.Set("X-BotsTeam-ACP-Account", "local")
	w := httptest.NewRecorder()
	s.serveAntigravityQuota(w, r, func(_ *acp.Manager, _ context.Context, _ bool) (acp.QuotaSnapshot, error) {
		return acp.QuotaSnapshot{}, errors.Join(process.ErrCleanupUnknown, context.DeadlineExceeded)
	})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), process.ErrCleanupUnknown.Error()) || strings.Contains(w.Body.String(), `"quota":`) {
		t.Fatalf("unconfirmed cleanup must be a conflict, got %d: %s", w.Code, w.Body)
	}
}
