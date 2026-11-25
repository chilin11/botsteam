package api

import (
	"context"
	"errors"
	"net/http"

	"botsteam/internal/computeruse"
)

// Local settings only (serveRemote rejects the whole namespace). This route
// cannot capture images, inject input, or change a project's broker policy.
func (s *Server) computerPermissions(w http.ResponseWriter, r *http.Request) {
	driver := s.services.Computer
	if driver == nil {
		writeError(w, 503, "Computer Use driver is unavailable")
		return
	}
	var state computeruse.Status
	var err error
	if r.Method == http.MethodPost {
		var req struct {
			Kind string `json:"kind"`
		}
		if decode(r, &req) != nil || (req.Kind != "screen" && req.Kind != "accessibility") {
			writeError(w, 400, "permission kind must be screen or accessibility")
			return
		}
		state, err = driver.RequestPermission(r.Context(), req.Kind)
	} else {
		state, err = driver.Status(r.Context())
	}
	if err != nil {
		writeError(w, 503, err.Error())
		return
	}
	writeJSON(w, 200, state)
}

// This is called only after the role, workspace and broker checks. Returning
// an error even on a new grant is intentional: the consent UI changed focus.
func (s *Server) desktopOperationError(ctx context.Context, w http.ResponseWriter, opErr error) {
	kind := "screen"
	switch {
	case errors.Is(opErr, computeruse.ErrScreenCapture):
	case errors.Is(opErr, computeruse.ErrAccessibility):
		kind = "accessibility"
	default:
		writeError(w, 400, opErr.Error())
		return
	}
	state, err := s.services.Computer.RequestPermissionOnce(ctx, kind)
	if err != nil {
		writeError(w, 503, opErr.Error()+". Could not complete the permission request: "+err.Error()+". Check Computer Use in the local permission settings.")
		return
	}
	if (kind == "screen" && state.ScreenRecording) || (kind == "accessibility" && state.Accessibility) {
		writeError(w, 409, "macOS permission is now granted; the original operation was not performed. Re-observe the target before continuing.")
		return
	}
	writeError(w, 403, opErr.Error()+". Stop and ask the user to check Computer Use in the local permission settings; do not retry input.")
}
