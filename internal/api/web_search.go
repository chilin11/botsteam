package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

var defaultWebSearchHTTP = newWebSearchHTTP()

func newWebSearchHTTP() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxConnsPerHost = 4
	return &http.Client{
		Transport:     transport,
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type webSearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

func (s *Server) serveWebSearch(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	var args struct {
		Query string `json:"query"`
		Limit *int   `json:"limit"`
	}
	if json.Unmarshal(raw, &args) != nil {
		writeError(w, 400, "invalid web search arguments")
		return
	}
	limit := 5
	if args.Limit != nil {
		limit = *args.Limit
	}
	query := strings.TrimSpace(args.Query)
	if query == "" || utf8.RuneCountInString(query) > 300 || strings.IndexFunc(query, unicode.IsControl) >= 0 || limit < 1 || limit > 8 {
		writeError(w, 400, "web search requires a public query of 1–300 characters and a limit of 1–8")
		return
	}
	cfg, err := loadWebSearchConfig(s.webSearchConfigPath())
	if err != nil {
		if cfg.Provider == searchBrave && cfg.validate() != nil {
			writeError(w, 500, "Brave Search API key is missing or invalid; configure it in Settings > Providers")
		} else {
			writeError(w, 500, "Web search provider is not configured correctly or settings are unreadable; check Settings > Providers")
		}
		return
	}
	provider, endpoint := "Keenable", keenableSearchURL
	if cfg.Provider == searchBrave {
		provider, endpoint = "Brave Search", braveSearchURL
	}
	// The host performs this lookup even for an SSH project. Freeze the
	// destination before consent; no key, query or HTTP request traverses SSH.
	if err := s.services.Permissions.Ask(ctx, run, "network", endpoint, "Send the query from the BotsTeam host to "+provider+". Use only public search terms."); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	client := s.webSearchHTTP
	if client == nil {
		client = defaultWebSearchHTTP
	}
	var results []webSearchResult
	if cfg.Provider == searchBrave {
		results, err = braveSearch(ctx, client, cfg.APIKey, query, limit)
	} else {
		results, err = s.keenableSearch(ctx, client, cfg, query, limit)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	response := map[string]any{"provider": provider, "results": results}
	if len(results) == 0 {
		response["status"] = "no_results"
	}
	writeJSON(w, 200, response)
}

// Transport errors can contain the full request URL, query or proxy credentials.
func searchTransportError(provider string, err error) error {
	var timeout net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return errors.New(provider + " request timed out")
	case errors.Is(err, context.Canceled):
		return errors.New(provider + " request canceled")
	default:
		return errors.New(provider + " network transport failed")
	}
}

func searchResultURL(u *url.URL, err error) string {
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || len(u.String()) > 2048 {
		return ""
	}
	return u.String()
}

type searchRow struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Snippet     string `json:"snippet"`
}

func searchResults(rows []searchRow, limit int) []webSearchResult {
	out := make([]webSearchResult, 0, limit)
	seen := make(map[string]bool)
	for _, row := range rows {
		u, err := url.Parse(row.URL)
		link := searchResultURL(u, err)
		title := strings.TrimSpace(row.Title)
		if link == "" || title == "" || seen[link] {
			continue
		}
		seen[link] = true
		if row.Snippet == "" {
			row.Snippet = row.Description
		}
		out = append(out, webSearchResult{Title: store.BoundText(title, 240), URL: link, Snippet: store.BoundText(strings.TrimSpace(row.Snippet), 360)})
		if len(out) == limit {
			break
		}
	}
	return out
}
