package api

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// POST /api/local/directories/create is the authenticated UI picker's New Folder
// action, not a model tool or a permission grant. It creates exactly one entry
// under an existing parent, never adopts/overwrites an entry and never mkdir -p.
func (s *Server) handleCreateLocalDirectory(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if decode(r, &in) != nil || !validLocalFolderName(in.Name) || len(in.Parent) > 4096 ||
		!filepath.IsAbs(in.Parent) || strings.ContainsRune(in.Parent, 0) {
		writeError(w, http.StatusBadRequest, "existing absolute parent and a single valid folder name required")
		return
	}
	parent, err := filepath.EvalSymlinks(filepath.Clean(in.Parent))
	if err != nil {
		localDirectoryCreateError(w, err)
		return
	}
	// Pin the existing parent so swapping a path component cannot redirect Mkdir.
	root, err := os.OpenRoot(parent)
	if err != nil {
		localDirectoryCreateError(w, err)
		return
	}
	defer root.Close()
	if err = root.Mkdir(in.Name, 0o755); err != nil {
		localDirectoryCreateError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"path": filepath.Join(parent, in.Name), "created": true})
}

func localDirectoryCreateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fs.ErrExist):
		writeError(w, http.StatusConflict, "a file or folder with that name already exists")
	case errors.Is(err, fs.ErrPermission):
		writeError(w, http.StatusForbidden, "cannot create a folder here")
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, "parent folder not found")
	default:
		writeError(w, http.StatusBadRequest, "cannot create a folder in this parent")
	}
}

func validLocalFolderName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 || !utf8.ValidString(name) ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") ||
		strings.ContainsAny(name, `/\:*?"<>|`) || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	// Portable names also avoid Windows device aliases, including extension forms.
	base := strings.ToUpper(strings.SplitN(name, ".", 2)[0])
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return false
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if strings.HasPrefix(base, prefix) {
			suffix := strings.TrimPrefix(base, prefix)
			if len([]rune(suffix)) == 1 && strings.Contains("123456789¹²³", suffix) {
				return false
			}
		}
	}
	return true
}
