package piruntime

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"botsteam/internal/workbuddy"
)

func TestWorkBuddyRelayScope(t *testing.T) {
	cred := workbuddy.Credential{BaseURL: "https://www.workbuddy.ai/v2", AccessToken: "fixture"}
	if _, _, _, err := newWorkBuddyRelay("workbuddy-cn", "m", cred); err == nil {
		t.Fatal("cross-region credential accepted")
	}
	// A nil client proves rejected requests never contact upstream.
	handler := workBuddyChatHandler("127.0.0.1:12345", "key", "m", cred, nil)
	for _, tc := range []struct {
		key, origin, model string
		code               int
	}{{"wrong", "", "m", 403}, {"key", "https://example.test", "m", 403}, {"key", "", "other", 400}} {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+tc.model+`","stream":true}`))
		r.Host = "127.0.0.1:12345"
		r.Header.Set("Authorization", "Bearer "+tc.key)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != tc.code {
			t.Fatal(tc, w.Code)
		}
	}
}
