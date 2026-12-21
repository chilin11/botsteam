package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
	"botsteam/internal/search"
)

// searchTimeout bounds one grep/find/ls call; the walk itself is budgeted too.
const searchTimeout = 30 * time.Second

// serveSearchTool answers the read-only grep/find/ls tools for a local project.
// Like read, these need no approval: the walk is confined to the project root,
// never follows links and withholds the same protected paths as the file API.
func (s *Server) serveSearchTool(ctx context.Context, w http.ResponseWriter, run permissions.Run, name string, raw json.RawMessage) {
	if name == "repo_map" {
		s.serveRepoMap(ctx, w, run, raw)
		return
	}
	if s.runtimeIsSSH(ctx, run) {
		writeError(w, 403, "SSH projects search through the remote executor; no local fallback")
		return
	}
	project, err := s.runtimeProject(ctx, run.ProjectID)
	if err != nil || project == nil || core.IsDirectorylessProject(project) || run.Root == "" {
		writeError(w, 400, "add a project folder before searching files")
		return
	}
	if st, err := os.Lstat(run.Root); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		writeError(w, 409, "project root changed")
		return
	}
	var args search.GrepRequest
	if err := json.Unmarshal(raw, &args); err != nil {
		writeError(w, 400, "invalid search arguments")
		return
	}
	if !allowSearchStart(w, args.Path) {
		return
	}
	start, _ := search.Clean(args.Path)
	if s.allowedFile(run.Root, start) != nil {
		writeError(w, 403, "protected or non-local path")
		return
	}
	root, err := os.OpenRoot(run.Root)
	if err != nil {
		writeError(w, 404, "project unavailable")
		return
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	result, err := search.Run(ctx, root.FS(), name, args, s.searchHide(run.Root))
	writeSearchResult(w, result, err)
}

// searchHide withholds protected names and the App's own data directory.
func (s *Server) searchHide(root string) search.Hide {
	return searchHideData(root, s.services.DataDir)
}

func searchHideData(root, dataDir string) search.Hide {
	data := ""
	if dataDir != "" {
		if abs, err := filepath.Abs(dataDir); err == nil {
			if rel, err := filepath.Rel(root, abs); err == nil && filepath.IsLocal(rel) {
				data = rel
			}
		}
	}
	return func(rel string, _ bool) bool {
		if permissions.ClassifyPath(rel) != permissions.PathNormal {
			return true
		}
		if data != "" {
			// Use the same platform containment rule as allowedFile, including
			// Windows case-insensitive matching and component boundaries.
			within, err := filepath.Rel(data, filepath.FromSlash(rel))
			return err == nil && filepath.IsLocal(within)
		}
		return false
	}
}

// serveSSHSearch runs grep/find on the SSH helper. Results are filtered again
// locally so protected paths stay hidden even if the helper's own rules differ.
func (s *Server) serveSSHSearch(ctx context.Context, w http.ResponseWriter, io remotessh.WorkspaceIO, name string, raw json.RawMessage) {
	if name == "repo_map" {
		writeError(w, 403, "repo_map unavailable over SSH")
		return
	}
	var args search.GrepRequest
	if err := json.Unmarshal(raw, &args); err != nil {
		writeError(w, 400, "invalid search arguments")
		return
	}
	if !allowSearchStart(w, args.Path) {
		return
	}
	searcher, ok := io.(remotessh.Searcher)
	if !ok {
		remoteError(w, remotessh.ErrHelperOutdated)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	switch name {
	case "grep":
		out, err := searcher.Grep(ctx, args)
		if err != nil {
			remoteSearchError(w, err)
			return
		}
		kept := out.Matches[:0]
		for _, m := range out.Matches {
			if visibleToolPath(m.Path) {
				kept = append(kept, m)
			}
		}
		out.Matches = kept
		writeJSON(w, 200, out)
	case "find":
		out, err := searcher.Find(ctx, search.FindRequest{Pattern: args.Pattern, Path: args.Path, Limit: args.Limit})
		if err != nil {
			remoteSearchError(w, err)
			return
		}
		kept := out.Paths[:0]
		for _, p := range out.Paths {
			if visibleToolPath(p) {
				kept = append(kept, p)
			}
		}
		out.Paths = kept
		writeJSON(w, 200, out)
	default:
		writeError(w, 400, "unknown search tool")
	}
}

func allowSearchStart(w http.ResponseWriter, raw string) bool {
	start, err := search.Clean(raw)
	if err != nil || permissions.ClassifyPath(start) == permissions.PathDenied {
		writeError(w, 403, "protected or non-local path")
		return false
	}
	if permissions.ClassifyPath(start) == permissions.PathApprovalOnce {
		writeError(w, 403, "credential files are excluded from search; use explicit read")
		return false
	}
	return true
}

func visibleToolPath(name string) bool {
	clean, err := search.Clean(name)
	return err == nil && clean == name && clean != "." && permissions.ClassifyPath(clean) == permissions.PathNormal
}

func remoteSearchError(w http.ResponseWriter, err error) {
	if errors.Is(err, search.ErrInvalid) || strings.Contains(err.Error(), search.ErrInvalid.Error()) {
		writeError(w, 400, err.Error())
		return
	}
	remoteError(w, err)
}

// Grep forwards the optional helper search; older helpers report outdated.
func (w stableWorkspace) Grep(ctx context.Context, req search.GrepRequest) (search.GrepResult, error) {
	s, ok := w.WorkspaceIO.(remotessh.Searcher)
	if !ok {
		return search.GrepResult{}, remotessh.ErrHelperOutdated
	}
	return s.Grep(ctx, req)
}

// Find forwards the optional helper path search.
func (w stableWorkspace) Find(ctx context.Context, req search.FindRequest) (search.FindResult, error) {
	s, ok := w.WorkspaceIO.(remotessh.Searcher)
	if !ok {
		return search.FindResult{}, remotessh.ErrHelperOutdated
	}
	return s.Find(ctx, req)
}

func writeSearchResult(w http.ResponseWriter, result any, err error) {
	switch {
	case errors.Is(err, search.ErrInvalid):
		writeError(w, 400, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, 504, "search timed out; narrow path, glob or pattern")
	case err != nil:
		writeError(w, 500, "search failed")
	default:
		writeJSON(w, 200, result)
	}
}
