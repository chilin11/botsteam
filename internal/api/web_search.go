package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"golang.org/x/net/html"
)

const (
	duckSearchURL = "https://html.duckduckgo.com/html/"
	maxSearchHTML = 512 << 10
	// DuckDuckGo answers GET requests and non-browser user agents with a 202
	// anomaly (bot-check) page; the HTML endpoint's own form POST with a
	// browser-style agent returns ordinary results.
	duckSearchUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
)

var (
	defaultWebSearchHTTP = newWebSearchHTTP()
	errSearchBlocked     = errors.New("DuckDuckGo blocked the search or requires verification; do not retry automatically")
	errSearchLimited     = errors.New("DuckDuckGo is rate limiting searches; do not retry automatically")
	errSearchFailed      = errors.New("DuckDuckGo search is temporarily unavailable")
	errSearchFormat      = errors.New("DuckDuckGo returned an unrecognized search page")
)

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
		writeError(w, 500, "could not read web search settings")
		return
	}
	provider, endpoint := "DuckDuckGo", duckSearchURL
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
		results, err = duckSearch(ctx, client, query, limit)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"provider": provider, "results": results})
}

func duckSearch(ctx context.Context, client *http.Client, query string, limit int) ([]webSearchResult, error) {
	form := url.Values{"q": {query}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, duckSearchURL, strings.NewReader(form))
	if err != nil {
		return nil, errSearchFailed
	}
	req.Header.Set("User-Agent", duckSearchUA)
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := client.Do(req)
	if err != nil {
		return nil, errSearchFailed // do not echo the query embedded in *url.Error
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusAccepted, http.StatusForbidden:
		return nil, errSearchBlocked
	case http.StatusTooManyRequests:
		return nil, errSearchLimited
	case http.StatusOK:
	default:
		return nil, errSearchFailed
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxSearchHTML+1))
	if err != nil || len(body) > maxSearchHTML {
		return nil, errSearchFailed
	}
	return parseDuckResults(body, limit)
}

func parseDuckResults(body []byte, limit int) ([]webSearchResult, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, errSearchFormat
	}
	out := make([]webSearchResult, 0, limit)
	seen := make(map[string]bool)
	var noResults bool
	for n := range doc.Descendants() {
		if hasHTMLClass(n, "anomaly-modal") || strings.HasPrefix(htmlAttr(n, "id"), "anomaly-modal") {
			return nil, errSearchBlocked
		}
		noResults = noResults || hasHTMLClass(n, "no-results") || hasHTMLClass(n, "result--no-result")
		if len(out) == limit || n.Data != "div" || !hasHTMLClass(n, "result") || hasHTMLClass(n, "result--ad") {
			continue
		}
		var result webSearchResult
		for item := range n.Descendants() {
			switch {
			case item.Type == html.ElementNode && item.Data == "a" && hasHTMLClass(item, "result__a"):
				result.Title = searchText(item, 240)
				result.URL = duckResultURL(htmlAttr(item, "href"))
			case hasHTMLClass(item, "result__snippet"):
				result.Snippet = searchText(item, 360)
			}
		}
		if result.URL != "" && result.Title != "" && !seen[result.URL] {
			seen[result.URL] = true
			out = append(out, result)
		}
	}
	if len(out) == 0 && !noResults {
		return nil, errSearchFormat
	}
	return out, nil
}

func duckResultURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Path == "/l/" && (u.Host == "" || u.Host == "duckduckgo.com" || u.Host == "html.duckduckgo.com") {
		u, err = url.Parse(u.Query().Get("uddg"))
	}
	return searchResultURL(u, err)
}

func searchResultURL(u *url.URL, err error) string {
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || len(u.String()) > 2048 {
		return ""
	}
	return u.String()
}

func htmlAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasHTMLClass(n *html.Node, class string) bool {
	for field := range strings.FieldsSeq(htmlAttr(n, "class")) {
		if field == class {
			return true
		}
	}
	return false
}

func searchText(n *html.Node, maxBytes int) string {
	var text strings.Builder
	for part := range n.Descendants() {
		if part.Type == html.TextNode {
			text.WriteString(part.Data)
		}
	}
	return store.BoundText(strings.Join(strings.Fields(text.String()), " "), maxBytes)
}
