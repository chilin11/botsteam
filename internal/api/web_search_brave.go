package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

const braveSearchURL = "https://api.search.brave.com/res/v1/web/search"

var (
	errBraveKey     = errors.New("Brave Search rejected the API key or subscription; check Settings > Providers")
	errBraveLimited = errors.New("Brave Search is rate limiting searches; do not retry automatically")
	errBraveFailed  = errors.New("Brave Search is temporarily unavailable")
)

func braveSearch(ctx context.Context, client *http.Client, key, query string, limit int) ([]webSearchResult, error) {
	params := url.Values{"q": {query}, "count": {strconv.Itoa(limit)}, "text_decorations": {"false"}, "result_filter": {"web"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, braveSearchURL+"?"+params.Encode(), nil)
	if err != nil {
		return nil, errBraveFailed
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", key)
	res, err := client.Do(req)
	if err != nil {
		return nil, searchTransportError("Brave Search", err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
		return nil, errBraveKey
	case http.StatusTooManyRequests:
		return nil, errBraveLimited
	case http.StatusOK:
	default:
		return nil, errBraveFailed
	}
	const maxJSON = 512 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxJSON+1))
	if err != nil {
		return nil, searchTransportError("Brave Search", err)
	}
	var page struct {
		Type string `json:"type"`
		Web  struct {
			Results []searchRow `json:"results"`
		} `json:"web"`
	}
	if len(raw) > maxJSON || json.Unmarshal(raw, &page) != nil || page.Type != "search" {
		return nil, errBraveFailed
	}
	return searchResults(page.Web.Results, limit), nil
}
