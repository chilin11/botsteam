package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"

	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
	"botsteam/internal/search"
	"botsteam/internal/sshmcp"
)

// acpSSHTool adapts MCP arguments to exactly two existing, SSH-only handlers.
// No HTTP listener, runtime token, local executor or caller-supplied call ID.
// The native handlers own role checks, SSH target/rebind, leases and consent.
func (s *Server) acpSSHTool(ctx context.Context, run permissions.Run, name string, args json.RawMessage) (any, error) {
	var fields struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &fields); err != nil {
		return nil, err
	}
	handle := s.serveSSHTool
	var native string
	switch name {
	case "ssh_read", "ssh_edit", "ssh_write":
		native = name[len("ssh_"):] // sshmcp already requires expected_version for writes
		handle = s.serveSSHFile
	case "ssh_list":
		native = "ls"
	case "ssh_grep", "ssh_find":
		native = name[len("ssh_"):]
	case "ssh_command":
		native = "bash" // native SSH command handler, not a local shell
	default:
		return nil, errors.New("unknown SSH MCP tool")
	}
	if name != "ssh_command" {
		if _, err := remoteRelative(fields.Path, native == "ls" || native == "grep" || native == "find"); err != nil {
			return nil, sshmcp.FailProtected
		}
	}
	id, err := newRunNonce()
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"name": native, "args": args, "call_id": id}
	if name == "ssh_read" {
		payload["purpose"] = "read"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	out := httptest.NewRecorder()
	handle(ctx, out, req, run)
	if out.Code != http.StatusOK {
		var detail struct{ Error string }
		_ = json.Unmarshal(out.Body.Bytes(), &detail)
		return nil, sshMCPFailure(out.Code, detail.Error)
	}
	if native == "ls" {
		var entries []remotessh.FileEntry
		if err := json.Unmarshal(out.Body.Bytes(), &entries); err != nil {
			return nil, err
		}
		visible := []remotessh.FileEntry{}
		n, truncated := 0, false
		for _, e := range entries {
			entryPath := path.Join(fields.Path, e.Name)
			if blockedPath(entryPath) || !sshmcp.AllowedPath(entryPath) {
				continue
			}
			n += len(e.Name)
			if len(visible) == 128 || n > 16<<10 {
				truncated = true
				break
			}
			visible = append(visible, e)
		}
		return map[string]any{"entries": visible, "truncated": truncated}, nil
	}
	// Native search already filters protected paths. MCP is intentionally
	// stricter (e.g. .netrc); don't leak those names or their matching lines.
	switch native {
	case "grep":
		var r search.GrepResult
		if err := json.Unmarshal(out.Body.Bytes(), &r); err != nil {
			return nil, err
		}
		r.Matches = slices.DeleteFunc(r.Matches, func(m search.Match) bool { return !sshmcp.AllowedPath(m.Path) })
		return r, nil
	case "find":
		var r search.FindResult
		if err := json.Unmarshal(out.Body.Bytes(), &r); err != nil {
			return nil, err
		}
		r.Paths = slices.DeleteFunc(r.Paths, func(p string) bool { return !sshmcp.AllowedPath(p) })
		return r, nil
	}
	var result map[string]any
	if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil {
		return nil, err
	}
	return result, nil
}

// sshMCPFailure maps the native handlers' stable status classes to fixed
// model-safe text. Raw host errors (paths, hostnames, stderr) never reach agy.
func sshMCPFailure(status int, detail string) error {
	switch status {
	case http.StatusConflict:
		if strings.Contains(detail, remotessh.ErrConflict.Error()) {
			return sshmcp.FailConflict
		}
		if strings.Contains(detail, remotessh.ErrToolSessionClosed.Error()) {
			return sshmcp.FailSessionClosed
		}
	case http.StatusPreconditionRequired:
		return sshmcp.FailVersionRequired
	case http.StatusNotFound:
		return sshmcp.FailNotFound
	case http.StatusServiceUnavailable:
		return sshmcp.FailOffline
	case http.StatusForbidden:
		switch {
		case strings.Contains(detail, permissions.ErrClaimed.Error()):
			return sshmcp.FailClaimed
		case strings.Contains(detail, remotessh.ErrPermission.Error()):
			return sshmcp.FailProtected // OS permission of the SSH user
		case strings.Contains(detail, permissions.ErrDenied.Error()):
			return sshmcp.FailDenied
		}
		return sshmcp.FailProtected
	}
	return errors.New("SSH tool failed")
}
