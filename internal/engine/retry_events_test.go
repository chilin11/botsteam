package engine

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRetryEventPayloadUsesActualProgressAndNeverExposesProviderText(t *testing.T) {
	for _, tc := range []struct{ raw, category string }{
		{`{"attempt":1,"maxAttempts":10,"delayMs":2000,"errorMessage":"429 https://secret.example/?token=private"}`, "rate_limit"},
		{`{"attempt":10,"maxAttempts":10,"delayMs":8000,"errorMessage":"ECONNRESET token=private"}`, "network"},
		{`{"attempt":2,"maxAttempts":10,"delayMs":4000,"errorMessage":"503 overloaded"}`, "overloaded"},
	} {
		payload, ok := retryEventPayload("auto_retry_start", []byte(tc.raw))
		if !ok {
			t.Fatal(tc.raw)
		}
		var v struct {
			Attempt  int    `json:"attempt"`
			Max      int    `json:"max_attempts"`
			Delay    int    `json:"delay_ms"`
			Category string `json:"category"`
		}
		if json.Unmarshal([]byte(payload), &v) != nil || v.Category != tc.category || v.Max != 10 || v.Attempt < 1 || v.Delay < 1 || strings.Contains(payload, "private") || strings.Contains(payload, "https") {
			t.Fatal(payload)
		}
	}
	for _, raw := range []string{`{}`, `{"attempt":11,"maxAttempts":10}`, `{"attempt":1,"maxAttempts":10,"delayMs":-1}`} {
		if _, ok := retryEventPayload("auto_retry_start", []byte(raw)); ok {
			t.Fatal("accepted", raw)
		}
	}
	payload, ok := retryEventPayload("auto_retry_end", []byte(`{"success":false,"attempt":10,"finalError":"secret"}`))
	if !ok || strings.Contains(payload, "secret") || !strings.Contains(payload, `"success":false`) {
		t.Fatal(payload)
	}
}

func TestRetryObservationReportsOnlyObservedHTTPAndSafeDetail(t *testing.T) {
	for _, tc := range []struct {
		message, wantCategory, wantDetail string
		status                            int
	}{
		{"Fixture API error (503): auth_unavailable: no auth available; retry 429 private", "overloaded", "upstream_auth_unavailable", 503},
		{"rate limit: private", "rate_limit", "", 0},
		{"https://private.test/429", "unknown", "", 0},
		{"ECONNRESET private", "network", "connection_reset", 0},
	} {
		raw, _ := json.Marshal(map[string]any{"attempt": 2, "maxAttempts": 10, "delayMs": 4000, "errorMessage": tc.message})
		out, ok := retryEventPayload("auto_retry_start", raw)
		var got struct {
			Category, Detail string
			Status           int
		}
		if !ok || json.Unmarshal([]byte(out), &got) != nil || got.Category != tc.wantCategory || got.Detail != tc.wantDetail || got.Status != tc.status || strings.Contains(out, "private") {
			t.Fatal(out)
		}
	}
}
