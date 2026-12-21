package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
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
	s.mux.HandleFunc("GET /api/permission-default", s.handlePermissionDefault)
	s.mux.HandleFunc("POST /api/permission-default", s.handlePermissionDefault)
	s.mux.HandleFunc("GET /api/preview", s.handlePreviewURL)
	s.previewServiceRoutes()
}
func (s *Server) handlePermissionPolicy(w http.ResponseWriter, r *http.Request) {
	projectID := r.URL.Query().Get("project_id")
	var req struct {
		ProjectID       string   `json:"project_id"`
		Capabilities    []string `json:"capabilities"`
		InheritDefault  bool     `json:"inherit_default"`
		BindingRevision *int64   `json:"expected_binding_revision"`
	}
	if r.Method == http.MethodPost {
		if decode(r, &req) != nil || (req.Capabilities == nil && !req.InheritDefault) || (req.Capabilities != nil && req.InheritDefault) {
			writeError(w, 400, "explicit capabilities or inherit_default required")
			return
		}
		projectID = req.ProjectID
	}
	root, err := s.projectPermissionRoot(r, projectID)
	if writeRootUnavailable(w, err) {
		return
	}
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
		if req.InheritDefault {
			err = s.services.Permissions.ResetPolicyAt(projectID, root, req.BindingRevision)
		} else {
			err = s.services.Permissions.SetPolicyAt(p, req.BindingRevision)
		}
		if errors.Is(err, permissions.ErrPolicyBindingChanged) {
			writeJSON(w, 409, map[string]string{"error": "project permission binding changed", "code": "stale_binding"})
			return
		}
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		raw, _ := json.Marshal(s.services.Permissions.PolicyState(projectID, root))
		_, _ = s.store.RecordEvent(r.Context(), "", "", "permission_policy_changed", string(raw))
	}
	writeJSON(w, 200, s.services.Permissions.PolicyState(projectID, root))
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
	if !hasSelector(r.URL.Query()) && s.serveRemotePreviewURL(w, r) {
		return
	}
	projectID, name := r.URL.Query().Get("project_id"), r.URL.Query().Get("path")
	target, err := s.viewTarget(r, projectID)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	var root string
	if target != nil {
		root = target.Root
	} else {
		root, err = s.projectRoot(r, projectID)
	}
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
	if err != nil || !st.Mode().IsRegular() || st.Size() > previewMaxBytes {
		writeError(w, 400, "preview requires a regular file <=8 MiB")
		return
	}
	link := s.previewURL(projectID, name)
	if target != nil {
		link = s.scopedPreview(*target, name)
	}
	writeJSON(w, 200, map[string]string{"url": link, "path": name})
}

// Static preview documents are deliberately opaque sandbox origins. The only
// unauthenticated access is a per-project, process-random capability URL. No API,
// credentials, network, popups, forms, frames or top-level navigation are granted.
func (s *Server) handlePreviewAsset(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/preview/"), "/", 3)
	var root, name string
	var err error
	managed := strings.HasPrefix(r.URL.Path, "/preview/wt/") && !(len(parts) == 3 && equal(parts[1], s.previewToken("wt")))
	if managed {
		root, name, err = s.managedAsset(r)
		if err != nil {
			http.Error(w, "preview unavailable", 404)
			return
		}
	} else {
		if len(parts) != 3 || !equal(parts[1], s.previewToken(parts[0])) {
			http.Error(w, "preview unavailable", 404)
			return
		}
		root, err = s.projectRoot(r, parts[0])
		name = parts[2]
	}
	if strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	if !managed && s.serveRemotePreviewAsset(w, r, parts[0], name) {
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
	if err != nil || !st.Mode().IsRegular() || st.Size() > previewMaxBytes {
		http.Error(w, "preview file unavailable", 400)
		return
	}
	setPreviewHeaders(w, name, st.Size())
	_, _ = io.Copy(w, io.LimitReader(f, previewMaxBytes))
}
