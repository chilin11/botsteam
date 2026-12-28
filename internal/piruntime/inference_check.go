package piruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type InferenceCheck struct {
	OK         bool   `json:"ok"`
	Code       string `json:"code"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
}

// One explicit, stateless request. Neither provider output nor request errors
// (which may contain credentials or URLs) are returned to the renderer.
func CheckInference(parent context.Context, api, base, key, model string, bearer bool) InferenceCheck {
	invalid := InferenceCheck{Code: "invalid"}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || strings.Contains(base, "#") {
		return invalid
	}
	if strings.TrimSpace(model) == "" || len(model) > 1024 || strings.IndexFunc(model, unicode.IsControl) >= 0 {
		return invalid
	}
	u.Path = strings.TrimRight(u.Path, "/")
	const prompt = "Reply with OK."
	const limit = 64
	message := []map[string]string{{"role": "user", "content": prompt}}
	var body map[string]any
	switch api {
	case "openai-completions":
		u.Path += "/chat/completions"
		body = map[string]any{"model": model, "messages": message, "max_tokens": limit}
	case "openai-responses":
		u.Path += "/responses"
		body = map[string]any{"model": model, "input": prompt, "max_output_tokens": limit, "store": false}
	case "anthropic-messages":
		if !strings.HasSuffix(u.Path, "/v1") {
			u.Path += "/v1"
		}
		u.Path += "/messages"
		body = map[string]any{"model": model, "messages": message, "max_tokens": limit}
	case "google-generative-ai":
		id := strings.TrimPrefix(model, "models/")
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\%?#:") {
			return invalid
		}
		if u.Path == "" {
			u.Path = "/v1beta"
		}
		u.Path += "/models/" + id + ":generateContent"
		body = map[string]any{"contents": []any{map[string]any{"parts": []any{map[string]string{"text": prompt}}}}, "generationConfig": map[string]int{"maxOutputTokens": limit}}
	default:
		return invalid
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return invalid
	}
	req.Header.Set("Content-Type", "application/json")
	if api == "anthropic-messages" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	if key != "" {
		switch {
		case api == "anthropic-messages" && !bearer:
			req.Header.Set("x-api-key", key)
		case api == "google-generative-ai":
			req.Header.Set("x-goog-api-key", key)
		default:
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return InferenceCheck{Code: "timeout"}
		}
		return InferenceCheck{Code: "network"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return InferenceCheck{Code: "http", HTTPStatus: resp.StatusCode}
	}
	const maxBytes = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(raw) > maxBytes || !confirmedReply(api, raw) {
		return InferenceCheck{Code: "unconfirmed"}
	}
	return InferenceCheck{OK: true, Code: "confirmed"}
}

func confirmedReply(api string, raw []byte) bool {
	type part struct {
		Type, Text string
		Thought    bool
	}
	var reply struct {
		Error        json.RawMessage
		Role, Status string
		StopReason   string `json:"stop_reason"`
		Choices      []struct {
			Finish  string `json:"finish_reason"`
			Message struct{ Role, Content string }
		}
		Output []struct {
			Type, Role, Status string
			Content            []part
		}
		Content    []part
		Candidates []struct {
			FinishReason string
			Content      struct {
				Role  string
				Parts []part
			}
		}
	}
	if json.Unmarshal(raw, &reply) != nil || len(reply.Error) > 0 && string(reply.Error) != "null" {
		return false
	}
	ok := func(s string) bool { return strings.EqualFold(strings.TrimSpace(s), "OK") }
	// Some compatible endpoints omit lifecycle fields. Explicit contrary evidence wins.
	matches := func(value, expected string) bool { return value == "" || value == expected }
	switch api {
	case "openai-completions":
		if len(reply.Choices) == 0 {
			return false
		}
		choice := reply.Choices[0]
		return matches(choice.Finish, "stop") && matches(choice.Message.Role, "assistant") && ok(choice.Message.Content)
	case "openai-responses":
		if !matches(reply.Status, "completed") {
			return false
		}
		for _, item := range reply.Output {
			if item.Type == "message" && matches(item.Role, "assistant") && matches(item.Status, "completed") {
				for _, p := range item.Content {
					if p.Type == "output_text" && ok(p.Text) {
						return true
					}
				}
			}
		}
	case "anthropic-messages":
		if !matches(reply.Role, "assistant") || !matches(reply.StopReason, "end_turn") {
			return false
		}
		for _, p := range reply.Content {
			if p.Type == "text" && ok(p.Text) {
				return true
			}
		}
	case "google-generative-ai":
		if len(reply.Candidates) > 0 && matches(reply.Candidates[0].FinishReason, "STOP") && matches(reply.Candidates[0].Content.Role, "model") {
			for _, p := range reply.Candidates[0].Content.Parts {
				if !p.Thought && ok(p.Text) {
					return true
				}
			}
		}
	}
	return false
}
