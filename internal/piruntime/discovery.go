package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ProbeModelsWithAuth never follows redirects or resolves untrusted pagination URLs.
// bearerAuth is an explicit gateway option, not a fallback after auth failure.
func ProbeModelsWithAuth(ctx context.Context, apiType, baseURL, apiKey string, bearerAuth bool) ([]ModelSpec, error) {
	if apiType == "" {
		apiType = "openai-completions"
	}
	switch apiType {
	case "openai-completions", "openai-responses", "anthropic-messages", "google-generative-ai":
	default:
		return nil, errors.New("model discovery is unavailable for this protocol; add exact model IDs manually")
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return discoverModelCatalog(ctx, client, apiType, baseURL, apiKey, bearerAuth)
}

func discoverModelsForAPI(ctx context.Context, client *http.Client, apiType, base, key string) ([]ModelSpec, error) {
	return discoverModelCatalog(ctx, client, apiType, base, key, false)
}

func discoveryPaths(apiType string, base *url.URL) []string {
	path := strings.TrimRight(base.Path, "/")
	for _, suffix := range []string{"/chat/completions", "/responses", "/messages"} {
		path = strings.TrimSuffix(path, suffix)
	}
	if strings.HasSuffix(path, "/models") {
		return []string{path}
	}
	if apiType == "anthropic-messages" && !strings.HasSuffix(path, "/v1") {
		return []string{path + "/v1/models", path + "/models"}
	}
	if apiType == "google-generative-ai" && path == "" {
		return []string{"/v1beta/models"}
	}
	if path == "" {
		return []string{"/models", "/v1/models"}
	}
	return []string{path + "/models"}
}

func discoverModelCatalog(parent context.Context, client *http.Client, apiType, base, key string, bearer bool) ([]ModelSpec, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid provider Base URL: use HTTP(S) without credentials, query, or fragment")
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	paths := discoveryPaths(apiType, u)
	models := make(map[string]ModelSpec)
	cursor := ""
	for page := 0; page < 20; page++ {
		var body []byte
		for index, path := range paths {
			target := *u
			target.Path, target.RawPath = path, ""
			query := target.Query()
			if apiType == "anthropic-messages" {
				query.Set("limit", "1000")
				if cursor != "" {
					query.Set("after_id", cursor)
				}
			}
			if apiType == "google-generative-ai" {
				query.Set("pageSize", "1000")
				if cursor != "" {
					query.Set("pageToken", cursor)
				}
			}
			target.RawQuery = query.Encode()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
			if err != nil {
				return nil, errors.New("cannot create model discovery request")
			}
			switch apiType {
			case "anthropic-messages":
				req.Header.Set("anthropic-version", "2023-06-01")
				if bearer {
					req.Header.Set("Authorization", "Bearer "+key)
				} else if key != "" {
					req.Header.Set("x-api-key", key)
				}
			case "google-generative-ai":
				if key != "" {
					req.Header.Set("x-goog-api-key", key)
				}
			default:
				if key != "" {
					req.Header.Set("Authorization", "Bearer "+key)
				}
			}
			resp, err := client.Do(req)
			if err != nil {
				if resp != nil && resp.Body != nil {
					resp.Body.Close()
				}
				return nil, errors.New("provider model discovery request failed; check the address and connection")
			}
			body, err = io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryBytes+1))
			resp.Body.Close()
			if err != nil || len(body) > maxDiscoveryBytes {
				return nil, errors.New("model discovery response exceeded its size limit or could not be read")
			}
			if resp.StatusCode != http.StatusOK {
				if (resp.StatusCode == 404 || resp.StatusCode == 405) && index+1 < len(paths) {
					continue
				}
				if resp.StatusCode == 404 || resp.StatusCode == 405 {
					return nil, fmt.Errorf("model list endpoint %s returned HTTP %d; this provider may not expose a model catalog, so add model IDs manually", path, resp.StatusCode)
				}
				return nil, fmt.Errorf("model list endpoint %s returned HTTP %d; check the API key, authentication method, and access rights", path, resp.StatusCode)
			}
			paths = []string{path}
			break
		}
		var data struct {
			Data          []json.RawMessage `json:"data"`
			Models        []json.RawMessage `json:"models"`
			HasMore       bool              `json:"has_more"`
			LastID        string            `json:"last_id"`
			NextPageToken string            `json:"nextPageToken"`
		}
		if json.Unmarshal(body, &data) != nil || (data.Data == nil && data.Models == nil) {
			return nil, errors.New("model discovery returned an unsupported response, not a model catalog")
		}
		items := data.Data
		if items == nil {
			items = data.Models
		}
		if len(items) > 10000 {
			return nil, errors.New("model catalog exceeds the limit")
		}
		lastID := ""
		for _, raw := range items {
			var item struct {
				ID          string   `json:"id"`
				Name        string   `json:"name"`
				DisplayName string   `json:"display_name"`
				GoogleName  string   `json:"displayName"`
				Context     int      `json:"context_length"`
				InputLimit  int      `json:"inputTokenLimit"`
				OutputLimit int      `json:"outputTokenLimit"`
				Methods     []string `json:"supportedGenerationMethods"`
			}
			if json.Unmarshal(raw, &item) != nil {
				return nil, errors.New("invalid model catalog entry")
			}
			if apiType == "google-generative-ai" && len(item.Methods) > 0 {
				chat := false
				for _, method := range item.Methods {
					if method == "generateContent" {
						chat = true
					}
				}
				if !chat {
					continue
				}
			}
			var model ModelSpec
			if json.Unmarshal(raw, &model) != nil {
				return nil, errors.New("invalid model catalog metadata")
			}
			if apiType == "google-generative-ai" {
				model.ID = strings.TrimPrefix(item.Name, "models/")
			}
			if strings.TrimSpace(model.ID) == "" || len(model.ID) > 1024 {
				return nil, errors.New("invalid discovered model ID")
			}
			lastID = model.ID
			if item.DisplayName != "" {
				model.Name = item.DisplayName
			}
			if item.GoogleName != "" {
				model.Name = item.GoogleName
			}
			if model.Name == "" {
				model.Name = model.ID
			}
			if model.ContextWindow == 0 {
				if item.Context > 0 {
					model.ContextWindow = item.Context
				} else if item.InputLimit > 0 {
					model.ContextWindow = item.InputLimit
				}
			}
			if model.MaxTokens == 0 && item.OutputLimit > 0 {
				model.MaxTokens = item.OutputLimit
			}
			capacity := catalogCapacity(raw)
			if model.ContextWindow == 0 {
				model.ContextWindow = capacity.ContextWindow
			}
			if model.MaxTokens == 0 {
				model.MaxTokens = capacity.MaxTokens
			}
			if model.ContextWindow > 1000000000 || model.MaxTokens > 1000000000 || model.ContextWindow < 0 || model.MaxTokens < 0 {
				return nil, errors.New("invalid model capacity metadata")
			}
			// Catalog responses must not supply headers, endpoint overrides, or app preferences.
			clean := map[string]any{"id": model.ID, "name": model.Name}
			if model.ContextWindow > 0 {
				clean["contextWindow"] = model.ContextWindow
			}
			if model.MaxTokens > 0 {
				clean["maxTokens"] = model.MaxTokens
			}
			clean["reasoning"] = model.Reasoning
			if model.ThinkingLevelMap != nil {
				clean["thinkingLevelMap"] = model.ThinkingLevelMap
			}
			encoded, _ := json.Marshal(clean)
			_ = json.Unmarshal(encoded, &model)
			if _, exists := models[model.ID]; !exists {
				models[model.ID] = model
			}
			if len(models) > 10000 {
				return nil, errors.New("model catalog exceeds the limit")
			}
		}
		next := data.NextPageToken
		if data.HasMore {
			next = data.LastID
			if next == "" {
				next = lastID
			}
		}
		if next == "" {
			list := make([]ModelSpec, 0, len(models))
			for _, model := range models {
				list = append(list, model)
			}
			sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
			return list, nil
		}
		if next == cursor || len(next) > 4096 {
			return nil, errors.New("invalid model catalog pagination cursor")
		}
		cursor = next
	}
	return nil, errors.New("model catalog pagination exceeds its limit")
}

// Explicit metadata fields used by compatible catalogs, never name-based guesses.
func catalogCapacity(raw json.RawMessage) CapacityDefaults {
	var root map[string]json.RawMessage
	_ = json.Unmarshal(raw, &root)
	get := func(paths ...string) int {
		for _, path := range paths {
			parts := strings.Split(path, ".")
			obj := root
			for _, part := range parts[:len(parts)-1] {
				var nested map[string]json.RawMessage
				_ = json.Unmarshal(obj[part], &nested)
				obj = nested
			}
			var value int
			if json.Unmarshal(obj[parts[len(parts)-1]], &value) == nil && value > 0 && value <= 1000000000 {
				return value
			}
		}
		return 0
	}
	return CapacityDefaults{ContextWindow: get("context_window", "context_length", "max_context_tokens", "limits.context", "limit.context", "limits.input", "limit.input"), MaxTokens: get("max_output_tokens", "max_completion_tokens", "maxOutputTokens", "top_provider.max_completion_tokens", "limits.output", "limit.output"), Source: "provider"}
}
