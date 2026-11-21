package piruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Failure contains only fixed diagnoses. Raw provider text, stderr, paths and
// request data must never be stored in it. The wrapped error text is also safe.
type Failure struct {
	Source string `json:"source"`
	Code   string `json:"code"`
	Kind   string `json:"kind,omitempty"`
	Detail string `json:"detail,omitempty"`
	Status int    `json:"status,omitempty"`
	cause  error
	text   string
}

func (f *Failure) Unwrap() error { return f.cause }
func (f *Failure) Error() string { return f.text }

var statusPrefix = regexp.MustCompile(`(?i)^(?:HTTP(?:/\d(?:\.\d)?)?\s+|status(?: code)?[ :]+)?(400|401|403|404|408|429|500|502|503|504)(?:\s|:|$)`)
var apiStatusPrefix = regexp.MustCompile(`(?i)^[a-z][a-z0-9_-]{0,31} API error \(([0-9]{3})\):`)

// providerFailure deliberately recognizes only structured types, explicit
// status codes and fixed transport signatures; arbitrary text is never echoed.
func providerFailure(raw, source, text string) *Failure {
	f := &Failure{Source: source, Code: "unknown", text: text}
	if len(raw) == 0 || len(raw) > 16*1024 {
		return f
	}
	var payload struct {
		Type   string `json:"type"`
		Status int    `json:"status"`
		Error  *struct {
			Type   string `json:"type"`
			Status int    `json:"status"`
		} `json:"error"`
	}
	kind := ""
	if json.Unmarshal([]byte(raw), &payload) == nil {
		kind, f.Status = payload.Type, payload.Status
		if payload.Error != nil {
			kind = payload.Error.Type
			if payload.Error.Status != 0 {
				f.Status = payload.Error.Status
			}
		}
	} else if match := statusPrefix.FindStringSubmatch(strings.TrimSpace(raw)); match != nil {
		f.Status, _ = strconv.Atoi(match[1])
	} else if match := apiStatusPrefix.FindStringSubmatch(strings.TrimSpace(raw)); match != nil {
		f.Status, _ = strconv.Atoi(match[1]) // Filtered by the same status allowlist below.
	}
	switch kind {
	case "api_error", "authentication_error", "permission_error", "rate_limit_error", "overloaded_error", "invalid_request_error", "not_found_error":
		f.Kind = kind
	}
	switch f.Status {
	case 400, 401, 403, 404, 408, 429, 500, 502, 503, 504:
	default:
		f.Status = 0
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "complexity 'xhigh' is not supported for this image model"), strings.Contains(lower, "complexity 'max' is not supported for this image model"), strings.Contains(lower, "complexity 'minimal' is not supported for this image model"), strings.Contains(lower, "complexity 'off' is not supported for this image model"):
		f.Code = "image_parameter"
	case f.Status == 503 && strings.Contains(lower, "auth_unavailable: no auth available"):
		f.Code, f.Detail = "unavailable", "upstream_auth_unavailable"
	case kind == "authentication_error" || f.Status == 401:
		f.Code = "authentication"
	case kind == "permission_error" || f.Status == 403:
		f.Code = "permission"
	case strings.Contains(lower, "insufficient_quota") || strings.Contains(lower, "out of budget") || strings.Contains(lower, "available balance") || strings.Contains(lower, "billing limit"):
		f.Code = "quota"
	case kind == "rate_limit_error" || f.Status == 429 || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests"):
		f.Code = "rate_limit"
	case strings.Contains(lower, "connection reset by peer") || strings.Contains(lower, "econnreset"):
		f.Code, f.Detail = "network", "connection_reset"
	case strings.Contains(lower, "connection refused") || strings.Contains(lower, "econnrefused"):
		f.Code, f.Detail = "network", "connection_refused"
	case strings.Contains(lower, "socket hang up") || strings.Contains(lower, "unexpected eof"):
		f.Code, f.Detail = "network", "connection_closed"
	case strings.Contains(lower, "connection timed out") || strings.Contains(lower, "i/o timeout") || strings.Contains(lower, "etimedout") || f.Status == 408:
		f.Code, f.Detail = "network", "timeout"
	case kind == "overloaded_error" || f.Status == 500 || f.Status == 502 || f.Status == 503 || f.Status == 504 || strings.Contains(lower, "overloaded"):
		f.Code = "unavailable"
	case kind == "invalid_request_error" || f.Status == 400:
		f.Code = "invalid_request"
	case kind == "not_found_error" || f.Status == 404:
		f.Code = "not_found"
	}
	return f
}

func agentFailure(raw json.RawMessage) error {
	var message string
	if json.Unmarshal(raw, &message) != nil {
		message = string(raw)
	}
	return providerFailure(message, "agent", "Pi agent failed")
}

func processFailure(err error) error {
	// Exit status is available only for a real OS process exit. Never expose a
	// transport's error text, which may contain a host, path or credentials.
	var exit interface{ ExitCode() int }
	f := &Failure{Source: "process", Code: "process_exit", text: "Pi subprocess exited unexpectedly", cause: err}
	if errors.As(err, &exit) && exit.ExitCode() >= 0 && exit.ExitCode() <= 255 {
		f.Status = exit.ExitCode()
		f.text = fmt.Sprintf("Pi subprocess exited unexpectedly (exit code %d)", f.Status)
	}
	return f
}

// Pi's fixed CLI startup errors for a provider/model missing from models.json
// (for example after the provider was deleted). Only these signatures are
// matched; the stderr text itself is never stored or echoed.
var missingModelSignature = regexp.MustCompile(`(?m)^Error: (?:Unknown provider "[^"\n]{0,256}"|Model "[^"\n]{0,256}" not found)\. Use --list-models`)

// exitFailure is processFailure plus a fixed diagnosis for a missing model.
func exitFailure(err error, stderr string) error {
	f := processFailure(err).(*Failure)
	if len(stderr) > 0 && missingModelSignature.MatchString(stderr) {
		f.Code, f.text = "model_unavailable", "the selected provider or model is no longer configured"
	}
	return f
}

// Prefer the authoritative assistant error, including when only agent_end
// contains it, before classifying the separate agent error payload.
func resolveAgentFailure(previous error, messages []json.RawMessage, raw json.RawMessage) error {
	if _, ok, err := lastAssistant(messages); ok && err != nil {
		return err
	}
	if previous != nil {
		return previous
	}
	return agentFailure(raw)
}
