package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/safefile"
)

const (
	sideChatLease     = 25 * time.Second
	sideChatFileLimit = 32 << 10
	sideChatReadLimit = 128 << 10
)

type sideChatRemoteKey struct{}

func (s *Server) sideChatOwner(r *http.Request) string {
	if owner, ok := r.Context().Value(sideChatRemoteKey{}).(string); ok {
		return owner
	}
	if equal(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), s.security.token) {
		return "local-bearer"
	}
	return "local-session"
}

func sideChatDecode(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	if r.URL.RawQuery != "" || r.Body == nil {
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || !utf8.Valid(raw) || checkArgumentJSON(raw, true) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil
}

func sideChatFailure(w http.ResponseWriter, err error) {
	status, code := 503, engine.ErrSideChatRuntime.Error()
	switch err {
	case engine.ErrSideChatInvalid:
		status, code = 400, err.Error()
	case engine.ErrSideChatACP, engine.ErrSideChatEngine, engine.ErrSideChatLoop:
		status, code = 403, err.Error()
	case engine.ErrSideChatScope, engine.ErrSideChatBusy, engine.ErrSideChatDuplicate:
		status, code = 409, err.Error()
	case engine.ErrSideChatCapacity:
		status, code = 429, err.Error()
	case engine.ErrSideChatSSH:
		code = err.Error()
	case context.DeadlineExceeded:
		code = "timeout"
	case context.Canceled:
		status, code = 409, "stopped"
	case piruntime.ErrCleanupUnknown:
		status, code = 409, "cleanup_unknown"
	}
	writeJSON(w, status, map[string]string{"code": code, "error": code})
}

func (s *Server) sideChatStatus(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.RawQuery) > 4096 {
		sideChatFailure(w, engine.ErrSideChatInvalid)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		sideChatFailure(w, engine.ErrSideChatInvalid)
		return
	}
	for name, values := range q {
		switch name {
		case "project_id", "conversation_id", "channel", "assigned_employee_id", "request_id":
		default:
			sideChatFailure(w, engine.ErrSideChatInvalid)
			return
		}
		if len(values) != 1 {
			sideChatFailure(w, engine.ErrSideChatInvalid)
			return
		}
	}
	t := engine.SideChatTarget{Owner: s.sideChatOwner(r), ProjectID: q.Get("project_id"), Channel: q.Get("channel"), ConversationID: q.Get("conversation_id"), AssignedEmployeeID: q.Get("assigned_employee_id"), RequestID: q.Get("request_id")}
	status, err := s.engine.SideChatStatus(r.Context(), t)
	if err != nil {
		sideChatFailure(w, err)
		return
	}
	// A proxy can hold the upstream socket open after losing its browser.
	// Only an authenticated observation of this exact request extends its lease.
	if r.Method == http.MethodGet && status.Request != nil && status.Request.State == "running" {
		if ch, ok := s.sideChatLeases.Load(t); ok {
			select {
			case ch.(chan struct{}) <- struct{}{}:
			default:
			}
		}
	}
	writeJSON(w, 200, status)
}

func (s *Server) cancelSideChat(w http.ResponseWriter, r *http.Request) {
	var t engine.SideChatTarget
	if !sideChatDecode(w, r, 4096, &t) {
		sideChatFailure(w, engine.ErrSideChatInvalid)
		return
	}
	t.Owner = s.sideChatOwner(r)
	if err := s.engine.CancelSideChat(t); err != nil {
		sideChatFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"accepted": true})
}

func sideChatWrite(w http.ResponseWriter, event string, data any) error {
	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	defer controller.SetWriteDeadline(time.Time{})
	frame := ": heartbeat\n\n"
	if event != "" {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		frame = fmt.Sprintf("event: %s\ndata: %s\n\n", event, raw)
	}
	if _, err := io.WriteString(w, frame); err != nil {
		return err
	}
	return controller.Flush()
}

func (s *Server) sideChat(w http.ResponseWriter, r *http.Request) {
	var req engine.SideChatRequest
	if !sideChatDecode(w, r, 128<<10, &req) {
		sideChatFailure(w, engine.ErrSideChatInvalid)
		return
	}
	req.Owner = s.sideChatOwner(r)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	type event struct {
		name string
		data any
		ack  chan error
	}
	events := make(chan event)
	var result engine.SideChatResult
	var runErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		result, runErr = s.engine.SideChat(ctx, req, func(name string, data any) error {
			msg := event{name, data, make(chan error, 1)}
			select {
			case events <- msg:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-msg.ack:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	// One writer, at most one pending frame. Don't commit a 200 before admission.
	var ticks, expired <-chan time.Time
	var renew chan struct{}
	var lease *time.Timer
	for {
		select {
		case <-ctx.Done():
			return
		case <-expired:
			return
		case <-renew:
			lease.Reset(sideChatLease)
		case <-ticks:
			if sideChatWrite(w, "", nil) != nil {
				return
			}
		case msg := <-events:
			if ctx.Err() != nil {
				return
			}
			if msg.name == "meta" {
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store, no-transform")
				w.Header().Set("X-Accel-Buffering", "no")
				heartbeat := time.NewTicker(5 * time.Second)
				defer heartbeat.Stop()
				ticks = heartbeat.C
				if _, remote := r.Context().Value(sideChatRemoteKey{}).(string); remote {
					renew = make(chan struct{}, 1)
					s.sideChatLeases.Store(req.SideChatTarget, renew)
					defer s.sideChatLeases.Delete(req.SideChatTarget)
					lease = time.NewTimer(sideChatLease)
					defer lease.Stop()
					expired = lease.C
					msg.data = struct {
						engine.SideChatMeta
						LeaseSeconds int `json:"lease_seconds"`
					}{msg.data.(engine.SideChatMeta), int(sideChatLease / time.Second)}
				}
			}
			err := sideChatWrite(w, msg.name, msg.data)
			msg.ack <- err
			if err != nil {
				return
			}
		case <-done:
			if ctx.Err() != nil {
				return
			}
			if ticks == nil {
				sideChatFailure(w, runErr)
				return
			}
			state := result.State
			if state != "done" && state != "stopped" {
				state = "error"
			}
			_ = sideChatWrite(w, state, result)
			return
		}
	}
}

type sideChatBudget struct{ calls, bytes atomic.Int64 }

func (s *Server) sideChatRuntime(w http.ResponseWriter, r *http.Request, run permissions.Run) {
	deny := func() { writeError(w, 403, "side_chat_denied") }
	if r.Method != http.MethodPost || run.Context == nil || run.Context.Err() != nil {
		deny()
		return
	}
	switch r.URL.Path {
	case "/api/runtime/side-chat-ready":
		var receipt piruntime.SideChatReceipt
		if !sideChatDecode(w, r, 2048, &receipt) || !piruntime.ConfirmSideChatReady(run.Context, run.RunID, receipt) {
			deny()
			return
		}
		writeJSON(w, 200, map[string]bool{"ready": true})
	case "/api/runtime/side-chat-read":
		var req struct {
			Path string `json:"path"`
		}
		if !run.AllowsTool("read") || !piruntime.SideChatReady(run.Context, run.RunID) || !sideChatDecode(w, r, 8192, &req) || len(req.Path) > 4096 {
			deny()
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		stop := context.AfterFunc(run.Context, cancel)
		defer stop()
		budget, loaded := s.sideChatReads.LoadOrStore(run.RunID, &sideChatBudget{})
		if !loaded {
			context.AfterFunc(run.Context, func() { s.sideChatReads.Delete(run.RunID) })
		}
		b := budget.(*sideChatBudget)
		if b.calls.Add(1) > 16 || b.bytes.Load() >= sideChatReadLimit {
			deny()
			return
		}
		view, err := s.engine.SideChatReadView(ctx, run, req.Path)
		if err != nil {
			deny()
			return
		}
		text, err := s.sideChatText(ctx, view, req.Path)
		if err != nil || len(text) > sideChatFileLimit || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			deny()
			return
		}
		if _, err = s.engine.SideChatReadView(ctx, run, req.Path); err != nil || ctx.Err() != nil || b.bytes.Add(int64(len(text))) > sideChatReadLimit {
			deny()
			return
		}
		writeJSON(w, 200, map[string]string{"text": text})
	default:
		deny()
	}
}

func (s *Server) sideChatText(ctx context.Context, view engine.SideChatView, name string) (string, error) {
	if view.Remote.IsRemote() {
		svc := s.services.Remote
		if svc == nil || svc.Manager == nil {
			return "", permissions.ErrDenied
		}
		remote := view.Remote
		files, err := svc.Manager.OpenWorkspace(ctx, view.ConnectionID, remotessh.WorkspaceRef{
			Kind: remote.Kind, AuthorityID: view.ConnectionID, RemoteOS: remote.OS,
			PathFlavor: remote.PathFlavor, CanonicalRoot: remote.CanonicalRoot, RootIdentity: remote.RootIdentity,
		})
		if err != nil {
			return "", err
		}
		defer files.Close()
		id, status, err := svc.Connection(remote.AuthorityID)
		if err != nil || id != view.ConnectionID || status.Epoch != view.Epoch {
			return "", permissions.ErrDenied
		}
		snap, err := files.Read(ctx, name)
		return snap.Content, err
	}
	root := view.ViewRoot
	name = filepath.FromSlash(name)
	if err := s.checkFilePath(root, name, view.Selection.Mode == "managed_worktree"); err != nil {
		return "", err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	// Pin each parent: OpenRoot alone allows links to protected siblings
	// inside the same workspace if a component changes after checkFilePath.
	defer func() { dir.Close() }()
	for {
		part, rest, more := strings.Cut(name, string(filepath.Separator))
		if !more {
			break
		}
		before, err := dir.Lstat(part)
		if err != nil || !before.IsDir() {
			return "", permissions.ErrDenied
		}
		next, err := dir.OpenRoot(part)
		if err != nil {
			return "", err
		}
		dir.Close()
		dir, name = next, rest
		opened, err := dir.Stat(".")
		if err != nil || !os.SameFile(before, opened) {
			return "", permissions.ErrDenied
		}
	}
	file, err := safefile.OpenRegular(dir, name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, sideChatFileLimit+1))
	if err != nil || len(raw) > sideChatFileLimit {
		return "", errFileNotText
	}
	return string(raw), nil
}
