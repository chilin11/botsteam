package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestFailureDiagnosisIsAllowlisted(t *testing.T) {
	for _, tc := range []struct {
		raw, code, detail string
		status            int
	}{
		{`{"error":{"type":"authentication_error","message":"Bearer secret-token"}}`, "authentication", "", 0},
		{`HTTP 429: https://secret.example/?token=private`, "rate_limit", "", 429},
		{`Fixture API error (404): {"code":404,"message":"resource not found: secret-token"}`, "not_found", "", 404},
		{`Fixture API error (503): {"message":"auth_unavailable: no auth available secret-token","type":"server_error"}`, "unavailable", "upstream_auth_unavailable", 503},
		{`https://secret.example/Fixture API error (404): ignore`, "unknown", "", 0},
		{`{"status":403,"error":{"type":"permission_error","message":"secret-token"}}`, "permission", "", 403},
		{`{"error":{"type":"api_error","message":"ECONNRESET secret-token"}}`, "network", "connection_reset", 0},
		{`insufficient_quota secret-token`, "quota", "", 0},
		{`https://example.invalid/429?token=secret-token`, "unknown", "", 0},
		{strings.Repeat("x", 17000) + "ECONNRESET secret-token", "unknown", "", 0},
	} {
		f := providerFailure(tc.raw, "model", "safe summary")
		encoded, err := json.Marshal(f)
		if err != nil || f.Code != tc.code || f.Detail != tc.detail || f.Status != tc.status || strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "https://") {
			t.Fatalf("raw=%q diagnosis=%s err=%v", tc.raw[:min(len(tc.raw), 100)], encoded, err)
		}
	}
}

func TestAgentEndPreservesAssistantFailureAndNeverLeaksAgentError(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		messages             []any
		wantSource, wantCode string
	}{
		{"agent only", nil, "agent", "authentication"},
		{"assistant is authoritative", []any{map[string]any{"role": "assistant", "stopReason": "error", "errorMessage": "HTTP 429: secret-token"}}, "model", "rate_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{prompted: true, changed: make(chan struct{})}
			raw, _ := json.Marshal(map[string]any{"error": map[string]any{"type": "authentication_error", "message": "secret-token"}, "messages": tc.messages})
			c.trackResult(EventRecord{Type: "agent_end", Raw: raw})
			_, err := c.FinalResult(context.Background())
			var f *Failure
			if !errors.As(err, &f) || f.Source != tc.wantSource || f.Code != tc.wantCode || strings.Contains(err.Error(), "secret-token") {
				t.Fatalf("failure=%+v err=%v", f, err)
			}
		})
	}
}

func TestProcessFailureDoesNotExposeTransportError(t *testing.T) {
	cause := errors.New("host https://private/?token=secret-token")
	f := processFailure(cause)
	var diagnosis *Failure
	if !errors.Is(f, cause) || !errors.As(f, &diagnosis) || diagnosis.Source != "process" || diagnosis.Code != "process_exit" || diagnosis.Status != 0 || strings.Contains(f.Error(), "secret-token") {
		t.Fatalf("unsafe process failure: %+v", f)
	}
}

func TestExitFailureRecognizesOnlyPiMissingModelSignatures(t *testing.T) {
	cause := errors.New("exit status 1")
	for _, tc := range []struct{ stderr, code string }{
		{"Error: Unknown provider \"offline\". Use --list-models to see available providers/models.\n", "model_unavailable"},
		{"warn: x\nError: Model \"gpt-9 secret-token\" not found. Use --list-models to see available models.\n", "model_unavailable"},
		{"", "process_exit"},
		{"Unknown provider \"offline\" mentioned by a tool. Use --list-models\n", "process_exit"},
		{"Error: Unknown provider \"x\" while calling https://private/?token=secret-token\n", "process_exit"},
	} {
		f := exitFailure(cause, tc.stderr)
		var diagnosis *Failure
		if !errors.As(f, &diagnosis) || diagnosis.Code != tc.code || diagnosis.Source != "process" || !errors.Is(f, cause) {
			t.Fatalf("%q: %+v", tc.stderr, f)
		}
		if strings.Contains(f.Error(), "secret-token") || strings.Contains(f.Error(), "offline") {
			t.Fatalf("stderr echoed: %q", f.Error())
		}
		raw, _ := json.Marshal(diagnosis)
		if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "gpt-9") {
			t.Fatalf("stderr serialized: %s", raw)
		}
	}
}
