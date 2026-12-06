package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/acp"
	"botsteam/internal/api"
)

func TestAntigravityHeadlessHasNoSettingsMutation(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	srv.ConfigureServices(api.Services{Antigravity: acp.NewManager(t.TempDir())})
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, request(http.MethodPost, "/api/antigravity/headless-browser", strings.NewReader(`{"enabled":false}`)))
	if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("removed headless switch unexpectedly accepted a write: %d %s", w.Code, w.Body.String())
	}
}

func TestSSHACPStatusRequiresAuthAndDefaultsOff(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	for _, authenticated := range []bool{false, true} {
		r := request(http.MethodGet, "/api/status", nil)
		if !authenticated {
			r.Header.Del("Authorization")
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if !authenticated {
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated status: %d", w.Code)
			}
			continue
		}
		var status map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil || status["acp_ssh_mcp"] != false {
			t.Fatalf("unexpected readiness: %d %s", w.Code, w.Body.String())
		}
	}
}
