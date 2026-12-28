package piruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var diagnosticSecret = regexp.MustCompile(`(?i)(?:\bbearer\s+|\b(?:x-api-key|api[_-]?key|(?:access|refresh|id)[_-]?token)["']?\s*[:=]\s*["']?(?:bearer\s+)?)(?:[^\s"',;}&]+)|\b(?:sk-|AIza|ghp_|ya29\.)[a-z0-9._~+/=-]+`)

// RedactDiagnostic is defense in depth for local CLI diagnostics. Provider
// payloads still require classification; redaction does not make them safe.
func RedactDiagnostic(s string) string {
	return diagnosticSecret.ReplaceAllString(s, "[redacted]")
}

const LowAICredits = "your ai credits balance is too low to continue"

// Provider errors can echo credentials, request bodies or URLs. Return only
// allowlisted error kinds and fixed transport diagnoses, never the raw payload.
// The original Pi error remains in its private session for local investigation.
// RetryCategory exposes fixed, non-sensitive diagnoses; it never returns provider text.
func RetryCategory(raw string) string {
	if len(raw) == 0 || len(raw) > 16*1024 {
		return "unknown"
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, LowAICredits), strings.Contains(lower, "insufficient_quota"), strings.Contains(lower, "available balance"), strings.Contains(lower, "billing"), strings.Contains(lower, "out of budget"):
		return "quota"
	case strings.Contains(lower, "rate_limit"), strings.Contains(lower, "rate limit"), strings.Contains(lower, "too many requests"):
		return "rate_limit"
	case strings.Contains(lower, "connection reset"), strings.Contains(lower, "econnreset"), strings.Contains(lower, "connection refused"), strings.Contains(lower, "econnrefused"), strings.Contains(lower, "socket hang up"), strings.Contains(lower, "unexpected eof"), strings.Contains(lower, "timeout"), strings.Contains(lower, "timed out"), strings.Contains(lower, "connection error"):
		return "network"
	case strings.Contains(lower, "overloaded"), strings.Contains(lower, "server_busy"):
		return "overloaded"
	default:
		return "unknown"
	}
}

// RetryObservation is display-only; it does not decide whether Pi issues a retry.
func RetryObservation(raw string) (category string, status int, detail string) {
	f := providerFailure(raw, "model", "")
	switch f.Code {
	case "unavailable":
		return "overloaded", f.Status, f.Detail
	case "network", "quota", "rate_limit":
		return f.Code, f.Status, f.Detail
	default:
		return RetryCategory(raw), f.Status, ""
	}
}

func providerErrorHint(raw string) string {
	if raw == "" || len(raw) > 16*1024 {
		return ""
	}
	raw = strings.TrimPrefix(raw, "Connection error: ")
	var payload struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Error   *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	kind, message := "", raw
	// The kind is trusted only from a bare JSON envelope; a status-prefixed
	// body ("429 {...}") keeps its fixed status diagnosis below, but its
	// message still feeds the fixed phrase checks.
	if prefix, ok := jsonEnvelope(raw, &payload); ok {
		message = payload.Message
		if payload.Error != nil {
			message = payload.Error.Message
		}
		if prefix == 0 {
			kind = payload.Type
			if payload.Error != nil {
				kind = payload.Error.Type
			}
		}
	}
	diagnosis := providerFailure(raw, "model", "")
	// Fixed diagnosis for an unusable image in the request (for example a
	// truncated base64 screenshot); never the provider's own wording.
	if diagnosis.Code == "image_invalid" {
		return "provider image error: an image in the request was rejected as corrupt, truncated, oversized or unsupported"
	}
	switch kind {
	case "api_error", "authentication_error", "permission_error", "rate_limit_error", "overloaded_error", "invalid_request_error", "not_found_error":
		kind = "provider " + kind
	default:
		kind = ""
	}
	if kind == "" {
		switch diagnosis.Code {
		case "rate_limit":
			kind = "provider rate limit"
			if diagnosis.Status == 429 {
				kind += " (HTTP 429)"
				if diagnosis.Detail == "upstream_pool_cooldown" {
					kind += ": all upstream credentials for this model are cooling down beyond the retry window"
				}
			}
		case "quota":
			kind = "provider quota or billing limit"
		case "unavailable":
			kind = "provider temporarily unavailable"
			if diagnosis.Detail == "upstream_auth_unavailable" {
				kind = "provider temporarily unavailable (HTTP 503: upstream credential pool unavailable)"
			}
		case "not_found":
			kind = "provider resource not found"
			if diagnosis.Status == 404 {
				kind += " (HTTP 404)"
			}
		case "invalid_request":
			kind = "provider rejected the request"
			if diagnosis.Status == 400 {
				kind += " (HTTP 400)"
			}
		}
	}
	message = strings.ToLower(message)
	// A fixed diagnosis, not a raw upstream echo: image complexity is distinct
	// from the selected chat model's reasoning effort and must never inherit it.
	for _, level := range []string{"xhigh", "max", "minimal", "off"} {
		if strings.Contains(message, "complexity '"+level+"' is not supported for this image model") {
			return "provider image parameter error: unsupported image complexity " + level + "; image levels are low/medium/high, independent of chat reasoning"
		}
	}
	cause := ""
	switch {
	case strings.Contains(message, "connection reset by peer"), strings.Contains(message, "econnreset"):
		cause = "upstream connection reset by peer"
	case strings.Contains(message, "connection refused"), strings.Contains(message, "econnrefused"):
		cause = "upstream connection refused"
	case strings.Contains(message, "socket hang up"), strings.Contains(message, "unexpected eof"):
		cause = "upstream connection closed unexpectedly"
	case strings.Contains(message, "connection timed out"), strings.Contains(message, "i/o timeout"), strings.Contains(message, "etimedout"):
		cause = "upstream connection timed out"
	}
	if cause == "" {
		return kind
	}
	if kind == "" {
		kind = "provider transport error"
	}
	return kind + ": " + cause
}

// assistantText reads complete authoritative messages, never streaming deltas.
func assistantText(raw json.RawMessage) (text string, assistant bool, err error) {
	var m struct {
		Role          string          `json:"role"`
		Content       json.RawMessage `json:"content"`
		StopReason    string          `json:"stopReason"`
		ErrorMessage  string          `json:"errorMessage"`
		ACPToolDenial string          `json:"botsteamAcpToolDenial"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return "", false, errors.New("invalid Pi message")
	}
	if m.Role != "assistant" {
		return "", false, nil
	}
	if m.StopReason == "error" || m.StopReason == "aborted" {
		if m.StopReason == "error" {
			if m.ErrorMessage == ACPNoProgress {
				return "", true, &Failure{Source: "agent", Code: "acp_no_progress", text: ACPNoProgress}
			}
			if hint := ACPPermissionHint(m.ACPToolDenial); hint != "" {
				return "", true, &Failure{Source: "agent", Code: "tool_permission_denied", Detail: m.ACPToolDenial, text: hint}
			}
			if hint := providerErrorHint(m.ErrorMessage); hint != "" {
				return "", true, providerFailure(m.ErrorMessage, "model", fmt.Sprintf("Pi assistant stopped: error (%s)", hint))
			}
			return "", true, providerFailure(m.ErrorMessage, "model", "Pi assistant stopped: model request failed (provider did not return a recognized error; check provider configuration and logs)")
		}
		return "", true, fmt.Errorf("Pi assistant stopped: %s", m.StopReason)
	}
	var plain string
	if json.Unmarshal(m.Content, &plain) == nil {
		return plain, true, nil
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if len(m.Content) == 0 || bytes.Equal(m.Content, []byte("null")) {
		return "", true, nil
	}
	if json.Unmarshal(m.Content, &blocks) != nil {
		return "", true, errors.New("invalid Pi assistant content")
	}
	var b strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			if b.Len()+len(block.Text) > maxRecordBytes {
				return "", true, errors.New("Pi result exceeds limit")
			}
			b.WriteString(block.Text)
		}
	}
	return b.String(), true, nil
}
