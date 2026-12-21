package api

import (
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const maxFileBytes = 512 * 1024

var errFileNotText = errors.New("file is not UTF-8 text or exceeds 512 KiB")

func blockedPath(name string) bool { return permissions.ClassifyPath(name) == permissions.PathDenied }

func (s *Server) projectRoot(r *http.Request, id string) (string, error) {
	if id == "" {
		return "", errors.New("project_id required")
	}
	p, err := s.runtimeProject(r.Context(), id)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "", errors.New("project not found")
	}
	if core.IsDirectorylessProject(p) {
		return "", store.ErrDirectoryRequired
	}
	if remoteProject(p) {
		return "", errors.New("remote workspace cannot be resolved on the local filesystem")
	}
	if err := core.LocalRootUnavailable(p); err != nil {
		return "", err
	}
	root := p.RootPath
	if root == "." || root == "" {
		root = s.workspaceRoot
	}
	return filepath.Abs(root)
}
func (s *Server) allowedFile(root, name string) error { return s.checkFilePath(root, name, false) }
func (s *Server) checkFilePath(root, name string, verified bool) error {
	if !filepath.IsLocal(name) || blockedPath(name) {
		return errors.New("protected or non-local path")
	}
	// Forbid any symlink component. OpenRoot below independently prevents races
	// from escaping the root; the extra rule also prevents aliases to control data.
	current := root
	for _, part := range strings.Split(filepath.Clean(name), string(filepath.Separator)) {
		current = filepath.Join(current, part)
		st, err := os.Lstat(current)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return errors.New("symbolic links are not exposed by the file API")
		}
	}
	if s.services.DataDir != "" {
		data, _ := filepath.Abs(s.services.DataDir)
		target := filepath.Join(root, name)
		rel, err := filepath.Rel(data, target)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			if !verified && !s.registeredWorktree(root) {
				return errors.New("application data is protected")
			}
		}
	}
	return nil
}
func fileVersion(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
func readText(root *os.Root, name string) ([]byte, error) {
	// Lstat first: opening a FIFO or device for reading could block the request.
	if st, err := root.Lstat(name); err != nil {
		return nil, err
	} else if !st.Mode().IsRegular() {
		return nil, errors.New("regular text file required")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("regular text file required")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxFileBytes || !utf8.Valid(raw) || strings.ContainsRune(string(raw), '\x00') {
		return nil, errFileNotText
	}
	return raw, nil
}
func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	if !hasSelector(r.URL.Query()) && s.serveRemoteFile(w, r, "list") {
		return
	}
	rootPath, err := s.viewRoot(r, r.URL.Query().Get("project_id"))
	if writeRootUnavailable(w, err) {
		return
	}
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		writeError(w, 400, "cannot open project root")
		return
	}
	defer root.Close()
	files := make([]string, 0)
	verified := hasSelector(r.URL.Query()) && s.registeredWorktree(rootPath)
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if name == "." {
			return nil
		}
		if len(files) >= 5000 {
			return fs.SkipAll
		}
		if s.checkFilePath(rootPath, filepath.FromSlash(name), verified) != nil {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// Every regular file is listed (like remote projects) so links to large
		// images/PDFs/artifacts resolve; text editing keeps its own 512 KiB limit.
		if d.Type().IsRegular() {
			files = append(files, name)
		}
		return nil
	})
	if err != nil {
		writeError(w, 500, "cannot list project files")
		return
	}
	writeJSON(w, 200, files)
}
func (s *Server) handleReadFile(w http.ResponseWriter, r *http.Request) {
	if !hasSelector(r.URL.Query()) && s.serveRemoteFile(w, r, "read") {
		return
	}
	rootPath, err := s.viewRoot(r, r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	name := r.URL.Query().Get("path")
	if err = s.allowedFile(rootPath, name); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		writeError(w, 400, "cannot open project root")
		return
	}
	defer root.Close()
	raw, err := readText(root, name)
	if errors.Is(err, errFileNotText) {
		writeError(w, http.StatusUnsupportedMediaType, errFileNotText.Error())
		return
	}
	if err != nil {
		writeError(w, 404, "cannot read allowed text file")
		return
	}
	writeJSON(w, 200, map[string]string{"path": name, "content": string(raw), "version": fileVersion(raw)})
}
func (s *Server) handleSaveFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		workspaceSelector
		ProjectID       string `json:"project_id"`
		Path            string `json:"path"`
		Content         string `json:"content"`
		Version         string `json:"version"`
		ExpectedVersion string `json:"expected_version"`
		// Base is the text the editor loaded at Version; with it an outside
		// change to other lines is merged instead of refused.
		Base *string `json:"base"`
	}
	if err := decode(r, &req); err != nil || len(req.Content) > maxFileBytes || !utf8.ValidString(req.Content) || strings.ContainsRune(req.Content, '\x00') ||
		(req.Base != nil && (len(*req.Base) > maxFileBytes || !utf8.ValidString(*req.Base))) {
		writeError(w, 400, "valid UTF-8 file content <=512 KiB required")
		return
	}
	if req.Version == "" && req.ExpectedVersion != "" {
		req.Version = req.ExpectedVersion
	}
	if err := req.attach(r); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if !hasSelector(r.URL.Query()) && s.serveRemoteSave(w, r, req.ProjectID, req.Path, req.Version, req.Content, req.Base) {
		return
	}
	rootPath, err := s.viewRoot(r, req.ProjectID)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if err = s.allowedFile(rootPath, req.Path); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	if req.Version == "" {
		writeError(w, 428, "version required; read the file first (use new for creation)")
		return
	}
	leave, ok := s.rootPublication(w, rootPath)
	if !ok {
		return
	}
	defer leave()
	unlock := lockLocalFile(rootPath, req.Path)
	defer unlock()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		writeError(w, 400, "cannot open project root")
		return
	}
	defer root.Close()
	old, err := readText(root, req.Path)
	merged := false
	if err == nil && fileVersion(old) != req.Version {
		content, ok := mergeSave(req.Base, req.Version, req.Content, string(old))
		if !ok {
			writeSaveConflict(w)
			return
		}
		req.Content, merged = content, content != req.Content
	} else if os.IsNotExist(err) && req.Version != "new" {
		writeError(w, 409, "file changed; reload before saving")
		return
	}
	if err != nil && !os.IsNotExist(err) {
		writeError(w, 400, "cannot edit non-regular text file")
		return
	}
	// Use an exclusive root-confined temporary file and rename, never follow the
	// destination during write. The version check prevents stale editor overwrites.
	tmp := filepath.Join(filepath.Dir(req.Path), ".botsteam-edit-"+secret())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		writeError(w, 500, "cannot create edit checkpoint")
		return
	}
	defer root.Remove(tmp)
	_, err = f.Write([]byte(req.Content))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	mode := os.FileMode(0644)
	if err == nil {
		if st, e := root.Stat(req.Path); e == nil {
			mode = st.Mode().Perm()
		}
		err = root.Chmod(tmp, checkpointMode(mode))
	}
	if err == nil {
		if hasSelector(r.URL.Query()) || r.URL.Query().Has("task_id") {
			if check, e := s.viewRoot(r, req.ProjectID); e != nil || check != rootPath {
				writeError(w, 409, "workspace_binding_changed")
				return
			}
		}
		err = publishCheckpoint(root, tmp, req.Path, mode)
	}
	if windowsReplaceDenied(err) {
		writeError(w, 423, windowsReplaceMessage)
		return
	}
	if err != nil {
		writeError(w, 500, "save failed")
		return
	}
	writeSaved(w, req.Path, fileVersion([]byte(req.Content)), req.Content, merged)
}
func (s *Server) handleFileDiff(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.URL.Query().Get("source")) == "turn" {
		sealed, err := s.sealedManagedTurn(r)
		if err != nil {
			writeError(w, 409, "turn snapshot unavailable")
			return
		}
		if sealed != nil {
			s.sealedFileDiff(w, r, sealed)
			return
		}
	}
	if !hasSelector(r.URL.Query()) && s.serveRemoteFile(w, r, "diff") {
		return
	}
	rootPath, err := s.viewRoot(r, r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	name := filepath.Clean(r.URL.Query().Get("path"))
	if name == "." || s.allowedFile(rootPath, name) != nil {
		writeError(w, 403, "allowed relative project file required")
		return
	}
	source := strings.TrimSpace(r.URL.Query().Get("source"))
	var result *fileDiff
	if source != "" && source != "uncommitted" {
		result, err = computeSourceFileDiff(r.Context(), rootPath, name, source, r.URL.Query().Get("task_id"), r.URL.Query().Get("commit"))
	} else {
		result, err = computeFileDiff(r.Context(), rootPath, name)
	}
	if errors.Is(err, errNoSuchFile) {
		writeError(w, 404, err.Error())
		return
	}
	if err != nil {
		writeError(w, 400, "diff unavailable: "+err.Error())
		return
	}
	writeJSON(w, 200, result)
}

// writeRootUnavailable answers a deleted/moved local project folder as a state
// (409 + code), not a generic failure, so clients can keep the chat usable.
func writeRootUnavailable(w http.ResponseWriter, err error) bool {
	var missing *core.RootUnavailableError
	if !errors.As(err, &missing) {
		return false
	}
	writeJSON(w, 409, map[string]string{"error": missing.Error(), "code": "workspace_missing", "path": missing.Path})
	return true
}
