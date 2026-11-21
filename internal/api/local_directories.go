package api

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// maxLocalDirectoryEntries bounds one listing, matching the SSH helper picker.
const maxLocalDirectoryEntries = 2000

// GET /api/local/directories?path=<absolute>: folder picker for clients without
// a native dialog (Android, plain browser). Empty path starts at the computer
// account's home. Only real subdirectory names are returned; symlinked entries
// are not followed. can_create advertises the explicit New Folder endpoint,
// not filesystem writability. Choosing still uses POST /api/projects validation.
func (s *Server) handleLocalDirectories(w http.ResponseWriter, r *http.Request) {
	requested := r.URL.Query().Get("path")
	home, homeErr := os.UserHomeDir()
	if requested == "" {
		if homeErr != nil {
			writeError(w, http.StatusInternalServerError, "computer home directory unavailable")
			return
		}
		requested = home
	}
	if len(requested) > 4096 || !filepath.IsAbs(requested) || strings.ContainsRune(requested, 0) {
		writeError(w, http.StatusBadRequest, "absolute folder path required")
		return
	}
	canonical, err := filepath.EvalSymlinks(filepath.Clean(requested))
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			writeError(w, http.StatusForbidden, "cannot read this folder")
			return
		}
		writeError(w, http.StatusNotFound, "folder not found")
		return
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "folder required")
		return
	}
	entries, err := os.ReadDir(canonical)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			writeError(w, http.StatusForbidden, "cannot read this folder")
			return
		}
		writeError(w, http.StatusInternalServerError, "cannot list this folder")
		return
	}
	list := []map[string]any{}
	truncated := false
	for _, entry := range entries {
		if !entry.Type().IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if len(list) >= maxLocalDirectoryEntries {
			truncated = true
			break
		}
		name := entry.Name()
		list = append(list, map[string]any{
			"name":   name,
			"path":   filepath.Join(canonical, name),
			"hidden": strings.HasPrefix(name, "."),
		})
	}
	sort.SliceStable(list, func(i, j int) bool {
		return strings.ToLower(list[i]["name"].(string)) < strings.ToLower(list[j]["name"].(string))
	})
	out := map[string]any{"path": canonical, "entries": list, "truncated": truncated, "separator": string(filepath.Separator), "can_create": true}
	if parent := filepath.Dir(canonical); parent != canonical {
		out["parent"] = parent
	}
	if homeErr == nil {
		out["home"] = home
	}
	writeJSON(w, http.StatusOK, out)
}
