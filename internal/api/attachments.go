package api

import (
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Registered on the ordinary authenticated/CSRF-protected mux, never /runtime.
func (s *Server) registerAttachmentRoutes() {
	s.mux.HandleFunc("POST /api/attachments", s.handleUploadAttachment)
	s.mux.HandleFunc("GET /api/attachments/{id}", s.handleReadAttachment)
	s.mux.HandleFunc("DELETE /api/attachments/{id}", s.handleDeleteAttachment)
}

// requestBodyLimit keeps the global 2 MiB cap for every request except the
// single raw attachment upload. Authentication and CSRF checks still run after
// this limit is installed; the handler applies the exact per-file limit.
func requestBodyLimit(r *http.Request) int64 {
	if r.Method == http.MethodPost && r.URL.Path == "/api/attachments" {
		return core.MaxAttachmentBytes + 64<<10
	}
	return 2 << 20
}

func attachmentScope(r *http.Request) core.AttachmentScope {
	q := r.URL.Query()
	return core.AttachmentScope{ProjectID: q.Get("project_id"), ConversationID: q.Get("conversation_id"), Channel: q.Get("channel"), EmployeeID: q.Get("employee_id")}
}

func (s *Server) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/octet-stream" {
		writeError(w, http.StatusUnsupportedMediaType, "upload one raw application/octet-stream file")
		return
	}
	// Streamed to private storage; the store enforces the 100 MiB limit.
	a, err := s.store.CreateAttachmentFrom(r.Context(), attachmentScope(r), r.URL.Query().Get("name"), r.Body)
	if err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) || strings.Contains(err.Error(), "100 MiB") {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, a)
}

func (s *Server) handleReadAttachment(w http.ResponseWriter, r *http.Request) {
	a, file, err := s.store.OpenAttachment(r.Context(), r.PathValue("id"), r.URL.Query().Get("project_id"))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrAttachmentNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, "attachment unavailable in this project")
		return
	}
	disposition := "attachment"
	if r.URL.Query().Get("download") != "1" && a.Kind == "image" {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", a.MIMEType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": a.Name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	defer file.Close()
	http.ServeContent(w, r, a.Name, time.Time{}, file)
}

func (s *Server) handleDeleteAttachment(w http.ResponseWriter, r *http.Request) {
	err := s.store.DeleteAttachment(r.Context(), r.PathValue("id"), attachmentScope(r))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, store.ErrAttachmentNotFound) {
			status = http.StatusNotFound
		}
		if errors.Is(err, store.ErrAttachmentBound) {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
