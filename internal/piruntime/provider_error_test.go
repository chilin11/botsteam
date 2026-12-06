package piruntime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestAssistantProviderFailureHints(t *testing.T) {
	for _, tc := range []struct {
		name, reason, detail, want string
	}{
		{"gateway reset", "error", `{"type":"error","error":{"type":"api_error","message":"read tcp 172.20.0.2:60000->192.0.2.10:443: read: connection reset by peer"}}`, "Pi assistant stopped: error (provider api_error: upstream connection reset by peer)"},
		{"direct envelope", "error", `{"type":"rate_limit_error","message":"sensitive request body"}`, "Pi assistant stopped: error (provider rate_limit_error)"},
		{"CPA HTTP 429", "error", `429 {"error":{"message":"no available accounts; token=private"}}`, "Pi assistant stopped: error (provider rate limit (HTTP 429))"},
		{"wrapped gateway pool unavailable", "error", `Fixture API error (503): {"message":"auth_unavailable: no auth available secret-token"}`, "Pi assistant stopped: error (provider temporarily unavailable (HTTP 503: upstream credential pool unavailable))"},
		{"wrapped missing resource", "error", `Fixture API error (404): {"message":"private resource not found"}`, "Pi assistant stopped: error (provider resource not found (HTTP 404))"},
		{"plain transport", "error", "ECONNRESET https://user:password@fixture.invalid/?api_key=secret", "Pi assistant stopped: error (provider transport error: upstream connection reset by peer)"},
		{"image complexity is independent", "error", "Complexity 'xhigh' is not supported for this image model.", "Pi assistant stopped: error (provider image parameter error: unsupported image complexity xhigh; image levels are low/medium/high, independent of chat reasoning)"},
		{"image complexity hides credentials", "error", `{"error":{"type":"invalid_request_error","message":"Complexity 'max' is not supported for this image model. Authorization: Bearer private-key"}}`, "Pi assistant stopped: error (provider image parameter error: unsupported image complexity max; image levels are low/medium/high, independent of chat reasoning)"},
		{"Pi status-prefixed image rejection", "error", `400 {"type":"error","error":{"type":"invalid_request_error","message":"Could not process image; token=private"}}`, "Pi assistant stopped: error (provider image error: an image in the request was rejected as corrupt, truncated, oversized or unsupported)"},
		{"Pi status-prefixed envelope", "error", `400 {"type":"error","error":{"type":"invalid_request_error","message":"private request detail"}}`, "Pi assistant stopped: error (provider rejected the request (HTTP 400))"},
		{"untrusted kind", "error", `{"type":"secret-kind","message":"secret request"}`, "Pi assistant stopped: model request failed (provider did not return a recognized error; check provider configuration and logs)"},
		{"raw response", "error", "Authorization: Bearer secret-token; private prompt", "Pi assistant stopped: model request failed (provider did not return a recognized error; check provider configuration and logs)"},
		{"URL is not an HTTP status", "error", "https://example.invalid/429?token=private", "Pi assistant stopped: model request failed (provider did not return a recognized error; check provider configuration and logs)"},
		{"known kind no raw echo", "error", `{"error":{"type":"authentication_error","message":"x-api-key: secret-token"}}`, "Pi assistant stopped: error (provider authentication_error)"},
		{"missing detail", "error", "", "Pi assistant stopped: model request failed (provider did not return a recognized error; check provider configuration and logs)"},
		{"oversize detail", "error", strings.Repeat("private", 3000) + "connection reset by peer", "Pi assistant stopped: model request failed (provider did not return a recognized error; check provider configuration and logs)"},
		{"aborted stays aborted", "aborted", "connection reset by peer", "Pi assistant stopped: aborted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"role": "assistant", "stopReason": tc.reason, "errorMessage": tc.detail, "content": []any{map[string]string{"type": "text", "text": "partial reply must not become success"}}})
			if err != nil {
				t.Fatal(err)
			}
			text, assistant, err := assistantText(raw)
			if !assistant || text != "" || err == nil || err.Error() != tc.want {
				t.Fatalf("text=%q assistant=%t err=%v; want %q", text, assistant, err, tc.want)
			}
		})
	}
}

func TestFinalResultKeepsProviderFailureAcrossTerminalEvents(t *testing.T) {
	message := map[string]any{"role": "assistant", "stopReason": "error", "errorMessage": `{"error":{"type":"api_error","message":"read: connection reset by peer; Authorization: Bearer secret-token"}}`, "content": []any{map[string]string{"type": "text", "text": "not a final successful answer"}}}
	c := &Client{prompted: true, changed: make(chan struct{})}
	for _, event := range []struct {
		kind string
		body map[string]any
	}{
		{"message_end", map[string]any{"message": message}},
		{"agent_end", map[string]any{"messages": []any{map[string]string{"role": "user", "content": "private question"}, message}}},
		{"agent_settled", map[string]any{}},
	} {
		raw, err := json.Marshal(event.body)
		if err != nil {
			t.Fatal(err)
		}
		c.trackResult(EventRecord{Type: event.kind, Raw: raw})
	}
	text, err := c.FinalResult(context.Background())
	if text != "" || err == nil || !strings.Contains(err.Error(), "provider api_error: upstream connection reset by peer") || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("text=%q err=%v", text, err)
	}
}
