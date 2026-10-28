package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const maxFileBytes = 512 * 1024

func blockedPath(name string) bool {
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		p := strings.ToLower(part)
		if p == ".git" || p == ".botsteam" || p == ".pi" || p == ".ssh" || p == ".aws" || p == ".gnupg" || strings.HasPrefix(p, ".env") || p == "auth.json" || p == "models.json" || p == "models-store.json" || p == "credentials" || p == "credentials.json" || p == "botsteam" {
			return true
		}
	}
	lower := strings.ToLower(name)
	for _, ext := range []string{".db", ".db-wal", ".db-shm", ".pem", ".key", ".p12", ".pfx"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}
func (s *Server) projectRoot(r *http.Request, id string) (string, error) {
	if id == "" {
		return "", errors.New("project_id required")
	}
	p, err := s.store.GetProject(r.Context(), id)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "", errors.New("project not found")
	}
	root := p.RootPath
	if root == "." || root == "" {
		root = s.workspaceRoot
	}
	return filepath.Abs(root)
}
func (s *Server) allowedFile(root, name string) error {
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
			return errors.New("application data is protected")
		}
	}
	return nil
}
func fileVersion(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
func readText(root *os.Root, name string) ([]byte, error) {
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
		return nil, errors.New("file is not UTF-8 text or exceeds 512 KiB")
	}
	return raw, nil
}
func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	rootPath, err := s.projectRoot(r, r.URL.Query().Get("project_id"))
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
		if s.allowedFile(rootPath, filepath.FromSlash(name)) != nil {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if st, e := d.Info(); e == nil && st.Size() <= maxFileBytes {
				files = append(files, name)
			}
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
	rootPath, err := s.projectRoot(r, r.URL.Query().Get("project_id"))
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
	if err != nil {
		writeError(w, 404, "cannot read allowed text file")
		return
	}
	writeJSON(w, 200, map[string]string{"path": name, "content": string(raw), "version": fileVersion(raw)})
}
func (s *Server) handleSaveFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID       string `json:"project_id"`
		Path            string `json:"path"`
		Content         string `json:"content"`
		Version         string `json:"version"`
		ExpectedVersion string `json:"expected_version"`
	}
	if err := decode(r, &req); err != nil || len(req.Content) > maxFileBytes || !utf8.ValidString(req.Content) || strings.ContainsRune(req.Content, '\x00') {
		writeError(w, 400, "valid UTF-8 file content <=512 KiB required")
		return
	}
	if req.Version == "" && req.ExpectedVersion != "" {
		req.Version = req.ExpectedVersion
	}
	rootPath, err := s.projectRoot(r, req.ProjectID)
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
	s.security.fileMu.Lock()
	defer s.security.fileMu.Unlock()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		writeError(w, 400, "cannot open project root")
		return
	}
	defer root.Close()
	old, err := readText(root, req.Path)
	if (err == nil && fileVersion(old) != req.Version) || (os.IsNotExist(err) && req.Version != "new") {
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
	if err == nil {
		mode := os.FileMode(0644)
		if st, e := root.Stat(req.Path); e == nil {
			mode = st.Mode().Perm()
		}
		err = root.Chmod(tmp, mode)
	}
	if err == nil {
		err = root.Rename(tmp, req.Path)
	}
	if err != nil {
		writeError(w, 500, "save failed")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": req.Path, "version": fileVersion([]byte(req.Content))})
}
func computeFileDiff(rootPath, relPath string) (diffText string, additions int, deletions int, status string) {
	status = "modified"
	if _, err := os.Stat(filepath.Join(rootPath, ".git")); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", "diff", "HEAD", "--", relPath)
		cmd.Dir = rootPath
		out, err := cmd.Output()
		if err == nil && len(out) > 0 {
			diffText = string(out)
		} else {
			cmd2 := exec.CommandContext(ctx, "git", "diff", "--", relPath)
			cmd2.Dir = rootPath
			out2, err2 := cmd2.Output()
			if err2 == nil && len(out2) > 0 {
				diffText = string(out2)
			} else {
				stCmd := exec.CommandContext(ctx, "git", "status", "--porcelain", "--", relPath)
				stCmd.Dir = rootPath
				stOut, _ := stCmd.Output()
				if strings.HasPrefix(strings.TrimSpace(string(stOut)), "??") {
					status = "added"
					cmd3 := exec.CommandContext(ctx, "git", "diff", "--no-index", "/dev/null", relPath)
					cmd3.Dir = rootPath
					out3, _ := cmd3.Output()
					diffText = string(out3)
				}
			}
		}
	}
	if diffText == "" {
		fullPath := filepath.Join(rootPath, relPath)
		if data, err := os.ReadFile(fullPath); err == nil && len(data) <= maxFileBytes && utf8.Valid(data) {
			lines := strings.Split(string(data), "\n")
			additions = len(lines)
			diffText = fmt.Sprintf("@@ -0,0 +1,%d @@\n", len(lines))
			for _, line := range lines {
				diffText += "+" + line + "\n"
			}
			status = "added"
			return
		}
		diffText = "No changes detected."
		status = "unchanged"
		return
	}
	for _, line := range strings.Split(diffText, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			additions++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			deletions++
		}
	}
	if additions > 0 && deletions == 0 {
		status = "added"
	} else if additions == 0 && deletions > 0 {
		status = "deleted"
	}
	return
}
func (s *Server) handleFileDiff(w http.ResponseWriter, r *http.Request) {
	rootPath, err := s.projectRoot(r, r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	name := r.URL.Query().Get("path")
	if err = s.allowedFile(rootPath, name); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	diffText, additions, deletions, status := computeFileDiff(rootPath, name)
	writeJSON(w, 200, map[string]any{
		"path":      name,
		"diff":      diffText,
		"status":    status,
		"additions": additions,
		"deletions": deletions,
	})
}
