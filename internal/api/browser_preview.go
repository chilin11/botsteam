package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"botsteam/internal/browserhost"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// BrowserPreview navigates the run's real guest directly, even when the user is
// viewing another chat. A UI workspace_preview event is not a browser operation.
func (s *Server) serveBrowserPreview(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run, raw json.RawMessage) {
	var input struct {
		Path string `json:"path"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || s.allowedFile(run.Root, input.Path) != nil {
		writeError(w, 400, "BrowserPreview requires one allowed relative project path")
		return
	}
	project, err := s.store.GetProject(ctx, run.ProjectID)
	if err != nil || project == nil {
		writeError(w, 403, "run project is unavailable")
		return
	}
	if core.IsDirectorylessProject(project) || strings.TrimSpace(project.RootPath) == "" || strings.TrimSpace(run.Root) == "" {
		writeError(w, 400, store.ErrDirectoryRequired.Error()+" before using BrowserPreview")
		return
	}
	task, err := s.store.GetTask(ctx, run.TaskID)
	if err != nil || task == nil || task.ProjectID != run.ProjectID || task.AssignedEmployeeID != run.EmployeeID {
		writeError(w, 403, "run identity does not match its real task")
		return
	}
	scope, err := s.browserScope(ctx, project, task, "", run.EmployeeID)
	if err != nil {
		writeError(w, 403, "invalid Browser task scope")
		return
	}
	dir, err := os.OpenRoot(run.Root)
	if err != nil {
		writeError(w, 404, "project unavailable")
		return
	}
	info, err := dir.Stat(input.Path)
	dir.Close()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		writeError(w, 400, "preview requires an existing regular project file <=8 MiB")
		return
	}
	if !s.services.Browser.Available() {
		writeError(w, 503, browserhost.ErrUnavailable.Error())
		return
	}
	if err = s.services.Permissions.Ask(ctx, run, "browser_control", "Browser local preview", "Navigate this chat's Chromium guest to a validated, isolated project file. This runs the file's sandboxed scripts; it is not a visual test."); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	// This is the sole server-created exception to the app-origin block. The URL
	// authorizes only sandboxed /preview/ assets, never cookies, IPC or app APIs.
	inputURL := "http://" + r.Host + s.previewURL(run.ProjectID, input.Path)
	if _, err = s.services.Browser.Execute(ctx, scope, browserhost.Input{Action: "navigate", URL: inputURL}); err != nil {
		writeError(w, 502, "Browser local preview did not confirm navigation")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": input.Path, "status": "browser_navigated", "note": "The real Chromium guest navigated to this project file. Request Browser snapshot/screenshot next; navigation is not visual verification."})
}
