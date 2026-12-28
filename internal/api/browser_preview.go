package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"

	"botsteam/internal/browserhost"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// BrowserPreview navigates the run's real guest directly, even when the user is
// viewing another chat. A UI workspace_preview event is not a browser operation.
func (s *Server) serveBrowserPreview(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run, raw json.RawMessage) {
	host := r.Host
	if s.services.AppBaseURL != "" {
		host = appBrowserHost(s.services.AppBaseURL)
		if host == "" {
			writeError(w, 503, "BrowserPreview requires the local desktop origin")
			return
		}
	}
	result, err := s.executeBrowserPreview(ctx, run, raw, host)
	if err != nil {
		writeError(w, browserStatus(err), err.Error())
		return
	}
	writeJSON(w, 200, result)
}

// executeBrowserPreview is shared by Pi's tool route and the ACP Browser
// endpoint. appHost is the BotsTeam origin whose /preview/ the guest may load.
func (s *Server) executeBrowserPreview(ctx context.Context, run permissions.Run, raw json.RawMessage, appHost string) (map[string]any, error) {
	var input struct {
		Path string `json:"path"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || s.allowedFile(run.Root, input.Path) != nil || permissions.ClassifyPath(input.Path) != permissions.PathNormal {
		return nil, browserFail(400, "BrowserPreview requires one allowed relative project path")
	}
	project, err := s.runtimeProject(ctx, run.ProjectID)
	if err != nil || project == nil {
		return nil, browserFail(403, "run project is unavailable")
	}
	if core.IsDirectorylessProject(project) || strings.TrimSpace(project.RootPath) == "" || strings.TrimSpace(run.Root) == "" {
		return nil, browserFail(400, store.ErrDirectoryRequired.Error()+" before using BrowserPreview")
	}
	scope, err := s.runBrowserScope(ctx, project, run)
	if err != nil {
		return nil, browserFail(403, "invalid Browser task scope")
	}
	dir, err := os.OpenRoot(run.Root)
	if err != nil {
		return nil, browserFail(404, "project unavailable")
	}
	info, err := dir.Stat(input.Path)
	dir.Close()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return nil, browserFail(400, "preview requires an existing regular project file <=8 MiB")
	}
	if !s.services.Browser.Available() {
		return nil, browserFail(503, browserhost.ErrUnavailable.Error())
	}
	if err = s.services.Permissions.Ask(ctx, run, "browser_control", "Browser local preview", "Navigate this chat's Chromium guest to a validated, isolated project file. This runs the file's sandboxed scripts; it is not a visual test."); err != nil {
		return nil, browserFail(403, err.Error())
	}
	// This is the sole server-created exception to the app-origin block. The URL
	// authorizes only sandboxed /preview/ assets, never cookies, IPC or app APIs.
	link := s.previewURL(run.ProjectID, input.Path)
	if target, ok := engine.PreparedExecution(run.Context); ok {
		if err := s.validateRunRoot(ctx, run); err != nil {
			return nil, browserFail(403, err.Error())
		}
		link = s.previewCapability(target, input.Path, run.RunID)
	}
	inputURL := "http://" + appHost + link
	result, err := s.services.Browser.Execute(ctx, scope, browserhost.Input{Action: "navigate", URL: inputURL})
	if err != nil {
		// Never echo the capability URL, raw host messages or page data.
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return nil, browserFail(504, "BrowserPreview navigation timed out; completion unknown")
		case errors.Is(err, context.Canceled):
			return nil, browserFail(504, "BrowserPreview navigation canceled; completion unknown")
		case errors.Is(err, browserhost.ErrUnavailable):
			return nil, browserFail(503, "BrowserPreview dispatch: "+browserhost.ErrUnavailable.Error())
		case errors.Is(err, browserhost.ErrBusy):
			return nil, browserFail(503, "BrowserPreview dispatch: "+browserhost.ErrBusy.Error())
		case errors.Is(err, browserhost.ErrHost):
			return nil, browserFail(502, "BrowserPreview navigation: "+browserhost.ErrHost.Error())
		default:
			return nil, browserFail(502, "BrowserPreview navigation unconfirmed: invalid command or host response")
		}
	}
	var confirmation struct {
		OK     bool   `json:"ok"`
		Action string `json:"action"`
	}
	if json.Unmarshal(result, &confirmation) != nil || !confirmation.OK || confirmation.Action != "navigate" {
		return nil, browserFail(502, "BrowserPreview navigation unconfirmed: missing successful navigation acknowledgement")
	}
	return map[string]any{"ok": true, "path": input.Path, "status": "browser_navigated", "note": "The real Chromium guest navigated to this project file. Request Browser snapshot/screenshot next; navigation is not visual verification."}, nil
}
