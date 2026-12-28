package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const keenableSearchURL = "https://api.keenable.ai/mcp"
const keenableProtocol = "2025-06-18"

var (
	errKeenableKey    = errors.New("Keenable rejected the API key or subscription; check Settings > Providers")
	errKeenableLimit  = errors.New("Keenable is rate limiting requests; do not retry automatically. Check quota in Settings > Providers")
	errKeenableFailed = errors.New("Keenable is temporarily unavailable")
	errKeenableFormat = errors.New("Keenable returned an invalid search response")
)

// Only the stateless handshake is reusable. Never share a session, key or
// search result between runs. Each search still requires its own approval.
type keenableHandshake struct {
	mu       sync.Mutex
	ready    bool
	revision int
}

type keenableClient struct {
	http    *http.Client
	key     string
	session string
}

func (c *keenableClient) request(ctx context.Context, method string, id int, params any, dest any) error {
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != 0 {
		message["id"], message["params"] = id, params
	}
	body, err := json.Marshal(message)
	if err != nil {
		return errKeenableFailed
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, keenableSearchURL, bytes.NewReader(body))
	if err != nil {
		return errKeenableFailed
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.key != "" {
		req.Header.Set("X-API-Key", c.key)
	}
	if method != "initialize" {
		req.Header.Set("MCP-Protocol-Version", keenableProtocol)
	}
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return searchTransportError("Keenable", err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
		return errKeenableKey
	case http.StatusTooManyRequests:
		return errKeenableLimit
	case http.StatusAccepted, http.StatusNoContent:
		if id == 0 {
			return nil
		}
		return errKeenableFormat
	case http.StatusOK:
	default:
		return errKeenableFailed
	}
	if id == 0 {
		return nil
	}
	const maxJSON = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxJSON+1))
	if err != nil {
		return searchTransportError("Keenable", err)
	}
	var reply struct {
		Version string          `json:"jsonrpc"`
		ID      int             `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	if len(raw) > maxJSON || json.Unmarshal(raw, &reply) != nil || reply.Version != "2.0" || reply.ID != id || reply.Error != nil || json.Unmarshal(reply.Result, dest) != nil {
		return errKeenableFormat
	}
	if method == "initialize" {
		c.session = res.Header.Get("Mcp-Session-Id")
	}
	return nil
}

func (h *keenableHandshake) initialize(ctx context.Context, c *keenableClient, revision int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ready && h.revision == revision {
		return nil
	}
	params := map[string]any{"protocolVersion": keenableProtocol, "capabilities": struct{}{}, "clientInfo": map[string]string{"name": "BotsTeam", "version": "1.0"}}
	var hello struct {
		Version string `json:"protocolVersion"`
	}
	if err := c.request(ctx, "initialize", 1, params, &hello); err != nil {
		return err
	}
	if hello.Version != keenableProtocol {
		return errKeenableFormat
	}
	if err := c.request(ctx, "notifications/initialized", 0, nil, nil); err != nil {
		return err
	}
	h.ready, h.revision = c.session == "", revision
	return nil
}

func (s *Server) keenableCallBlocks(ctx context.Context, client *http.Client, cfg webSearchConfig, name string, args map[string]any) ([]string, error) {
	timeout := 15 * time.Second
	if name == "fetch_page_content" {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := &keenableClient{http: client, key: cfg.KeenableKey}
	if err := s.keenable.initialize(ctx, c, cfg.Revision); err != nil {
		return nil, err
	}
	args["output_format"] = "json"
	params := map[string]any{"name": name, "arguments": args}
	var result struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := c.request(ctx, "tools/call", 2, params, &result); err != nil {
		return nil, err
	}
	if result.IsError {
		if len(result.Content) > 0 {
			message := result.Content[0].Text
			if name == "fetch_page_content" {
				if err := fetchPageFailure(message); err != nil {
					return nil, err
				}
			}
			code, _, _ := strings.Cut(message, ":")
			switch code {
			case "rate_limited", "rate_limit_exceeded":
				return nil, errKeenableLimit
			case "invalid_api_key", "insufficient_credits", "public_domain_requires_api_key":
				return nil, errKeenableKey
			}
		}
		return nil, errKeenableFailed
	}
	if len(result.Content) == 0 {
		return nil, errKeenableFormat
	}
	blocks := make([]string, 0, len(result.Content))
	for _, block := range result.Content {
		if block.Type != "text" {
			return nil, errKeenableFormat
		}
		blocks = append(blocks, block.Text)
	}
	return blocks, nil
}

func (s *Server) keenableCall(ctx context.Context, client *http.Client, cfg webSearchConfig, name string, args map[string]any, dest any) error {
	blocks, err := s.keenableCallBlocks(ctx, client, cfg, name, args)
	if err != nil {
		return err
	}
	if len(blocks) != 1 || json.Unmarshal([]byte(blocks[0]), dest) != nil {
		return errKeenableFormat
	}
	return nil
}

func (s *Server) keenableSearch(ctx context.Context, client *http.Client, cfg webSearchConfig, query string, limit int) ([]webSearchResult, error) {
	var page struct {
		Results []searchRow `json:"results"`
	}
	args := map[string]any{"query": query, "max_results": limit, "snippet_max_length": 360}
	if err := s.keenableCall(ctx, client, cfg, "search_web_pages", args, &page); err != nil {
		return nil, err
	}
	if page.Results == nil {
		return nil, errKeenableFormat
	}
	return searchResults(page.Results, limit), nil
}
