package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/codeindex"
	"botsteam/internal/codequery"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
)

// serveCodeQuery uses the stored project and frozen Run identity, never a host,
// working directory, command or endpoint supplied by the model. Explicit third-
// party MCP configuration is independent and is never forwarded to SSH.
func (s *Server) serveCodeQuery(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	if !run.AllowsTool("code_query") || run.WorkspaceMissing != "" || s.services.Permissions == nil {
		writeError(w, 403, "code query requires an enabled files role and a workspace")
		return
	}
	var q codequery.Request
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 32<<10 || dec.Decode(&q) != nil {
		writeError(w, 400, "invalid bounded code query")
		return
	}
	builtinOnly := false
	switch q.Operation {
	case "read_symbol":
		builtinOnly = true
	case "go_batch", "go_symbol_references", "go_search", "go_package_api", "find_symbol", "find_referencing_symbols", "get_symbols_overview", "find_code", "find_code_by_rule":
	default:
		writeError(w, 400, "unknown code query operation")
		return
	}
	ctx = s.withRuntimeProject(ctx, run.ProjectID)
	p, err := s.runtimeProject(ctx, run.ProjectID)
	if err != nil || p == nil || core.IsDirectorylessProject(p) {
		writeError(w, 409, "code query requires a live project folder")
		return
	}
	var execute func(context.Context, codequery.Request) (codequery.Result, error)
	var target string
	if remoteProject(p) || permissions.IsRemoteRootKey(run.Root) {
		project, io, err := s.sshRuntimeTarget(ctx, run)
		if err != nil {
			remoteError(w, err)
			return
		}
		defer io.Close()
		svc := s.services.Remote
		svc.mu.RLock()
		binding := svc.localTools[run.RunID]
		svc.mu.RUnlock()
		if binding == nil {
			writeError(w, 409, "SSH code query no longer bound")
			return
		}
		tools := binding.current()
		if tools == nil {
			writeError(w, 409, "SSH code query run ended")
			return
		}
		_, status := tools.CredentialTarget()
		if status.ID != io.Ref().AuthorityID {
			writeError(w, 409, "SSH code query session changed; no replay")
			return
		}
		target = "SSH " + project.Workspace.AuthorityID + ":" + project.Workspace.CanonicalRoot
		execute = func(ctx context.Context, q codequery.Request) (codequery.Result, error) {
			if tools != binding.current() || tools.Offline() {
				return codequery.Result{}, remotessh.ErrOffline
			}
			return tools.CodeQuery(ctx, q)
		}
	} else {
		if !filepath.IsAbs(p.RootPath) || !filepath.IsAbs(run.Root) {
			writeError(w, 409, "local project folder required")
			return
		}
		path := p.RootPath
		execGen := "main"
		if targetExec, ok := engine.PreparedExecution(run.Context); ok {
			if err := s.validateRunRoot(ctx, run); err != nil {
				writeError(w, 409, err.Error())
				return
			}
			path = targetExec.Root
			execGen = fmt.Sprintf("%s:%d", targetExec.Ref.BindingID, targetExec.Ref.Generation)
		}
		root, err := filepath.EvalSymlinks(path)
		if err != nil || root != run.Root {
			writeError(w, 409, "local project folder changed")
			return
		}
		st, err := os.Stat(root)
		if err != nil || !st.IsDir() {
			writeError(w, 409, "local project folder unavailable")
			return
		}
		target = "local " + root
		if builtinOnly {
			execute = func(ctx context.Context, q codequery.Request) (codequery.Result, error) {
				if err := s.validateRunRoot(ctx, run); err != nil {
					return codequery.Result{}, err
				}
				now, err := os.Lstat(root)
				if err != nil || !os.SameFile(st, now) {
					return codequery.Result{}, os.ErrNotExist
				}
				rootDir, err := os.OpenRoot(root)
				if err != nil {
					return codequery.Result{}, err
				}
				defer rootDir.Close()
				ws := codeindex.Workspace{
					FS:              codeindex.RootFS(rootDir),
					Hide:            s.localIndexHide(root),
					Identity:        run.ProjectID + ":" + root + ":" + execGen,
					PermissionScope: runPermissionScope(run),
				}
				return codequery.RunBuiltinSymbol(ctx, &s.codeIndex, ws, q.Args)
			}
		} else {
			poolScope := codequery.PoolScope{
				ProjectID:           run.ProjectID,
				CanonicalRoot:       root,
				FSIdentity:          fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano()),
				ExecutionGeneration: execGen,
				AuthorityEpoch:      "local",
				PermissionScope:     runPermissionScope(run),
			}
			execute = func(ctx context.Context, q codequery.Request) (codequery.Result, error) {
				if err := s.validateRunRoot(ctx, run); err != nil {
					return codequery.Result{}, err
				}
				now, err := os.Lstat(root)
				if err != nil || !os.SameFile(st, now) {
					return codequery.Result{}, os.ErrNotExist
				}
				return s.ensureCodeQueryPool().RunPrepared(ctx, poolScope, root, q)
			}
		}
	}
	if !builtinOnly {
		if err = s.services.Permissions.Ask(ctx, run, "mcp_execute", permissions.SafeText("Code query: "+q.Operation+" @ "+target, 1024), "Run a fixed code-analysis tool on the project host. First use may download pinned dependencies to that user's private tools directory; language servers may fetch dependencies and write indexes. No sudo. Not an OS sandbox."); err != nil {
			writeError(w, 403, err.Error())
			return
		}
	}
	out, err := execute(ctx, q)
	if err != nil {
		writeError(w, 400, permissions.SafeText(err.Error(), 1024))
		return
	}
	writeJSON(w, 200, out)
}

func runPermissionScope(run permissions.Run) string {
	return fmt.Sprintf("caps=%s;ro=%t;rev=%t", strings.Join(run.ToolCapabilities, ","), run.ReadOnly, run.ReviewOnly)
}

func (s *Server) localIndexHide(root string) func(string, bool) bool {
	return func(rel string, dir bool) bool {
		if s.allowedFile(root, rel) != nil {
			return true
		}
		return false
	}
}
