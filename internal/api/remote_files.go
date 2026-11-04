package api

import (
	"botsteam/internal/core"
	"botsteam/internal/remotessh"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"strings"
)

func (s *Server) remoteFileProject(r *http.Request, id string) (*core.Project, bool) {
	p, err := s.store.GetProject(r.Context(), id)
	return p, err == nil && remoteProject(p)
}
func (s *Server) openRemoteFiles(ctx context.Context, p *core.Project) (remotessh.WorkspaceIO, error) {
	if s.services.Remote == nil {
		return nil, remotessh.ErrOffline
	}
	return s.services.Remote.Workspace(ctx, p.Workspace)
}
func (s *Server) serveRemoteFile(w http.ResponseWriter, r *http.Request, operation string) bool {
	p, remote := s.remoteFileProject(r, r.URL.Query().Get("project_id"))
	if !remote {
		return false
	}
	io, err := s.openRemoteFiles(r.Context(), p)
	if err != nil {
		remoteError(w, err)
		return true
	}
	defer io.Close()
	if operation == "list" {
		files := []string{}
		queue := []string{""}
		visited := 0
		for len(queue) > 0 && len(files) < 5000 && visited < 5000 {
			dir := queue[0]
			queue = queue[1:]
			visited++
			entries, e := io.List(r.Context(), dir)
			if e != nil {
				remoteError(w, e)
				return true
			}
			for _, entry := range entries {
				if entry.Name == "" || entry.Name == "." || entry.Name == ".." || strings.ContainsAny(entry.Name, "/\\\x00") {
					remoteError(w, remotessh.ErrEscape)
					return true
				}
				name := entry.Name
				if dir != "" {
					name = dir + "/" + name
				}
				if blockedPath(name) {
					continue
				}
				if entry.Directory {
					if strings.Count(name, "/") < 64 && len(queue) < 5000 {
						queue = append(queue, name)
					}
				} else { // larger/binary files are listed so they can be downloaded
					files = append(files, name)
					if len(files) >= 5000 {
						break
					}
				}
			}
		}
		writeJSON(w, 200, files)
		return true
	}
	name := r.URL.Query().Get("path")
	if name == "" || blockedPath(name) {
		remoteError(w, remotessh.ErrEscape)
		return true
	}
	if operation == "diff" {
		s.serveRemoteDiff(w, r, io, name)
		return true
	}
	snapshot, err := io.Read(r.Context(), name)
	if err != nil {
		remoteError(w, err)
		return true
	}
	writeJSON(w, 200, snapshot)
	return true
}
func (s *Server) serveRemoteSave(w http.ResponseWriter, r *http.Request, id, name, version, content string, base *string) bool {
	p, remote := s.remoteFileProject(r, id)
	if !remote {
		return false
	}
	if name == "" || blockedPath(name) {
		remoteError(w, remotessh.ErrEscape)
		return true
	}
	if version == "" {
		remoteError(w, remotessh.ErrVersionRequired)
		return true
	}
	if version == "new" {
		version = "missing" // the local editor's creation token; CAS still applies
	}
	if err := s.store.CheckRemoteAvailable(r.Context(), p.Workspace.AuthorityID); err != nil {
		remoteError(w, err)
		return true
	}
	io, err := s.openRemoteFiles(r.Context(), p)
	if err != nil {
		remoteError(w, err)
		return true
	}
	defer io.Close()
	snapshot, err := io.Apply(r.Context(), name, version, content)
	merged := false
	if errors.Is(err, remotessh.ErrConflict) && base != nil {
		// Same rule as local saves: merge an outside change to other lines,
		// then write against the version just read (CAS still applies).
		current, readErr := io.Read(r.Context(), name)
		if readErr != nil {
			remoteError(w, readErr)
			return true
		}
		combined, ok := mergeSave(base, version, content, current.Content)
		if !ok {
			writeSaveConflict(w)
			return true
		}
		content, merged = combined, combined != content
		snapshot, err = io.Apply(r.Context(), name, current.Version, content)
	}
	if err != nil {
		remoteError(w, err)
		return true
	}
	writeSaved(w, snapshot.Path, snapshot.Version, content, merged)
	return true
}
func (s *Server) serveRemotePreviewURL(w http.ResponseWriter, r *http.Request) bool {
	id, name := r.URL.Query().Get("project_id"), r.URL.Query().Get("path")
	p, remote := s.remoteFileProject(r, id)
	if !remote {
		return false
	}
	if name == "" || blockedPath(name) {
		remoteError(w, remotessh.ErrEscape)
		return true
	}
	io, err := s.openRemoteFiles(r.Context(), p)
	if err != nil {
		remoteError(w, err)
		return true
	}
	defer io.Close()
	if _, err = io.Read(r.Context(), name); err != nil {
		remoteError(w, err)
		return true
	}
	writeJSON(w, 200, map[string]string{"url": s.previewURL(id, name), "path": name})
	return true
}
func (s *Server) serveRemotePreviewAsset(w http.ResponseWriter, r *http.Request, id, name string) bool {
	p, remote := s.remoteFileProject(r, id)
	if !remote {
		return false
	}
	if blockedPath(name) {
		http.Error(w, "preview path denied", 403)
		return true
	}
	io, err := s.openRemoteFiles(r.Context(), p)
	if err != nil {
		http.Error(w, "remote preview offline", 503)
		return true
	}
	defer io.Close()
	snapshot, err := io.Read(r.Context(), name)
	if err != nil {
		http.Error(w, "remote text asset unavailable", 404)
		return true
	}
	w.Header().Del("X-Frame-Options")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; media-src 'self' data: blob:; connect-src 'none'; frame-src 'none'; object-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'")
	typ := mime.TypeByExtension(strings.ToLower(path.Ext(name)))
	if typ == "" {
		typ = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Length", fmt.Sprint(len(snapshot.Content)))
	_, _ = w.Write([]byte(snapshot.Content))
	return true
}

func remoteTextPath(ref *core.WorkspaceRef, value string) (string, error) {
	if ref == nil || value == "" || len(value) > 8192 || strings.ContainsAny(value, "\x00\r\n") {
		return "", remotessh.ErrEscape
	}
	// This is protocol-relative component validation, not local filepath logic.
	if ref.OS == "windows" {
		value = strings.ReplaceAll(value, `\`, "/")
	}
	root := strings.TrimRight(strings.ReplaceAll(ref.CanonicalRoot, `\`, "/"), "/")
	if strings.HasPrefix(value, root+"/") {
		value = strings.TrimPrefix(value, root+"/")
	}
	if strings.HasPrefix(value, "/") || strings.Contains(value, ":") || strings.Contains(value, `\`) {
		return "", remotessh.ErrEscape
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return "", remotessh.ErrEscape
		}
	}
	if blockedPath(value) {
		return "", errors.New("protected remote path")
	}
	return value, nil
}

// serveRemoteDiff compares the remote working file with the remote Git HEAD blob
// read by the helper. Without a repository/commit it reports Baseline "none".
func (s *Server) serveRemoteDiff(w http.ResponseWriter, r *http.Request, io remotessh.WorkspaceIO, name string) {
	base, err := io.GitHead(r.Context(), name)
	if err != nil {
		remoteError(w, err)
		return
	}
	current, err := io.Read(r.Context(), name)
	exists, currentTooLarge := err == nil, false
	if err != nil && !errors.Is(err, remotessh.ErrNotFound) {
		// Oversized or non-UTF-8 working content: report bounded, never guess.
		exists, currentTooLarge = true, true
	}
	result, err := buildFileDiff(name, []byte(current.Content), exists, currentTooLarge, []byte(base.Content), base.Tracked, base.TooLarge || base.Binary)
	if errors.Is(err, errNoSuchFile) {
		writeError(w, 404, err.Error())
		return
	}
	if err != nil {
		writeError(w, 400, "diff unavailable: "+err.Error())
		return
	}
	if base.Binary {
		result.Binary, result.Truncated = true, false
	}
	writeJSON(w, 200, result)
}
