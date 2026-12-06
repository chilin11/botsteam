package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/credentialhost"
	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
)

func (s *Server) sshRuntimeTarget(ctx context.Context, run permissions.Run) (*core.Project, remotessh.WorkspaceIO, error) {
	p, err := s.store.GetProject(ctx, run.ProjectID)
	if err != nil || !remoteProject(p) || s.services.Remote == nil {
		return nil, nil, errors.New("SSH project required; no local fallback")
	}
	if permissions.RemoteRootKey(p.Workspace.AuthorityID, p.Workspace.RootIdentity) != run.Root {
		return nil, nil, errors.New("SSH Run target changed")
	}
	if err := s.store.CheckRemoteAvailable(ctx, p.Workspace.AuthorityID); err != nil {
		return nil, nil, err
	}
	svc := s.services.Remote
	svc.mu.RLock()
	binding := svc.localTools[run.RunID]
	svc.mu.RUnlock()
	if binding == nil {
		return nil, nil, errors.New("SSH tool Run is no longer bound; no local fallback")
	}
	// The Run's own session; after a lost connection it is replaced only via a
	// confirmed cleanup receipt (remote_tools_rebind.go), never silently.
	io, err := s.runTools(ctx, binding)
	return p, io, err
}
func sshRelative(root, p string, allowRoot bool) (string, error) {
	if strings.HasPrefix(p, root+"/") {
		p = strings.TrimPrefix(p, root+"/")
	} else if p == root {
		p = "."
	}
	return remoteRelative(p, allowRoot)
}

// serveSSHFile is called by the LOCAL pinned extension. Existing native edit
// matching stays in Pi; Go owns permissions, per-file leases and remote CAS.
func (s *Server) serveSSHFile(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run) {
	var req struct {
		Name   string `json:"name"`
		CallID string `json:"call_id"`
		Args   struct {
			Path     string  `json:"path"`
			Content  *string `json:"content"`
			Expected string  `json:"expected_version"`
		} `json:"args"`
	}
	if decode(r, &req) != nil || req.CallID == "" || (req.Name != "read" && req.Name != "write" && req.Name != "edit") || !run.AllowsTool(req.Name) {
		writeError(w, 403, "valid enabled SSH file tool required")
		return
	}
	p, io, err := s.sshRuntimeTarget(ctx, run)
	if err != nil {
		remoteError(w, err)
		return
	}
	defer io.Close()
	clean, err := sshRelative(p.Workspace.CanonicalRoot, req.Args.Path, false)
	if err != nil {
		remoteError(w, err)
		return
	}
	if req.Name != "read" && instructionFile(clean) {
		writeError(w, 403, "runtime instruction files are immutable")
		return
	}
	before, err := io.Read(ctx, clean)
	if req.Name == "read" {
		if err != nil {
			remoteError(w, err)
			return
		}
		writeJSON(w, 200, before)
		return
	}
	if err != nil {
		if !errors.Is(err, remotessh.ErrNotFound) {
			remoteError(w, err)
			return
		}
		before.Version = "missing"
	}
	if req.Args.Content == nil || len(*req.Args.Content) > remotessh.MaxTextBytes || !utf8.ValidString(*req.Args.Content) || strings.ContainsRune(*req.Args.Content, 0) {
		writeError(w, 400, "valid bounded UTF-8 content required")
		return
	}
	expected := req.Args.Expected
	if req.Name == "edit" && expected == "" {
		remoteError(w, remotessh.ErrVersionRequired)
		return
	}
	if expected == "" {
		expected = before.Version
	}
	resource := remoteResource(p.Workspace.CanonicalRoot, clean)
	if err = s.services.Permissions.BeginSSHFile(ctx, run, req.CallID, p.Workspace.AuthorityID, resource); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	success := false
	defer func() {
		if success {
			s.services.Permissions.Release(run, req.CallID)
		} else {
			s.services.Permissions.ReleaseFailed(run, req.CallID)
		}
	}()
	if err = s.services.Permissions.Ask(ctx, run, "file_write", resource, "Write remote file with version check. Project permissions apply; not an OS sandbox."); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	if _, err = io.Apply(ctx, clean, expected, *req.Args.Content); err != nil {
		remoteError(w, err)
		return
	}
	success = true
	// The remote CAS proves the replaced version, so `before` is exact only when
	// it is that same version (rules out a change between our read and Apply).
	changes := s.observeWrite(run, req.Name, clean, before.Content, *req.Args.Content, before.Version != "missing", before.Version == expected)
	writeJSON(w, 200, map[string]any{"ok": true, "path": req.Args.Path, "changes": changes})
}
func (s *Server) serveSSHTool(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run) {
	var req struct {
		Name   string          `json:"name"`
		CallID string          `json:"call_id"`
		Args   json.RawMessage `json:"args"`
	}
	if decode(r, &req) != nil || req.CallID == "" || len(req.CallID) > 128 || !run.AllowsTool(req.Name) {
		writeError(w, 403, "valid enabled SSH tool required")
		return
	}
	p, io, err := s.sshRuntimeTarget(ctx, run)
	if err != nil {
		remoteError(w, err)
		return
	}
	defer io.Close()
	switch req.Name {
	case "read", "ls":
		var args struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(req.Args, &args) != nil {
			writeError(w, 400, "invalid file arguments")
			return
		}
		clean, err := sshRelative(p.Workspace.CanonicalRoot, args.Path, req.Name == "ls")
		if err != nil {
			remoteError(w, err)
			return
		}
		if req.Name == "read" {
			if sshImageFile(clean) {
				// Images travel as raw verified bytes; the extension decodes and
				// resizes them locally before they can reach a model request.
				out, err := readSSHImage(ctx, io, clean)
				switch {
				case errors.Is(err, errSSHImageTooLarge):
					writeError(w, 413, err.Error())
				case errors.Is(err, errSSHImageFormat):
					writeError(w, 422, err.Error())
				case err != nil:
					remoteError(w, err)
				default:
					writeJSON(w, 200, out)
				}
				return
			}
			out, err := io.Read(ctx, clean)
			if err != nil {
				remoteError(w, err)
				return
			}
			writeJSON(w, 200, out)
		} else {
			out, err := io.List(ctx, clean)
			if err != nil {
				remoteError(w, err)
				return
			}
			writeJSON(w, 200, out)
		}
	case "grep", "find":
		s.serveSSHSearch(ctx, w, io, req.Name, req.Args)
	case "bash":
		var args struct {
			Command string `json:"command"`
			Timeout int    `json:"timeout"`
			Sudo    bool   `json:"sudo"`
		}
		if json.Unmarshal(req.Args, &args) != nil || args.Command == "" || len(args.Command) > 64*1024 || strings.ContainsRune(args.Command, 0) || args.Timeout < 0 || args.Timeout > 21600 {
			writeError(w, 400, "invalid bounded Shell arguments")
			return
		}
		if args.Timeout == 0 {
			args.Timeout = 120
		}
		// Approval happens locally before the first command bytes cross SSH.
		capability := "shell"
		if args.Sudo {
			capability = "sudo"
		}
		if err = s.services.Permissions.Ask(ctx, run, capability, permissions.SafeText(args.Command, 4096), fmt.Sprintf("Execute on SSH host in %s. sudo:true runs the ENTIRE command as root; separate sudo approval required. App keys are not forwarded. Not an OS sandbox.", p.Workspace.CanonicalRoot)); err != nil {
			writeError(w, 403, err.Error())
			return
		}
		svc := s.services.Remote
		svc.mu.RLock()
		binding := svc.localTools[run.RunID]
		svc.mu.RUnlock()
		var tools *remotessh.ToolRun
		if binding != nil {
			tools = binding.current()
		}
		if tools == nil {
			writeError(w, 409, "SSH tool Run is no longer bound; no replay")
			return
		}
		// Approval belongs to the connection/root verified for THIS call, not
		// a newer session obtained by another call while consent was pending.
		profile, status := tools.CredentialTarget()
		if status.ID != io.Ref().AuthorityID {
			writeError(w, 409, "SSH tool session changed during consent; no replay")
			return
		}
		var out remotessh.ShellResult
		if !args.Sudo {
			out, err = tools.Shell(ctx, req.CallID, args.Command, args.Timeout)
		} else {
			vault := svc.opts.Credentials
			if vault == nil {
				writeError(w, 503, "credential service unavailable")
				return
			}
			scope := remotessh.CredentialScope(profile, status.HostKey, "sudo-password", "")
			revision := vault.Revision(scope)
			var used string
			asked := false
			out, err = tools.Sudo(ctx, req.CallID, args.Command, args.Timeout, func(inputCtx context.Context, rejected bool) (string, error) {
				if !rejected {
					used, _ = vault.Get(inputCtx, scope)
					if used == "" {
						login := scope
						login.Kind = "ssh-password"
						used, _ = vault.Get(inputCtx, login)
					}
					if len(used) > 1024 || strings.ContainsAny(used, "\r\n") {
						used = ""
					}
					if used != "" {
						return used, nil
					}
				}
				if asked {
					return "", errors.New("sudo password rejected; no further attempts or command replay")
				}
				asked = true
				used, err = vault.Ask(inputCtx, credentialhost.Prompt{Scope: scope, RunID: run.RunID, TaskID: run.TaskID, ProjectID: run.ProjectID, Command: permissions.SafeText(args.Command, 4096), Rejected: rejected})
				return used, err
			})
			if out.Authenticated && used != "" {
				out.CredentialState = vault.PutAt(ctx, scope, used, revision)
			}
			used = ""
			out.PasswordPrompt = 0
		}
		if err != nil {
			remoteError(w, err)
			return
		}
		writeJSON(w, 200, out)
	default:
		writeError(w, 403, "tool not implemented for SSH; no local fallback")
	}
}

func (s *Server) runtimeIsSSH(ctx context.Context, run permissions.Run) bool {
	p, err := s.store.GetProject(ctx, run.ProjectID)
	// A remote root-key remains remote even if the project was removed.
	return err == nil && remoteProject(p) || permissions.IsRemoteRootKey(run.Root)
}
