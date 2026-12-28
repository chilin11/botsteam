package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"botsteam/internal/store"
)

const (
	notificationTimeout      = 3 * time.Second
	notificationPresencePath = "/api/notifications/presence"
)

type notificationAction struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	SourceID string `json:"source_id"`
	Read     bool   `json:"read"`
	RunID    string `json:"run_id"`
	store.NotificationTarget
}

type notificationInbox struct {
	Version int `json:"version"`
	*store.NotificationResults
	Pending  []notificationAction     `json:"pending"`
	Presence notificationPresenceView `json:"presence"`
}

func (s *Server) registerNotificationRoutes() {
	// Exact paths with explicit method handling also return JSON 405 when the
	// embedded frontend has registered a catch-all static handler.
	route := func(path, method string, handle http.HandlerFunc) {
		s.mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != method {
				w.Header().Set("Allow", method)
				writeError(w, 405, "method not allowed")
				return
			}
			if method == "POST" && r.URL.RawQuery != "" {
				writeError(w, 400, "notification writes do not accept query parameters")
				return
			}
			handle(w, r)
		})
	}
	route("/api/notifications", "GET", s.handleNotificationInbox)
	route("/api/notifications/receipt", "POST", s.handleNotificationReceipt)
	route(notificationPresencePath, "POST", s.handleNotificationPresence)
}

func writeNotificationUnavailable(w http.ResponseWriter) {
	writeError(w, 503, "notifications temporarily unavailable; retry later")
}

func notificationHexID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Opaque references are not a free-text channel (e.g. for paths or commands).
func notificationReference(s string) bool {
	if len(s) > 192 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func validNotificationActionID(id string) bool {
	kind, source, found := strings.Cut(id, ":")
	if !found || source == "" {
		return false
	}
	switch kind {
	case "p", "q", "c":
		return notificationReference(source)
	case "l":
		loop, task, found := strings.Cut(source, ":")
		return found && loop != "" && task != "" && notificationReference(loop) && notificationReference(task)
	}
	return false
}

// Unlike the generic decoder, enforce exact field spellings, no duplicate
// keys, and no nulls standing in for absent mutually exclusive fields.
func decodeNotificationObject(w http.ResponseWriter, r *http.Request, fields map[string]any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return false
	}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return false
		}
		name, ok := token.(string)
		target, known := fields[name]
		if !ok || !known {
			return false
		}
		delete(fields, name)
		var raw json.RawMessage
		if d.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, target) != nil {
			return false
		}
	}
	token, err = d.Token()
	return err == nil && token == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

func (s *Server) handleNotificationInbox(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) > 1 || len(query) == 1 && len(query["cursor"]) != 1 {
		writeError(w, 400, "only a single global cursor is supported")
		return
	}
	cursor := query.Get("cursor")
	if len(query) != 0 {
		if _, _, err := store.ParseTaskNotificationCursor(cursor); err != nil {
			writeError(w, 400, err.Error())
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), notificationTimeout)
	defer cancel()
	inbox, err := s.notificationInbox(ctx, cursor)
	if err != nil {
		writeNotificationUnavailable(w)
		return
	}
	writeJSON(w, 200, inbox)
}

func (s *Server) notificationInbox(ctx context.Context, cursor string) (*notificationInbox, error) {
	s.notificationActionsMu.Lock()
	defer s.notificationActionsMu.Unlock()
	pending, active, err := s.pendingNotificationActions(ctx)
	if err != nil {
		return nil, err
	}
	results, read, err := s.store.NotificationInbox(ctx, cursor, active)
	if err != nil {
		return nil, err
	}
	for i := range pending {
		pending[i].Read = read[pending[i].ID]
	}
	return &notificationInbox{Version: 1, NotificationResults: results, Pending: pending, Presence: s.notificationPresence.snapshot()}, nil
}

var errNotificationSources = errors.New("pending notification sources unavailable")

// Copy live references first; no Engine/Broker/credential lock is held when
// resolving ownership in SQLite. A failing source must not replace the inbox
// with an empty pending list or cause any action receipt to be reclaimed.
func (s *Server) pendingNotificationActions(ctx context.Context) ([]notificationAction, map[string]bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if s.engine == nil || s.services.Permissions == nil {
		return nil, nil, errNotificationSources
	}
	out := []notificationAction{}
	taskIDs := map[string]bool{}
	add := func(prefix, kind, id, task, run string) {
		out = append(out, notificationAction{ID: prefix + id, Kind: kind, SourceID: id,
			RunID: run, NotificationTarget: store.NotificationTarget{TaskID: task}})
		if task != "" {
			taskIDs[task] = true
		}
	}
	now := time.Now()
	for _, p := range s.services.Permissions.List("") {
		if p.Status == "pending" && (p.ExpiresAt.IsZero() || now.Before(p.ExpiresAt)) {
			add("p:", "permission_pending", p.ID, p.TaskID, p.RunID)
		}
	}
	questions, err := s.engine.PendingQuestionReferences()
	if err != nil {
		return nil, nil, err
	}
	for _, q := range questions {
		add("q:", "question_pending", q.ID, q.TaskID, q.RunID)
	}
	if remote := s.services.Remote; remote != nil && remote.opts.Credentials != nil {
		for _, p := range remote.opts.Credentials.Pending() {
			add("c:", "credential_pending", p.ID, p.TaskID, p.RunID)
		}
	}
	refs, err := s.store.PendingNotificationReferences(ctx, taskIDs)
	if err != nil {
		return nil, nil, err
	}
	for draft, task := range refs.Drafts {
		add("q:", "question_pending", draft, task, "")
	}
	concreteLoops := map[string]bool{}
	for i := range out {
		item := &out[i]
		item.NotificationTarget = refs.Targets[item.TaskID]
		if item.LoopID != "" {
			concreteLoops[item.LoopID] = true
		}
	}
	for _, t := range refs.Waiting {
		if !concreteLoops[t.LoopID] {
			out = append(out, notificationAction{ID: "l:" + t.LoopID + ":" + t.TaskID,
				Kind: "loop_waiting", SourceID: t.LoopID, NotificationTarget: t})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	active := make(map[string]bool, len(out))
	for _, p := range out {
		active[p.ID] = true
	}
	return out, active, nil
}

func (s *Server) handleNotificationReceipt(w http.ResponseWriter, r *http.Request) {
	var receipt store.NotificationReceipt
	var id, through *string
	var actions []string
	ok := decodeNotificationObject(w, r, map[string]any{
		"server_id": &receipt.ServerID, "id": &id, "through_cursor": &through,
		"action_ids": &actions, "result_ids": &receipt.ResultIDs, "state": &receipt.State,
	})
	batch := receipt.ResultIDs != nil
	if !ok || !notificationHexID(receipt.ServerID) ||
		(receipt.State != "read" && receipt.State != "ignored") ||
		(id != nil && actions != nil) || (id == nil && receipt.State != "read") ||
		(batch && (id != nil || through != nil || len(receipt.ResultIDs) > store.TaskNotificationRetention || len(receipt.ResultIDs)+len(actions) == 0)) ||
		(!batch && (id == nil) == (through == nil)) {
		writeError(w, 400, "invalid notification receipt")
		return
	}
	if batch {
		for _, resultID := range receipt.ResultIDs {
			if _, seq, err := store.ParseTaskNotificationCursor(resultID); err != nil || seq == 0 {
				writeError(w, 400, "invalid notification result id")
				return
			}
		}
	} else if through != nil {
		receipt.ThroughCursor = *through
		if _, _, err := store.ParseTaskNotificationCursor(*through); err != nil {
			writeError(w, 400, err.Error())
			return
		}
	} else if _, seq, err := store.ParseTaskNotificationCursor(*id); err == nil && seq > 0 {
		receipt.ResultID = *id
	} else if receipt.State == "read" && validNotificationActionID(*id) {
		actions = []string{*id}
	} else {
		writeError(w, 400, "invalid notification id or state")
		return
	}
	for _, id := range actions {
		if !validNotificationActionID(id) {
			writeError(w, 400, "invalid notification action id")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), notificationTimeout)
	defer cancel()
	err := s.applyNotificationReceipt(ctx, receipt, actions)
	switch {
	case errors.Is(err, store.ErrNotificationConflict):
		writeError(w, 409, err.Error())
	case errors.Is(err, store.ErrNotificationGone):
		writeError(w, 410, err.Error())
	case err != nil:
		writeNotificationUnavailable(w)
	default:
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}

func (s *Server) applyNotificationReceipt(ctx context.Context, receipt store.NotificationReceipt, actions []string) error {
	if len(actions) > 0 {
		s.notificationActionsMu.Lock()
		defer s.notificationActionsMu.Unlock()
		serverID, err := s.store.NotificationServerID(ctx)
		if err != nil {
			return err
		}
		if receipt.ServerID != serverID {
			return store.ErrNotificationConflict
		}
		_, active, err := s.pendingNotificationActions(ctx)
		if err != nil {
			return err
		}
		for _, id := range actions {
			if active[id] {
				receipt.ActionIDs = append(receipt.ActionIDs, id)
				delete(active, id)
			}
		}
	}
	return s.store.ApplyNotificationReceipt(ctx, receipt)
}
