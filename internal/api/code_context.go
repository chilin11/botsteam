package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"botsteam/internal/codeindex"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
)

func (s *Server) serveCodeContext(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	if !run.AllowsTool("code_context") || run.WorkspaceMissing != "" {
		writeError(w, 403, "code_context requires an enabled files role and a workspace")
		return
	}
	var req codeindex.ContextRequest
	if json.Unmarshal(raw, &req) != nil {
		writeError(w, 400, "invalid code_context arguments")
		return
	}
	root, execGen, p, err := s.resolveLocalReadWorkspace(ctx, run)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if remoteProject(p) || permissions.IsRemoteRootKey(run.Root) {
		out, err := s.remoteCodeContext(ctx, run, req)
		if err != nil {
			remoteError(w, err)
			return
		}
		writeJSON(w, 200, out)
		return
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		writeError(w, 409, "cannot open project root")
		return
	}
	defer rootDir.Close()
	ws := codeindex.Workspace{
		FS:              codeindex.RootFS(rootDir),
		Hide:            s.localIndexHide(root),
		Identity:        fmt.Sprintf("%s:%s:%d", run.ProjectID, root, execGen),
		PermissionScope: runPermissionScope(run),
	}
	out, err := s.codeIndex.BuildContext(ctx, ws, req)
	if err != nil {
		writeError(w, 400, permissions.SafeText(err.Error(), 512))
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) serveTestImpact(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	if !run.AllowsTool("test_impact") || run.WorkspaceMissing != "" {
		writeError(w, 403, "test_impact requires an enabled files role and a workspace")
		return
	}
	var req codeindex.ImpactRequest
	if json.Unmarshal(raw, &req) != nil {
		writeError(w, 400, "invalid test_impact arguments")
		return
	}
	root, execGen, p, err := s.resolveLocalReadWorkspace(ctx, run)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if remoteProject(p) || permissions.IsRemoteRootKey(run.Root) {
		out, err := s.remoteTestImpact(ctx, run, req)
		if err != nil {
			remoteError(w, err)
			return
		}
		writeJSON(w, 200, out)
		return
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		writeError(w, 409, "cannot open project root")
		return
	}
	defer rootDir.Close()
	ws := codeindex.Workspace{
		FS:              codeindex.RootFS(rootDir),
		Hide:            s.localIndexHide(root),
		Identity:        fmt.Sprintf("%s:%s:%d", run.ProjectID, root, execGen),
		PermissionScope: runPermissionScope(run),
	}
	out, err := s.codeIndex.TestImpact(ctx, ws, req)
	if err != nil {
		writeError(w, 400, permissions.SafeText(err.Error(), 512))
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) serveGitInspect(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	if !run.AllowsTool("git_inspect") || run.WorkspaceMissing != "" {
		writeError(w, 403, "git_inspect is disabled for this role or workspace")
		return
	}
	var opts gitref.InspectOptions
	if json.Unmarshal(raw, &opts) != nil || opts.Validate() != nil {
		writeError(w, 400, "invalid git_inspect arguments")
		return
	}
	root, _, p, err := s.resolveLocalReadWorkspace(ctx, run)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	var res gitref.InspectResult
	if remoteProject(p) || permissions.IsRemoteRootKey(run.Root) {
		res, err = s.remoteGitInspect(ctx, run, opts)
		if err != nil {
			remoteError(w, err)
			return
		}
	} else {
		res, err = gitref.Inspect(ctx, root, opts)
		if err != nil {
			writeError(w, 400, permissions.SafeText(err.Error(), 512))
			return
		}
	}
	// Annotate file attribution using broker ownership and observed publications without guessing authorship.
	if len(res.Files) != 0 && s.services.Permissions != nil {
		publishedByMe := map[string]bool{}
		if s.store != nil && run.TaskID != "" {
			if pubs, err := s.store.NativePublications(ctx, run.TaskID); err == nil {
				for pth, chain := range pubs {
					for _, pub := range chain {
						if pub.Published && pub.RunID == run.RunID {
							publishedByMe[filepath.ToSlash(pth)] = true
							break
						}
					}
				}
			}
		}
		for i := range res.Files {
			rel := filepath.ToSlash(res.Files[i].Path)
			own, err := s.services.Permissions.FileOwnership(run, rel)
			otherActive := err == nil && (own.OtherClaim || own.OtherDeclared)
			mine := publishedByMe[rel] || (err == nil && own.CurrentClaim)
			switch {
			case otherActive && mine:
				res.Files[i].Attribution = "mixed"
			case otherActive:
				res.Files[i].Attribution = "other_bot_active"
			case mine:
				res.Files[i].Attribution = "current_bot"
			default:
				if res.Files[i].Attribution == "" {
					res.Files[i].Attribution = "unknown"
				}
			}
		}
	}
	// Filter out any protected paths defensively.
	res.Files = slices.DeleteFunc(res.Files, func(f gitref.InspectFile) bool {
		return permissions.ClassifyPath(f.Path) != permissions.PathNormal
	})
	writeJSON(w, 200, res)
}
