package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/permissions"
)

func (s *Server) workbenchRoutes() {
	s.mux.HandleFunc("GET /api/permission-policy", s.handlePermissionPolicy)
	s.mux.HandleFunc("POST /api/permission-policy", s.handlePermissionPolicy)
	s.mux.HandleFunc("GET /api/preview", s.handlePreviewURL)
}
func (s *Server) handlePermissionPolicy(w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get("project_id")
	var req struct {
		ProjectID    string   `json:"project_id"`
		Capabilities []string `json:"capabilities"`
	}
	if r.Method == http.MethodPost {
		if decode(r, &req) != nil || req.Capabilities == nil {
			writeError(w, 400, "explicit project_id and capabilities array required")
			return
		}
		projectID = req.ProjectID
	}
	root, err := s.projectPermissionRoot(r, projectID)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if s.services.Permissions == nil {
		writeError(w, 503, "permission service unavailable")
		return
	}
	if r.Method == http.MethodPost {
		p := permissions.Policy{ProjectID: projectID, Root: root, Capabilities: req.Capabilities}
		if err = s.services.Permissions.SetPolicy(p); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		raw, _ := json.Marshal(p)
		_, _ = s.store.RecordEvent(r.Context(), "", "", "permission_policy_changed", string(raw))
	}
	writeJSON(w, 200, s.services.Permissions.Policy(projectID, root))
}
func (s *Server) previewToken(projectID string) string {
	mac := hmac.New(sha256.New, []byte(s.security.preview))
	mac.Write([]byte(projectID))
	return hex.EncodeToString(mac.Sum(nil))
}
func (s *Server) previewURL(projectID, name string) string {
	parts := strings.Split(filepath.ToSlash(name), "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return "/preview/" + url.PathEscape(projectID) + "/" + s.previewToken(projectID) + "/" + strings.Join(parts, "/")
}
func (s *Server) handlePreviewURL(w http.ResponseWriter, r *http.Request) {
	if s.serveRemotePreviewURL(w, r) {
		return
	}
	projectID, name := r.URL.Query().Get("project_id"), r.URL.Query().Get("path")
	root, err := s.projectRoot(r, projectID)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if s.allowedFile(root, name) != nil {
		writeError(w, 403, "preview requires an allowed project file")
		return
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		writeError(w, 404, "project root unavailable")
		return
	}
	defer dir.Close()
	f, err := dir.Open(name)
	if err != nil {
		writeError(w, 404, "preview file not found")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
		writeError(w, 400, "preview requires a regular file <=8 MiB")
		return
	}
	writeJSON(w, 200, map[string]string{"url": s.previewURL(projectID, name), "path": name})
}

// Static preview documents are deliberately opaque sandbox origins. The only
// unauthenticated access is a per-project, process-random capability URL. No API,
// credentials, network, popups, forms, frames or top-level navigation are granted.
func (s *Server) handlePreviewAsset(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/preview/"), "/", 3)
	if len(parts) != 3 || !equal(parts[1], s.previewToken(parts[0])) {
		http.Error(w, "preview unavailable", 404)
		return
	}
	root, err := s.projectRoot(r, parts[0])
	name := parts[2]
	if strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	if s.serveRemotePreviewAsset(w, r, parts[0], name) {
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 403)
		return
	}
	if s.allowedFile(root, name) != nil {
		http.Error(w, "preview path denied", 403)
		return
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		http.Error(w, "project unavailable", 404)
		return
	}
	defer dir.Close()
	f, err := dir.Open(name)
	if err != nil {
		http.Error(w, "file not found", 404)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
		http.Error(w, "preview file unavailable", 400)
		return
	}
	w.Header().Del("X-Frame-Options")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; media-src 'self' data: blob:; connect-src 'none'; frame-src 'none'; object-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", fmt.Sprint(st.Size()))
	_, _ = io.Copy(w, io.LimitReader(f, 8<<20))
}
