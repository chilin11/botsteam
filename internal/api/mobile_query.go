package api

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"botsteam/internal/store"
)

type mobileSession struct {
	CSRF       string              `json:"csrf"`
	Remote     bool                `json:"remote,omitempty"`
	MobileSync *mobileCapabilities `json:"mobile_sync,omitempty"`
}

type mobileCapabilities struct {
	store.MobileHistory
	Versions []int    `json:"versions"`
	Features []string `json:"features"`
}

func (s *Server) writeSession(w http.ResponseWriter, r *http.Request, csrf string, remote bool) {
	body := mobileSession{CSRF: csrf, Remote: remote}
	if r.Method == http.MethodGet && s.store != nil {
		h, err := s.store.MobileHistory(r.Context())
		if err != nil {
			writeError(w, 503, "history unavailable")
			return
		}
		body.MobileSync = &mobileCapabilities{h, []int{1}, []string{"turn_snapshot", "scoped_stream", "delta_merge", "thinking_detail", "gzip_json"}}
	}
	writeJSON(w, 200, body)
}

func mobileError(w http.ResponseWriter, status int, code string) {
	body := map[string]any{"code": code, "error": strings.ReplaceAll(code, "_", " ")}
	if status == 409 {
		body["reset"] = true
	}
	writeJSON(w, status, body)
}
func mobileFailure(w http.ResponseWriter, err error) {
	var over *store.MobileWindowError
	switch {
	case errors.Is(err, store.ErrMobileScope):
		mobileError(w, 404, "scope_not_found")
	case errors.Is(err, sql.ErrNoRows):
		mobileError(w, 404, "anchor_not_found")
	case errors.Is(err, store.ErrMobileEpoch):
		mobileError(w, 409, "history_epoch_changed")
	case errors.Is(err, store.ErrMobileCursor):
		mobileError(w, 409, "cursor_ahead")
	case errors.Is(err, store.ErrThinkingUnavailable):
		mobileError(w, 410, "thinking_unavailable")
	case errors.Is(err, store.ErrTurnTooLarge):
		mobileError(w, 422, "turn_too_large")
	case errors.As(err, &over):
		writeJSON(w, 422, map[string]any{"code": "active_window_too_large", "error": over.Error(), "roots": over.Roots})
	default:
		mobileError(w, 500, "sync_unavailable")
	}
}
func mobileQuery(w http.ResponseWriter, r *http.Request, extra ...string) (store.MobileScope, url.Values, bool) {
	var m store.MobileScope
	fail := func(code string) (store.MobileScope, url.Values, bool) {
		mobileError(w, 400, code)
		return m, nil, false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return fail("invalid_sync_query")
	}
	if !q.Has("v") || len(q["v"]) == 1 && q.Get("v") != "1" {
		return fail("unsupported_sync_version")
	}
	allowed := map[string]bool{"v": true, "channel": true, "conversation_id": true, "project_id": true, "direct_employee_id": true, "history_epoch": true}
	for _, key := range extra {
		allowed[key] = true
	}
	for k, values := range q {
		if !allowed[k] || len(values) > 1 && k != "refresh_root_id" || len(values) > 32 {
			return fail("invalid_sync_query")
		}
		for _, v := range values {
			if !utf8.ValidString(v) || len(v) > 512 || strings.TrimSpace(v) != v || strings.ContainsAny(v, "\x00\r\n") || v == "" && k != "conversation_id" {
				return fail("invalid_sync_query")
			}
		}
	}
	m = store.MobileScope{ProjectID: q.Get("project_id"), ConversationID: q.Get("conversation_id"), Channel: q.Get("channel"), DirectEmployeeID: q.Get("direct_employee_id")}
	if !m.Valid() || !q.Has("conversation_id") || m.Channel == "project" && q.Has("direct_employee_id") {
		return fail("invalid_scope")
	}
	return m, q, true
}
func mobileNumber(raw string) (int64, bool) {
	n, err := strconv.ParseUint(raw, 10, 63)
	return int64(n), err == nil
}
