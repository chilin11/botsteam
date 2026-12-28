package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

const (
	maxFetchPromptRunes = 2000
	maxBatchFetchFree   = 10
	maxBatchFetchKeyed  = 20
	maxBatchFetchRunes  = 64000
)

var (
	publicWebName   = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?:[a-z]{2,63}|xn--[a-z0-9-]{1,59})$`)
	privateWebParam = regexp.MustCompile(`(?i)(?:^|[-_.])(?:auth|authorization|password|passwd|secret|token|session|sessionid|cookie|credential|key|apikey|signature|sig|code|jwt|access_token|accesskeyid|securitytoken)$`)
	errFetchBlocked = errors.New("Keenable could not read this page: access denied or verification required; do not retry or bypass")
	errFetchMissing = errors.New("Keenable could not read this page: no readable content or indexed copy available")
)

// The only outbound destination is the fixed MCP host. Do not resolve user
// input on the workbench or forward credentials, fragments or local addresses.
func publicFetchURL(raw string) *url.URL {
	if len(raw) > 2048 || strings.ContainsAny(raw, "\\ \t\r\n") {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	if len(host) > 253 || !publicWebName.MatchString(host) || strings.HasSuffix(u.Host, ":") {
		return nil
	}
	if port := u.Port(); port != "" && !(port == "443" && u.Scheme == "https" || port == "80" && u.Scheme == "http") {
		return nil
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".lan", ".home", ".home.arpa", ".test", ".invalid", ".onion", ".corp"} {
		if strings.HasSuffix(host, suffix) {
			return nil
		}
	}
	u.Fragment, u.RawFragment = "", ""
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil
	}
	for name := range query {
		if privateWebParam.MatchString(name) {
			return nil
		}
	}
	decoded, err := url.QueryUnescape(u.String())
	if err != nil || strings.Contains(decoded, "\\") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 || permissions.RedactAuditText(decoded) != decoded || len(u.String()) > 2048 {
		return nil
	}
	return u
}

func validFetchPrompt(prompt string) bool {
	if utf8.RuneCountInString(prompt) > maxFetchPromptRunes {
		return false
	}
	for _, r := range prompt {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return false
		}
	}
	return permissions.RedactAuditText(prompt) == prompt
}

func fetchPageFailure(message string) error {
	// Single-URL MCP failures include the URL and request ID in their text.
	// Only translate documented error codes, never pass the message through.
	for _, code := range []string{"target_blocked", "target_timeout", "rate_limited", "rate_limit_exceeded", "invalid_url", "no_content", "not_stored", "public_domain_requires_api_key", "insufficient_credits"} {
		if !strings.HasPrefix(message, code+":") && !strings.Contains(message, "("+code+")") {
			continue
		}
		switch code {
		case "target_blocked":
			return errFetchBlocked
		case "target_timeout":
			return searchTransportError("Keenable", context.DeadlineExceeded)
		case "rate_limited", "rate_limit_exceeded":
			return errKeenableLimit
		case "invalid_url":
			return errors.New("web_fetch requires a public URL accepted by Keenable")
		case "no_content", "not_stored":
			return errFetchMissing
		case "public_domain_requires_api_key", "insufficient_credits":
			return errKeenableKey
		}
	}
	return nil
}

func safeFetchErrorCode(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	for _, code := range []string{"target_blocked", "target_timeout", "rate_limited", "rate_limit_exceeded", "invalid_url", "no_content", "not_stored", "public_domain_requires_api_key", "insufficient_credits"} {
		if low == code || strings.HasPrefix(low, code+":") || strings.Contains(low, "("+code+")") {
			if code == "rate_limit_exceeded" {
				return "rate_limited"
			}
			if code == "public_domain_requires_api_key" || code == "insufficient_credits" {
				return "key_required"
			}
			return code
		}
	}
	return "fetch_failed"
}

type fetchedPage struct {
	Status      string `json:"status"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Content     string `json:"content"`
	Truncated   bool   `json:"truncated"`
	TotalChars  int    `json:"total_chars,omitempty"`
	PublishedAt string `json:"published_at,omitempty"`
	AcquiredAt  string `json:"acquired_at,omitempty"`
	Error       string `json:"error,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
}

type fetchedPageItem struct {
	Index       int    `json:"index"`
	Status      string `json:"status"`
	URL         string `json:"url"`
	Title       string `json:"title,omitempty"`
	Format      string `json:"format,omitempty"`
	Content     string `json:"content,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
	TotalChars  int    `json:"total_chars,omitempty"`
	PublishedAt string `json:"published_at,omitempty"`
	AcquiredAt  string `json:"acquired_at,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
}

func parseKeenableFetchPages(blocks []string) ([]fetchedPage, error) {
	var pages []fetchedPage
	for _, block := range blocks {
		trimmed := bytes.TrimSpace([]byte(block))
		if len(trimmed) == 0 {
			return nil, errKeenableFormat
		}
		if trimmed[0] == '[' {
			var arr []fetchedPage
			if json.Unmarshal(trimmed, &arr) != nil {
				return nil, errKeenableFormat
			}
			pages = append(pages, arr...)
			continue
		}
		var env struct {
			Results []fetchedPage `json:"results"`
			Pages   []fetchedPage `json:"pages"`
		}
		if json.Unmarshal(trimmed, &env) == nil && (env.Results != nil || env.Pages != nil) {
			pages = append(pages, env.Results...)
			pages = append(pages, env.Pages...)
			continue
		}
		var single fetchedPage
		if json.Unmarshal(trimmed, &single) != nil || (single.Status == "" && single.URL == "") {
			return nil, errKeenableFormat
		}
		pages = append(pages, single)
	}
	if len(pages) == 0 {
		return nil, errKeenableFormat
	}
	return pages, nil
}

func (s *Server) serveWebFetch(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	args := struct {
		URL         string   `json:"url"`
		URLs        []string `json:"urls"`
		Prompt      string   `json:"prompt"`
		MaxChars    int      `json:"max_chars"`
		MaxAgeHours *int     `json:"max_age_hours"`
	}{MaxChars: 12000}
	if json.Unmarshal(raw, &args) != nil || args.MaxChars < 1 || args.MaxChars > 20000 || args.MaxAgeHours != nil && (*args.MaxAgeHours < -1 || *args.MaxAgeHours > 720) {
		writeError(w, 400, "web_fetch requires max_chars 1–20000 and max_age_hours -1–720 when supplied")
		return
	}
	hasSingle := strings.TrimSpace(args.URL) != ""
	hasBatch := len(args.URLs) > 0
	if hasSingle == hasBatch {
		writeError(w, 400, "web_fetch requires exactly one of url or urls")
		return
	}
	prompt := strings.TrimSpace(args.Prompt)
	if prompt != "" && !validFetchPrompt(prompt) {
		writeError(w, 400, "web_fetch prompt must be <=2000 characters without control characters or credentials")
		return
	}

	rawURLs := args.URLs
	if hasSingle {
		rawURLs = []string{args.URL}
	}
	cfg, err := loadWebSearchConfig(s.webSearchConfigPath())
	if err != nil || cfg.Provider != searchKeenable {
		writeError(w, 409, "Keenable page reading is not enabled. Check Settings > Providers; no URL was sent")
		return
	}
	maxURLs := maxBatchFetchFree
	if strings.TrimSpace(cfg.KeenableKey) != "" {
		maxURLs = maxBatchFetchKeyed
	}
	if len(rawURLs) > maxURLs {
		writeError(w, 400, fmt.Sprintf("web_fetch allows at most %d URLs per request with the current Keenable configuration", maxURLs))
		return
	}

	targets := make([]*url.URL, 0, len(rawURLs))
	targetStrs := make([]string, 0, len(rawURLs))
	seenURL := map[string]bool{}
	hosts := []string{}
	for _, rawU := range rawURLs {
		u := publicFetchURL(rawU)
		if u == nil {
			writeError(w, 400, "web_fetch requires public HTTP(S) domain URLs without credentials, private parameters or nonstandard ports")
			return
		}
		canon := u.String()
		if seenURL[canon] {
			writeError(w, 400, "web_fetch urls must be unique")
			return
		}
		seenURL[canon] = true
		targets = append(targets, u)
		targetStrs = append(targetStrs, canon)
		h := strings.ToLower(u.Hostname())
		if !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	slices.Sort(hosts)

	legacySingle := hasSingle && prompt == ""
	approvalDesc := "Send a public URL on " + hosts[0] + " to Keenable for Markdown extraction. This may consume page credits."
	if !legacySingle {
		mode := "Markdown reading"
		if prompt != "" {
			mode = "targeted provider prompt extraction"
		}
		approvalDesc = fmt.Sprintf("Send %d public URL(s) on %s to Keenable for %s. This may consume page credits.", len(targets), strings.Join(hosts, ", "), mode)
	}
	if err = s.services.Permissions.Ask(ctx, run, "network", keenableSearchURL, approvalDesc); err != nil {
		writeError(w, 403, err.Error())
		return
	}

	client := s.webSearchHTTP
	if client == nil {
		client = defaultWebSearchHTTP
	}
	fetchClient := *client
	fetchClient.Timeout = 25 * time.Second
	params := map[string]any{"urls": targetStrs, "max_chars": args.MaxChars}
	if args.MaxAgeHours != nil {
		params["max_age_hours"] = *args.MaxAgeHours
	}
	if prompt != "" {
		params["prompt"] = prompt
	}

	blocks, err := s.keenableCallBlocks(ctx, &fetchClient, cfg, "fetch_page_content", params)
	if err != nil {
		if errors.Is(err, errKeenableFormat) {
			err = errors.New("Keenable could not read this page: invalid response")
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	pages, err := parseKeenableFetchPages(blocks)
	if err != nil {
		writeError(w, http.StatusBadGateway, "Keenable could not read this page: invalid response")
		return
	}

	if legacySingle {
		if len(pages) != 1 {
			writeError(w, http.StatusBadGateway, "Keenable could not read this page: invalid response")
			return
		}
		page := pages[0]
		source := publicFetchURL(page.URL)
		if page.Status != "ok" || source == nil || page.TotalChars < 0 {
			writeError(w, http.StatusBadGateway, "Keenable could not read this page: invalid response")
			return
		}
		if strings.TrimSpace(page.Content) == "" {
			writeError(w, http.StatusBadGateway, errFetchMissing.Error())
			return
		}
		page.URL = source.String()
		page.Title = store.BoundText(strings.TrimSpace(page.Title), 512)
		page.PublishedAt = store.BoundText(page.PublishedAt, 64)
		page.AcquiredAt = store.BoundText(page.AcquiredAt, 64)
		page.Error, page.ErrorCode = "", ""
		count := utf8.RuneCountInString(page.Content)
		if count > args.MaxChars {
			page.Content = string([]rune(page.Content)[:args.MaxChars])
			page.Truncated = true
		}
		if page.TotalChars > count {
			page.Truncated = true
		}
		writeJSON(w, 200, struct {
			Provider  string `json:"provider"`
			Format    string `json:"format"`
			Untrusted bool   `json:"untrusted"`
			fetchedPage
		}{"Keenable", "markdown", true, page})
		return
	}

	// Align provider pages strictly to requested URLs without cross-item swaps.
	matched := make([]*fetchedPage, len(targets))
	usedRow := make([]bool, len(pages))
	for i, reqURL := range targetStrs {
		for j := range pages {
			if usedRow[j] {
				continue
			}
			if u := publicFetchURL(pages[j].URL); u != nil && u.String() == reqURL {
				matched[i] = &pages[j]
				usedRow[j] = true
				break
			}
		}
	}
	// Fallback match by exact same index only if the provider preserved order and same host.
	if len(pages) == len(targets) {
		for i := range targets {
			if matched[i] != nil || usedRow[i] {
				continue
			}
			if u := publicFetchURL(pages[i].URL); u != nil && strings.EqualFold(u.Hostname(), targets[i].Hostname()) {
				matched[i] = &pages[i]
				usedRow[i] = true
			}
		}
	}

	format := "markdown"
	if prompt != "" {
		format = "provider_extraction"
	}
	remainingRunes := maxBatchFetchRunes
	items := make([]fetchedPageItem, len(targets))
	for i, reqURL := range targetStrs {
		row := matched[i]
		if row == nil {
			items[i] = fetchedPageItem{Index: i, Status: "error", URL: reqURL, ErrorCode: "invalid_response"}
			continue
		}
		source := publicFetchURL(row.URL)
		if row.Status != "ok" {
			errCode := row.ErrorCode
			if errCode == "" {
				errCode = row.Error
			}
			items[i] = fetchedPageItem{Index: i, Status: "error", URL: reqURL, ErrorCode: safeFetchErrorCode(errCode)}
			continue
		}
		if source == nil || row.TotalChars < 0 {
			items[i] = fetchedPageItem{Index: i, Status: "error", URL: reqURL, ErrorCode: "invalid_response"}
			continue
		}
		if strings.TrimSpace(row.Content) == "" {
			items[i] = fetchedPageItem{Index: i, Status: "error", URL: reqURL, ErrorCode: "no_content"}
			continue
		}
		limit := min(args.MaxChars, remainingRunes)
		content := row.Content
		trunc := row.Truncated
		count := utf8.RuneCountInString(content)
		if limit <= 0 {
			content = ""
			trunc = true
		} else if count > limit {
			content = string([]rune(content)[:limit])
			trunc = true
			count = limit
		}
		remainingRunes -= count
		if remainingRunes < 0 {
			remainingRunes = 0
		}
		if row.TotalChars > count {
			trunc = true
		}
		items[i] = fetchedPageItem{
			Index:       i,
			Status:      "ok",
			URL:         source.String(),
			Title:       store.BoundText(strings.TrimSpace(row.Title), 512),
			Format:      format,
			Content:     content,
			Truncated:   trunc,
			TotalChars:  row.TotalChars,
			PublishedAt: store.BoundText(row.PublishedAt, 64),
			AcquiredAt:  store.BoundText(row.AcquiredAt, 64),
		}
	}

	writeJSON(w, 200, struct {
		Provider  string            `json:"provider"`
		Untrusted bool              `json:"untrusted"`
		Items     []fetchedPageItem `json:"items"`
	}{"Keenable", true, items})
}
