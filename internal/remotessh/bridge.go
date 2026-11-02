package remotessh

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"
)

func (r *helperRun) serveHTTP(w http.ResponseWriter, q *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	reject := func(code int, e error) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": e.Error()})
	}
	if q.Method != "POST" || q.URL.RawQuery != "" || q.Host != r.listener.Addr().String() || q.Header.Get("Origin") != "" || q.Header.Get("Authorization") != "" || q.Header.Get("Cookie") != "" {
		reject(403, errors.New("remote loopback request forbidden"))
		return
	}
	r.mu.Lock()
	cap := r.cap
	r.mu.Unlock()
	if cap == "" || subtle.ConstantTimeCompare([]byte(cap), []byte(q.Header.Get("X-Botsteam-Remote-Cap"))) != 1 {
		reject(403, errors.New("remote capability rejected"))
		return
	}
	select {
	case <-r.ctx.Done():
		reject(503, ErrOffline)
		return
	case r.httpSem <- struct{}{}:
	default:
		reject(429, errors.New("remote callback concurrency exceeded"))
		return
	}
	defer func() { <-r.httpSem }()
	kind := ""
	switch q.URL.Path {
	case "/authorize":
		kind = "authorize"
	case "/release":
		kind = "release"
	case "/tool":
		kind = "tool"
	case "/browser":
		kind = "browser"
	case "/service-tier":
		kind = "service-tier"
	case "/model-observation":
		kind = "model-observation"
	case "/FileGrant":
		kind = "remote-file"
	case "/FileRead", "/FileApply", "/FileList":
		kind = "file-execute"
	default:
		reject(404, errors.New("remote route forbidden"))
		return
	}
	limit := int64(128 * 1024)
	if kind == "file-execute" {
		limit = maxFrameBytes
	} else if kind == "model-observation" {
		limit = 8 * 1024
	}
	raw, e := io.ReadAll(http.MaxBytesReader(w, q.Body, limit))
	if e != nil || !json.Valid(raw) {
		reject(400, errors.New("invalid bounded JSON body"))
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(q.Context(), cancel)
	defer stop()
	var result json.RawMessage
	if kind == "file-execute" {
		var exec FileExecution
		if e = decode(raw, &exec); e == nil {
			want := "read"
			if q.URL.Path == "/FileApply" {
				want = "apply"
			} else if q.URL.Path == "/FileList" {
				want = "list"
			}
			if exec.Operation != want {
				e = errors.New("file route/operation mismatch")
			} else {
				result, e = r.executeFile(ctx, exec)
			}
		}
	} else {
		if kind == "tool" {
			var tool struct {
				Name string `json:"name"`
			}
			e = decode(raw, &tool)
			if e == nil && !r.allowed(tool.Name) {
				e = errors.New("tool outside frozen allowlist")
			}
		}
		if kind == "authorize" {
			var tool struct {
				Tool string `json:"tool"`
			}
			e = decode(raw, &tool)
			if e == nil && (tool.Tool != "bash" && tool.Tool != "powershell" || !r.allowed(tool.Tool)) {
				e = errors.New("native authorization only for allowed native shell; files require shared CAS grant")
			}
		}
		var ask FileGrantRequest
		if kind == "remote-file" {
			e = decode(raw, &ask)
			if e == nil {
				e = r.checkGrantRequest(ask)
			}
		}
		if e == nil {
			e = r.server.peer.call(ctx, r.request.RunHandle, kind, json.RawMessage(raw), &result)
		}
		if e == nil && kind == "remote-file" {
			var response FileGrantResponse
			e = decode(result, &response)
			if e == nil {
				e = r.rememberGrant(ask, response.Grant)
			}
		}
	}
	if e != nil {
		code := 403
		if errors.Is(e, ErrConflict) {
			code = 409
		} else if errors.Is(e, ErrVersionRequired) {
			code = 428
		} else if errors.Is(e, ErrOffline) {
			code = 503
		}
		reject(code, e)
		return
	}
	if len(result) > maxFrameBytes {
		reject(413, errors.New("remote response limit exceeded"))
		return
	}
	if len(result) == 0 {
		result = json.RawMessage(`{}`)
	}
	w.WriteHeader(200)
	_, _ = w.Write(result)
}
func (r *helperRun) allowed(tool string) bool {
	for _, t := range r.request.AllowedTools {
		if t == tool {
			return true
		}
	}
	return false
}
func (r *helperRun) checkGrantRequest(req FileGrantRequest) error {
	if req.CallID == "" || len(req.CallID) > 128 {
		return errors.New("file call ID required")
	}
	if e := relative(req.Path, req.Operation == "list"); e != nil {
		return e
	}
	switch req.Operation {
	case "read":
		if !r.allowed("read") {
			return errors.New("read not allowed")
		}
	case "list":
		if !r.allowed("ls") {
			return errors.New("list not allowed")
		}
	case "apply":
		if !r.allowed("write") && !r.allowed("edit") {
			return errors.New("apply not allowed")
		}
		if protectedRule(req.Path) {
			return errors.New("native file tools cannot modify frozen rule files")
		}
		if req.ExpectedVersion == "" {
			return ErrVersionRequired
		}
		if len(req.ContentSHA256) != 64 {
			return errors.New("apply content hash required")
		}
	default:
		return errors.New("file operation forbidden")
	}
	return nil
}
func (r *helperRun) rememberGrant(ask FileGrantRequest, g FileGrant) error {
	now := time.Now()
	if g.ID == "" || len(g.ID) > 128 || g.FileGrantRequest != ask || g.RunHandle != r.request.RunHandle || g.RunNonce != r.request.RunNonce || g.Epoch != r.server.epoch || g.AuthorityID != r.request.Workspace.AuthorityID || g.RootIdentity != r.workspace.ref.RootIdentity || !g.ExpiresAt.After(now) || g.ExpiresAt.After(now.Add(time.Minute)) {
		return errors.New("file grant is not bound to this operation/Run/root/epoch/TTL")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return ErrOffline
	}
	if r.usedGrants[g.ID] || r.grants[g.ID].ID != "" {
		return errors.New("file grant ID reused")
	}
	if len(r.grants) >= 256 || len(r.usedGrants) >= 4096 {
		return errors.New("file grant bound exceeded")
	}
	r.grants[g.ID] = g
	return nil
}
func (r *helperRun) executeFile(ctx context.Context, exec FileExecution) (json.RawMessage, error) {
	if e := r.checkGrantRequest(exec.FileGrantRequest); e != nil {
		return nil, e
	}
	r.mu.Lock()
	grant, exists := r.grants[exec.GrantID]
	delete(r.grants, exec.GrantID)
	if exists {
		r.usedGrants[exec.GrantID] = true
	}
	r.mu.Unlock()
	if !exists || grant.FileGrantRequest != exec.FileGrantRequest || time.Now().After(grant.ExpiresAt) {
		return nil, errors.New("file grant missing, consumed, expired or mismatched")
	}
	// Consume BEFORE execution, including a CAS failure. No replay/automatic retry.
	switch exec.Operation {
	case "read":
		s, e := r.workspace.Read(ctx, exec.Path)
		if os.IsNotExist(e) {
			return marshal(FileSnapshot{Path: exec.Path, Version: "missing"})
		}
		if e != nil {
			return nil, e
		}
		if exec.ExpectedVersion != "" && s.Version != exec.ExpectedVersion {
			return nil, ErrConflict
		}
		return marshal(s)
	case "list":
		entries, e := r.workspace.List(ctx, exec.Path)
		if e != nil {
			return nil, e
		}
		return marshal(entries)
	case "apply":
		if len(exec.Content) > MaxTextBytes || digest([]byte(exec.Content)) != exec.ContentSHA256 {
			return nil, errors.New("file apply content hash/size mismatch")
		}
		s, e := r.workspace.Apply(ctx, exec.Path, exec.ExpectedVersion, exec.Content)
		if e != nil {
			return nil, e
		}
		return marshal(s)
	default:
		return nil, errors.New("file operation forbidden")
	}
}
