package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/search"
)

func (s *Server) serveRepoMap(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	// Managed execution verification invokes Git. Do not bypass that check or
	// advertise a pure-Go tool for such runs.
	if _, managed := engine.PreparedExecution(run.Context); managed || !run.AllowsTool("repo_map") {
		writeError(w, 403, "repo_map unavailable")
		return
	}
	if failure := checkArgumentJSON(raw, false); failure != nil {
		writeArgumentFailure(w, failure)
		return
	}
	var args map[string]json.RawMessage
	var scopePath string
	if json.Unmarshal(raw, &args) != nil || args == nil || len(args) > 1 || len(args) == 1 && (json.Unmarshal(args["path"], &scopePath) != nil || string(args["path"]) == "null") {
		writeError(w, 400, "expected optional path")
		return
	}
	if !allowSearchStart(w, scopePath) {
		return
	}
	start, _ := search.Clean(scopePath)
	valid := func() bool {
		project, err := s.store.GetProject(ctx, run.ProjectID)
		if err != nil || project == nil || remoteProject(project) || core.IsDirectorylessProject(project) || project.RootPath != run.Root {
			return false
		}
		revision, err := s.store.ProjectBindingRevision(ctx, run.ProjectID)
		if err != nil || revision != run.BindingRevision {
			return false
		}
		st, err := os.Lstat(run.Root)
		return err == nil && run.RepoMapRootMatches(st)
	}
	if !valid() {
		writeError(w, 409, "project binding changed")
		return
	}
	real, err := filepath.EvalSymlinks(run.Root)
	if err != nil || s.allowedFile(real, start) != nil {
		writeError(w, 403, "protected or non-local path")
		return
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		writeError(w, 409, "project unavailable")
		return
	}
	defer root.Close()
	st, err := root.Stat(".")
	if err != nil || !run.RepoMapRootMatches(st) {
		writeError(w, 409, "project root changed")
		return
	}
	scope := search.MapScope{Project: run.ProjectID, Root: real, Revision: run.BindingRevision}
	hide := s.searchHide(real)
	if data := s.services.DataDir; data != "" {
		canonical, e := filepath.EvalSymlinks(data)
		if e != nil && !os.IsNotExist(e) {
			writeError(w, 403, "data directory unavailable")
			return
		}
		if e == nil {
			if within, e := filepath.Rel(canonical, real); e == nil && filepath.IsLocal(within) {
				writeError(w, 403, "application data is protected")
				return
			}
			hide = searchHideData(real, canonical)
		}
	}
	if hide(start, true) {
		writeError(w, 403, "protected or non-local path")
		return
	}
	out, err := search.RepoMap(ctx, root, scope, start, hide)
	if !valid() {
		writeError(w, 409, "project binding changed")
		return
	}
	writeSearchResult(w, out, err)
}
