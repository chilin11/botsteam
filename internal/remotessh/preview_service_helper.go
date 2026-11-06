package remotessh

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"time"
)

// previewService handles service_start/stop/status for one resolved workspace.
// The command runs as the SSH account in the workspace root with the user's
// login toolchain, like an approved Shell, but it is started only by an
// explicit UI action and is bounded by this connection.
func (s *helperServer) previewService(ctx context.Context, kind string, body json.RawMessage) (json.RawMessage, error) {
	var req PreviewServiceRequest
	if err := decode(body, &req); err != nil {
		return nil, err
	}
	w, err := s.workspace(req.Workspace)
	if err != nil {
		return nil, err
	}
	key := w.ref.RootIdentity
	switch kind {
	case "service_status":
		return marshal(s.services.Status(key))
	case "service_stop":
		stop, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		st, err := s.services.Stop(stop, key)
		if err != nil {
			return nil, err
		}
		return marshal(st)
	}
	if err := ValidatePreviewService(req.Command, req.Port); err != nil {
		return nil, err
	}
	st, err := s.services.Start(key, func() (*PreviewProcess, error) {
		// Re-open and compare the native root before starting, as Shell does.
		check, err := OpenFileWorkspace(w.ref.CanonicalRoot, s.private)
		if err != nil {
			return nil, err
		}
		identity := check.ref.RootIdentity
		check.Close()
		if identity != key {
			return nil, ErrEscape
		}
		extra := map[string]string{}
		if req.Port > 0 {
			extra["PORT"] = strconv.Itoa(req.Port)
		}
		return StartPreviewProcess(w.ref.CanonicalRoot, req.Command, req.Port, runEnv(os.TempDir(), extra))
	})
	if err != nil {
		return nil, err
	}
	return marshal(st)
}
