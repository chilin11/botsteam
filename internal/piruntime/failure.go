package piruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Only these fixed bridge diagnostics may cross the Pi error boundary.
const (
	ACPModelTimeout      = 15 * time.Second
	ACPNoProgress        = "Antigravity stopped responding while waiting for model output. Check completed actions before retrying."
	ACPModelProvider     = "Antigravity session/set_model: wrong provider"
	ACPModelMissing      = "Antigravity session/set_model: requested model not advertised by this session"
	ACPModelRejected     = "Antigravity session/set_model: agent rejected the model change"
	ACPModelMismatch     = "Antigravity did not confirm the requested model"
	ACPModelAuth         = "Antigravity session/set_model: sign-in required"
	ACPModelTimedOut     = "Antigravity session/set_model: deadline exceeded"
	ACPModelDisconnected = "Antigravity session/set_model: agent disconnected"
)

// Failure contains only fixed diagnoses. Raw provider text, stderr, paths and
// request data must never be stored in it. The wrapped error text is also safe.
type Failure struct {
	Source string `json:"source"`
	Code   string `json:"code"`
	Kind   string `json:"kind,omitempty"`
	Detail string `json:"detail,omitempty"`
	Status int    `json:"status,omitempty"`
	// ResetSeconds is a provider-stated quota/rate-limit reset delay, parsed
	// from a fixed field shape; the surrounding text is never kept.
	ResetSeconds int `json:"reset_seconds,omitempty"`
	cause        error
	text         string
}

func acpModelFailure(raw string) *Failure { return ACPModelFailure(raw) }

// ACPModelFailure classifies a fixed ACP model-configuration diagnostic into a
// structured Failure so both Pi RPC set_model and direct session-open calls
// expose consistent codes and fallback eligibility.
func ACPModelFailure(raw string) *Failure {
	f := providerFailure(raw, "agent", "Pi RPC set_model failed")
	if f.Code == "quota" {
		f.text = "429 QUOTA_EXHAUSTED: Antigravity quota for this period is used up."
		if f.ResetSeconds > 0 {
			f.text += fmt.Sprintf(" Resets in %ds.", f.ResetSeconds)
		}
		return f
	}
	switch raw {
	case ACPModelProvider, ACPModelMissing, ACPModelMismatch:
		f.Code, f.text = "invalid_request", raw
	case ACPModelAuth:
		f.Code, f.text = "authentication", raw
	case ACPModelTimedOut, ACPModelDisconnected:
		f.Code, f.text = "network", raw
	default:
		if suffix, ok := strings.CutPrefix(raw, ACPModelRejected+": "); ok {
			if code, err := strconv.ParseInt(suffix, 10, 32); err == nil {
				f.Code, f.text = "invalid_request", fmt.Sprintf("%s: %d", ACPModelRejected, code)
			}
		}
	}
	return f
}

func (f *Failure) Unwrap() error { return f.cause }
func (f *Failure) Error() string { return RedactDiagnostic(f.text) }

var statusPrefix = regexp.MustCompile(`(?i)^(?:HTTP(?:/\d(?:\.\d)?)?\s+|status(?: code)?[ :]+)?(400|401|403|404|408|429|500|502|503|504)(?:\s|:|$)`)
var apiStatusPrefix = regexp.MustCompile(`(?i)^[a-z][a-z0-9_-]{0,31} API error \(([0-9]{3})\):`)

// jsonEnvelope parses a provider JSON error body, including Pi's
// "<status> {json}" form (for example `400 {"type":"error",...}`). prefix is
// the explicit leading status, if any; callers still filter it by allowlist.
func jsonEnvelope(raw string, v any) (prefix int, ok bool) {
	if json.Unmarshal([]byte(raw), v) == nil {
		return 0, true
	}
	trimmed := strings.TrimSpace(raw)
	if m := statusPrefix.FindStringSubmatchIndex(trimmed); m != nil {
		if rest := strings.TrimSpace(trimmed[m[1]:]); strings.HasPrefix(rest, "{") && json.Unmarshal([]byte(rest), v) == nil {
			prefix, _ = strconv.Atoi(trimmed[m[2]:m[3]])
			return prefix, true
		}
	}
	return 0, false
}

// imageRejected matches fixed provider phrases for an unusable image in the
// request (corrupt/truncated data, wrong media type, oversized). The phrase
// selects a fixed diagnosis; the provider text itself is never echoed.
func imageRejected(lower string) bool {
	for _, phrase := range []string{"could not process image", "image does not match the provided media type", "image exceeds", "image is too large", "image too large", "invalid image", "invalid_image", "unsupported image", "failed to decode image", "unable to decode image"} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// providerFailure deliberately recognizes only structured types, explicit
// status codes and fixed transport signatures; arbitrary text is never echoed.
func providerFailure(raw, source, text string) *Failure {
	f := &Failure{Source: source, Code: "unknown", text: text}
	if len(raw) == 0 || len(raw) > 16*1024 {
		return f
	}
	// Fixed marker set by control.ts after checking the gateway's reset window.
	if raw == "botsteam_upstream_cooldown" {
		f.Code, f.Detail, f.Status = "rate_limit", "upstream_pool_cooldown", 429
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
	if prefix, ok := jsonEnvelope(raw, &payload); ok {
		kind, f.Status = payload.Type, payload.Status
		if payload.Error != nil {
			kind = payload.Error.Type
			if payload.Error.Status != 0 {
				f.Status = payload.Error.Status
			}
		}
		if f.Status == 0 {
			f.Status = prefix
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
	case strings.Contains(lower, "tos_violation"):
		// Antigravity ToS suspension: terminal, never retried (see internal/acp).
		f.Code, f.Detail = "account_suspended", "tos_violation"
	case strings.Contains(lower, "quota_exhausted"), strings.Contains(lower, LowAICredits):
		f.Code = "quota"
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
	case (kind == "invalid_request_error" || f.Status == 400 || f.Status == 0) && imageRejected(lower):
		f.Code = "image_invalid"
	case kind == "invalid_request_error" || f.Status == 400:
		f.Code = "invalid_request"
	case kind == "not_found_error" || f.Status == 404:
		f.Code = "not_found"
	}
	if f.Code == "quota" || f.Code == "rate_limit" {
		if d := ResetDelay(raw); d > 0 {
			f.ResetSeconds = int((d + time.Second - 1) / time.Second)
		}
	}
	return f
}

// Providers state a reset as "Resets in 4m42s", a quotaResetDelay field or a
// google.rpc.RetryInfo retryDelay; all are Go-style durations.
var resetDelayPattern = regexp.MustCompile(`(?i)(?:\bresets in |\bquotaResetDelay"?\s*:\s*"?|\bretryDelay"?\s*:\s*"?)((?:\d{1,9}(?:\.\d{1,9})?(?:ns|us|µs|μs|ms|h|m|s))+)(?:$|[\s,;"'}\])]|\.(?:$|\s))`)

// ResetDelay returns a bounded (1 s – 7 days) reset delay stated in text, or 0.
func ResetDelay(text string) time.Duration {
	if len(text) > 16*1024 {
		text = text[:16*1024]
	}
	m := resetDelayPattern.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	d, err := time.ParseDuration(strings.ReplaceAll(m[1], "μs", "µs"))
	if err != nil || d < time.Second || d > 7*24*time.Hour {
		return 0
	}
	return d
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
