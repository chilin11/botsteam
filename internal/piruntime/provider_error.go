package piruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Provider errors can echo credentials, request bodies or URLs. Return only
// allowlisted error kinds and fixed transport diagnoses, never the raw payload.
// The original Pi error remains in its private session for local investigation.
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
	if json.Unmarshal([]byte(raw), &payload) == nil {
		kind, message = payload.Type, payload.Message
		if payload.Error != nil {
			kind, message = payload.Error.Type, payload.Error.Message
		}
	}
	switch kind {
	case "api_error", "authentication_error", "permission_error", "rate_limit_error", "overloaded_error", "invalid_request_error", "not_found_error":
		kind = "provider " + kind
	default:
		kind = ""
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
		Role         string          `json:"role"`
		Content      json.RawMessage `json:"content"`
		StopReason   string          `json:"stopReason"`
		ErrorMessage string          `json:"errorMessage"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return "", false, errors.New("invalid Pi message")
	}
	if m.Role != "assistant" {
		return "", false, nil
	}
	if m.StopReason == "error" || m.StopReason == "aborted" {
		if m.StopReason == "error" {
			if hint := providerErrorHint(m.ErrorMessage); hint != "" {
				return "", true, fmt.Errorf("Pi assistant stopped: error (%s)", hint)
			}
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
