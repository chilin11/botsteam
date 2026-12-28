package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/credentialhost"
	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
	"botsteam/internal/runlog"
)

func (s *Server) sshRuntimeTarget(ctx context.Context, run permissions.Run) (*core.Project, remotessh.WorkspaceIO, error) {
	p, err := s.runtimeProject(ctx, run.ProjectID)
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
		Name    string          `json:"name"`
		CallID  string          `json:"call_id"`
		Purpose string          `json:"purpose"`
		Raw     json.RawMessage `json:"args"`
	}
	if !decodeToolEnvelope(w, r, &req) {
		return
	}
	if req.CallID == "" || (req.Name != "read" && req.Name != "write" && req.Name != "edit") || !run.AllowsTool(req.Name) || (req.Purpose != "" && (req.Name != "read" || req.Purpose != "read")) {
		writeError(w, 403, "valid enabled SSH file tool required")
		return
	}
	if !normalizeToolRequest(w, req.Name, &req.Raw) {
		return
	}
	var args struct {
		Path     string  `json:"path"`
		Content  *string `json:"content"`
		Expected string  `json:"expected_version"`
	}
	if json.Unmarshal(req.Raw, &args) != nil {
		writeError(w, 400, "invalid file arguments")
		return
	}
	if req.Name != "read" && (args.Content == nil || len(*args.Content) > remotessh.MaxTextBytes || !utf8.ValidString(*args.Content) || strings.ContainsRune(*args.Content, 0)) {
		writeError(w, 400, "valid bounded UTF-8 content required")
		return
	}
	if req.Name == "edit" && args.Expected == "" {
		remoteError(w, remotessh.ErrVersionRequired)
		return
	}
	var published publishedEdit
	defer published.respond(ctx, s, w, run, req.CallID)
	p, io, err := s.sshRuntimeTarget(ctx, run)
	if err != nil {
		remoteError(w, err)
		return
	}
	defer io.Close()
	clean, err := sshRelative(p.Workspace.CanonicalRoot, args.Path, false)
	if err != nil {
		remoteError(w, err)
		return
	}
	if req.Name != "read" && instructionFile(clean) {
		writeError(w, 403, "runtime instruction files are immutable")
		return
	}
	resource := remoteResource(p.Workspace.CanonicalRoot, clean)
	class := permissions.ClassifyPath(clean)
	operation := req.Name
	if class == permissions.PathApprovalOnce {
		if err = checkRemoteCredential(ctx, io, clean, req.Name == "write"); err != nil {
			remoteError(w, err)
			return
		}
		if req.Name == "read" {
			operation = credentialSnapshotOperation(run, req.Purpose)
		}
	}
	success := false
	if req.Name != "read" {
		if err = s.services.Permissions.BeginSSHFile(ctx, run, req.CallID, p.Workspace.AuthorityID, resource); err != nil {
			writeError(w, 403, err.Error())
			return
		}
		defer func() {
			if success {
				s.services.Permissions.Release(run, req.CallID)
			} else {
				s.services.Permissions.ReleaseFailed(run, req.CallID)
			}
		}()
	}
	if err = s.authorizeFileOperation(ctx, run, req.CallID, operation, resource, args.Expected, "Write remote file with version check. Project permissions apply; not an OS sandbox.", "file_write", class); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	if (class == permissions.PathApprovalOnce || req.Name != "read") && !s.sameSSHSession(ctx, run, io) {
		writeError(w, 409, "SSH target changed during consent; no replay")
		return
	}
	// No file content crosses SSH for a credential path before this approval.
	before, err := io.Read(ctx, clean)
	if req.Name == "read" {
		if err != nil {
			remoteError(w, err)
			return
		}
		if class == permissions.PathApprovalOnce && operation == "edit" {
			if err = s.services.Permissions.BindCredentialEditSnapshot(run, req.CallID, resource, before.Version); err != nil {
				writeError(w, 403, err.Error())
				return
			}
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
	expected := args.Expected
	if expected == "" {
		expected = before.Version
	}
	if _, err = io.Apply(ctx, clean, expected, *args.Content); err != nil {
		remoteError(w, err)
		return
	}
	success = true
	existed, exact := before.Version != "missing", before.Version != "" && before.Version == expected
	changes := s.observeWrite(run, req.Name, clean, before.Content, *args.Content, existed, exact)
	published = publishedEdit{path: clean, before: before.Content, after: *args.Content, existed: existed, exact: exact,
		result: map[string]any{"ok": true, "path": args.Path, "changes": changes}}
}

func checkRemoteCredential(ctx context.Context, io remotessh.WorkspaceIO, clean string, mayCreate bool) error {
	checker, ok := io.(remotessh.CredentialPathChecker)
	if !ok {
		return remotessh.ErrHelperOutdated
	}
	return checker.CheckCredentialPath(ctx, clean, mayCreate)
}

func (s *Server) serveSSHTool(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run) {
	var req struct {
		Name   string          `json:"name"`
		CallID string          `json:"call_id"`
		Args   json.RawMessage `json:"args"`
	}
	if !decodeToolEnvelope(w, r, &req) {
		return
	}
	if req.CallID == "" || len(req.CallID) > 128 || !run.AllowsTool(req.Name) {
		writeError(w, 403, "valid enabled SSH tool required")
		return
	}
	var logArgs runLogArgs
	if json.Unmarshal(req.Args, &logArgs) == nil && strings.HasPrefix(logArgs.Path, runlog.Prefix) {
		s.serveSSHLog(ctx, w, r, run, req.Name, req.CallID, logArgs)
		return
	}
	if !normalizeToolRequest(w, req.Name, &req.Args) {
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
			Path   string `json:"path"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		args.Offset, args.Limit = 1, 2000
		if json.Unmarshal(req.Args, &args) != nil || args.Offset < 1 || args.Offset > 1<<31-1 || args.Limit < 1 || args.Limit > 2000 {
			writeError(w, 400, "invalid file arguments")
			return
		}
		clean, err := sshRelative(p.Workspace.CanonicalRoot, args.Path, req.Name == "ls")
		if err != nil {
			remoteError(w, err)
			return
		}
		if req.Name == "read" {
			if permissions.ClassifyPath(clean) == permissions.PathApprovalOnce {
				if err = checkRemoteCredential(ctx, io, clean, false); err != nil {
					remoteError(w, err)
					return
				}
				if err = s.services.Permissions.AskFileOnce(ctx, run, req.CallID, "read", remoteResource(p.Workspace.CanonicalRoot, clean)); err != nil {
					writeError(w, 403, err.Error())
					return
				}
				if !s.sameSSHSession(ctx, run, io) {
					writeError(w, 409, "SSH target changed during consent; no replay")
					return
				}
			}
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
			out, err := remotessh.ReadLines(ctx, io, clean, args.Offset, args.Limit)
			if err != nil {
				remoteError(w, err)
				return
			}
			warning := s.services.Permissions.ReadConflicts(run, []string{clean})[clean]
			writeJSON(w, 200, struct {
				remotessh.LinePage
				Warning string `json:"concurrent_edit_warning,omitempty"`
			}{out, warning})
		} else {
			if !allowSearchStart(w, clean) {
				return
			}
			out, err := io.List(ctx, clean)
			if err != nil {
				remoteError(w, err)
				return
			}
			kept := out[:0]
			for _, entry := range out {
				if path.Base(entry.Name) == entry.Name && visibleToolPath(path.Join(clean, entry.Name)) {
					kept = append(kept, entry)
				}
			}
			writeJSON(w, 200, kept)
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
		if err = s.services.Permissions.Ask(ctx, run, capability, args.Command, fmt.Sprintf("Execute on SSH host in %s. sudo:true runs the ENTIRE command as root; separate sudo approval required. App keys are not forwarded. Not an OS sandbox.", p.Workspace.CanonicalRoot)); err != nil {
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
		if status.ID != io.Ref().AuthorityID || !tools.Owns(io) || !s.sameSSHSession(ctx, run, io) {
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
				if err == nil && !s.sameSSHSession(inputCtx, run, io) {
					return "", errors.New("SSH session changed during sudo approval; no replay")
				}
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
		if out.LogUnavailable && out.Summary == (runlog.Report{}) {
			// A legacy helper already dropped the middle. Never turn the retained
			// portion into a complete log or save it on the client.
			safe := runlog.NewCapture(nil)
			safe.Write([]byte(out.Output))
			log := safe.Finish()
			if log.Truncated || out.Truncated {
				out.Summary = log.Report
				out.Summary.Complete = false
				out.Summary.Truncated = true
			}
			if log.Redacted {
				out.Output = log.Output
			}
		}
		if ref := out.Summary.LogRef; ref != "" && !s.bindSSHLog(ctx, run, binding, tools, ref) {
			out.Summary.LogRef = ""
			out.Summary.Complete = false
			out.LogUnavailable = true
		}
		writeJSON(w, 200, out)
	default:
		writeError(w, 403, "tool not implemented for SSH; no local fallback")
	}
}

func (s *Server) runtimeIsSSH(ctx context.Context, run permissions.Run) bool {
	p, err := s.runtimeProject(ctx, run.ProjectID)
	// A remote root-key remains remote even if the project was removed.
	return err == nil && remoteProject(p) || permissions.IsRemoteRootKey(run.Root)
}

func (s *Server) sameSSHSession(ctx context.Context, run permissions.Run, io remotessh.WorkspaceIO) bool {
	if ctx.Err() != nil || run.Context != nil && run.Context.Err() != nil || s.validateRunRoot(ctx, run) != nil {
		return false
	}
	p, err := s.runtimeProject(ctx, run.ProjectID)
	if err != nil || !remoteProject(p) || permissions.RemoteRootKey(p.Workspace.AuthorityID, p.Workspace.RootIdentity) != run.Root || p.Workspace.CanonicalRoot != io.Ref().CanonicalRoot || s.store.CheckRemoteAvailable(ctx, p.Workspace.AuthorityID) != nil {
		return false
	}
	svc := s.services.Remote
	svc.mu.RLock()
	binding := svc.localTools[run.RunID]
	svc.mu.RUnlock()
	if binding == nil {
		return false
	}
	binding.mu.Lock()
	defer binding.mu.Unlock()
	return !binding.closed && binding.tools != nil && binding.tools.Owns(io)
}

func (s *Server) bindSSHLog(ctx context.Context, run permissions.Run, b *remoteToolBinding, tools *remotessh.ToolRun, ref string) bool {
	if !run.AllowsTool("read") || !run.AllowsPermission("file_read") || run.Context == nil || run.Context.Err() != nil || !strings.HasPrefix(ref, runlog.Prefix) || len(ref) != len(runlog.Prefix)+48 {
		return false
	}
	task, err := s.store.GetTaskIdentity(ctx, run.TaskID)
	if err != nil || task == nil || task.ProjectID != run.ProjectID || task.AssignedEmployeeID != run.EmployeeID {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || tools != b.tools || len(b.logs) >= 128 {
		return false
	}
	if b.logs == nil {
		b.logs = map[string]runlog.Owner{}
	}
	b.logs[ref] = logOwner(run, task)
	return true
}

// ServeSSHRunLog accepts only the original authenticated runtime envelope.
func (s *Server) ServeSSHRunLog(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run) {
	var req struct {
		Name   string     `json:"name"`
		CallID string     `json:"call_id"`
		Args   runLogArgs `json:"args"`
	}
	if decodeToolEnvelope(w, r, &req) {
		s.serveSSHLog(ctx, w, r, run, req.Name, req.CallID, req.Args)
	}
}
func (s *Server) serveSSHLog(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run, name, id string, args runLogArgs) {
	if !args.validFilters(w) {
		return
	}
	deny := func() { writeError(w, 403, "run log unavailable") }
	svc := s.services.Remote
	if svc == nil || s.services.Permissions == nil || (name != "read" && name != "grep") || !run.AllowsTool(name) || !run.AllowsPermission("file_read") || !permissions.IsRemoteRootKey(run.Root) || run.Context == nil || id == "" || len(id) > 128 || strings.ContainsRune(id, 0) || !strings.HasPrefix(args.Path, runlog.Prefix) {
		deny()
		return
	}
	svc.mu.RLock()
	b := svc.localTools[run.RunID]
	svc.mu.RUnlock()
	if b == nil {
		deny()
		return
	}
	tools := b.current()
	live := func() bool {
		cur, err := s.services.Permissions.Lookup(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil || ctx.Err() != nil || run.Context.Err() != nil || cur.RunID != run.RunID || cur.ProjectID != run.ProjectID || cur.TaskID != run.TaskID || cur.EmployeeID != run.EmployeeID || cur.Root != run.Root || cur.BindingRevision != run.BindingRevision || !cur.AllowsTool(name) || !cur.AllowsPermission("file_read") || cur.WorkspaceMissing != "" || s.validateRunRoot(ctx, run) != nil {
			return false
		}
		task, err := s.store.GetTask(ctx, run.TaskID)
		if err != nil || task == nil || task.Status != core.TaskRunning || task.Control != nil && task.Control.UserInterrupted || task.ProjectID != run.ProjectID || task.AssignedEmployeeID != run.EmployeeID {
			return false
		}
		latest, err := s.store.GetLatestRunByTask(ctx, run.TaskID)
		if err != nil || latest == nil || latest.ID != run.RunID || latest.EmployeeID != run.EmployeeID || latest.FinishedAt != nil || (latest.Status != core.RunRunning && latest.Status != core.RunStarting) {
			return false
		}
		project, err := s.runtimeProject(ctx, run.ProjectID)
		if err != nil || !remoteProject(project) || permissions.RemoteRootKey(project.Workspace.AuthorityID, project.Workspace.RootIdentity) != run.Root || s.store.CheckRemoteAvailable(ctx, project.Workspace.AuthorityID) != nil {
			return false
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		return !b.closed && tools != nil && tools == b.tools && b.logs[args.Path] == logOwner(run, task)
	}
	if !live() {
		deny()
		return
	}
	page, err := tools.ShellLog(ctx, name, args.Path, args.Query)
	if err != nil || !live() {
		deny()
		return
	}
	writeJSON(w, 200, page)
}
