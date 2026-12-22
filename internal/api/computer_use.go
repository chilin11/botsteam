package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"botsteam/internal/computeruse"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

// serveComputerUse asks the broker for every desktop observation/control call;
// persistent project grants apply, otherwise the user approves in the workbench.
func (s *Server) serveComputerUse(ctx context.Context, w http.ResponseWriter, run permissions.Run, name string, raw json.RawMessage) {
	if s.services.Computer == nil {
		writeError(w, 503, "Computer Use is not available in this build")
		return
	}
	if s.store != nil {
		project, err := s.runtimeProject(ctx, run.ProjectID)
		if err != nil || project == nil {
			writeError(w, 403, "run project is unavailable")
			return
		}
		if core.IsDirectorylessProject(project) || strings.TrimSpace(project.RootPath) == "" || strings.TrimSpace(run.Root) == "" {
			writeError(w, 400, store.ErrDirectoryRequired.Error()+" before using Computer Use")
			return
		}
	}
	if name == "computer_screenshot" {
		if err := s.services.Permissions.Ask(ctx, run, "computer_observe", "Screenshot of the main display", "Captures everything currently visible on screen, including other apps and notifications. The image is sent to this Bot's model."); err != nil {
			writeError(w, 403, err.Error())
			return
		}
		shot, err := s.services.Computer.Screenshot(ctx, run.RunID)
		if err != nil {
			s.desktopOperationError(ctx, w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"image_base64": base64.StdEncoding.EncodeToString(shot.Data), "mime_type": shot.MimeType,
			"width": shot.Width, "height": shot.Height, "screen_points_width": shot.ScreenWidth, "screen_points_height": shot.ScreenHeight,
			"accessibility_granted": shot.Accessibility,
			"note":                  fmt.Sprintf("Main display downscaled to %dx%d. computer_action coordinates use this image's pixel space (origin top-left).", shot.Width, shot.Height)})
		return
	}
	var action computeruse.Action
	if err := json.Unmarshal(raw, &action); err != nil {
		writeError(w, 400, "invalid computer_action input")
		return
	}
	summary, err := action.Describe()
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	granted := "allowed"
	if action.Action != "wait" {
		if granted, err = s.services.Permissions.AskStatus(ctx, run, "computer_control", summary, "Sends real mouse/keyboard input or opens an app under your macOS account; it can affect any foreground app. Not an OS sandbox."); err != nil {
			writeError(w, 403, err.Error())
			return
		}
	}
	// Nobody approved this exact action under a standing grant: live user input wins.
	result, err := s.services.Computer.Act(ctx, run.RunID, action, computeruse.ActOptions{YieldToUser: granted != "allowed"})
	if err != nil {
		s.desktopOperationError(ctx, w, err)
		return
	}
	writeJSON(w, 200, result)
}
