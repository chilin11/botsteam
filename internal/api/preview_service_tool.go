package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
)

// previewToolOutputBytes keeps a status reply small; the service keeps 32 KiB.
const previewToolOutputBytes = 4 << 10

// serveRuntimePreviewService lets a Bot drive the same per-project preview
// service the user controls in the Browser panel. Each start is approved once
// by the user (no project grant applies) because the process outlives the Run.
func (s *Server) serveRuntimePreviewService(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run, callID string, raw json.RawMessage) {
	var args struct {
		Action  string `json:"action"`
		Command string `json:"command"`
		Port    int    `json:"port"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&args) != nil {
		writeError(w, 400, "invalid preview_service arguments; use action status, start (command, port) or stop")
		return
	}
	switch args.Action {
	case "status", "stop":
		if args.Command != "" || args.Port != 0 {
			writeError(w, 400, "command and port apply only to action start")
			return
		}
	case "start":
		if err := remotessh.ValidatePreviewService(args.Command, args.Port); err != nil || args.Port == 0 {
			writeError(w, 400, "start requires command (at most 4096 bytes) and port 1-65535; the command should listen on $PORT at 127.0.0.1")
			return
		}
		if engine.LocalBashDetachGuidance(args.Command) != "" {
			writeError(w, 400, "Run the server in the foreground of the command, without &, nohup, setsid or disown; the preview service keeps it running and stops its whole process group.")
			return
		}
	default:
		writeError(w, 400, "action must be status, start or stop")
		return
	}
	project, err := s.runtimeProject(ctx, run.ProjectID)
	if err != nil || project == nil {
		writeError(w, 403, "run project is unavailable")
		return
	}
	if remoteProject(project) {
		writeError(w, 403, "preview_service is unavailable for SSH workspaces; start a 127.0.0.1 server with the SSH shell instead")
		return
	}
	r = r.Clone(ctx)
	r.URL.RawQuery = ""
	if target, ok := engine.PreparedExecution(run.Context); ok {
		selector := workspaceSelector{ConversationID: target.ConversationID, BindingID: target.Ref.BindingID, Generation: target.Ref.Generation, SelectionRevision: target.Ref.SelectionRevision}
		if err := selector.attach(r); err != nil {
			writeError(w, 409, err.Error())
			return
		}
	}
	switch args.Action {
	case "start":
		current, _, err := s.previewService(ctx, r, run.ProjectID, "status", "", 0)
		if err == nil && current.Running {
			reply := previewToolStatus(current)
			reply["error"] = remotessh.ErrPreviewServiceRunning.Error() + "; reuse it if it is the server you need, or stop it only if you started it or the user agreed"
			writeJSON(w, 409, reply)
			return
		}
		root, rootErr := s.viewRoot(r, run.ProjectID)
		if rootErr != nil {
			writeError(w, 400, rootErr.Error())
			return
		}
		reason := fmt.Sprintf("Starts this project's preview service in %s with PORT=%d. It keeps running after this task until stopped in the Browser panel's Preview service or the app quits. Runs as your OS account; not a sandbox.", root, args.Port)
		if err = s.services.Permissions.AskOnce(ctx, run, callID, "shell", permissions.SafeText(strings.TrimSpace(args.Command), 4096), reason); err != nil {
			writeError(w, 403, err.Error())
			return
		}
	case "stop":
		current, _, err := s.previewService(ctx, r, run.ProjectID, "status", "", 0)
		if err != nil {
			previewServiceError(w, err, false)
			return
		}
		if !current.Running {
			writeJSON(w, 200, previewToolStatus(current))
			return
		}
		if err = s.services.Permissions.Ask(ctx, run, "shell", "Stop preview service: "+permissions.SafeText(current.Command, 4000), "Stops this project's preview service and its whole process group; the user or another Bot may be using it."); err != nil {
			writeError(w, 403, err.Error())
			return
		}
	}
	if err := s.validateRunRoot(ctx, run); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	st, _, err := s.previewService(ctx, r, run.ProjectID, args.Action, args.Command, args.Port)
	if err != nil {
		if errors.Is(err, remotessh.ErrPreviewServiceRunning) {
			reply := previewToolStatus(st)
			reply["error"] = err.Error()
			writeJSON(w, 409, reply)
			return
		}
		previewServiceError(w, err, false)
		return
	}
	writeJSON(w, 200, previewToolStatus(st))
}

func previewToolStatus(st remotessh.PreviewServiceStatus) map[string]any {
	output := st.Output
	truncated := st.OutputTruncated
	if len(output) > previewToolOutputBytes {
		cut := len(output) - previewToolOutputBytes
		for cut < len(output) && output[cut]&0xC0 == 0x80 {
			cut++
		}
		output, truncated = output[cut:], true
	}
	reply := map[string]any{"running": st.Running, "output": output, "output_truncated": truncated}
	if st.Command != "" {
		reply["command"], reply["started_at"] = st.Command, st.StartedAt
	}
	if st.Port > 0 {
		reply["port"] = st.Port
	}
	switch {
	case st.Running && st.Port > 0:
		reply["url"] = fmt.Sprintf("http://127.0.0.1:%d/", st.Port)
		reply["note"] = "Process is running; readiness is not verified. Check output, then Browser navigate to url. Stop it when done unless the user wants it kept."
	case st.Running:
		reply["note"] = "Process is running; readiness is not verified."
	case st.Command != "":
		reply["exit_code"], reply["stopped"], reply["cleanup"] = st.ExitCode, st.Stopped, st.Cleanup
	}
	return reply
}
