package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/process"
	"botsteam/internal/runlog"
	"botsteam/internal/store"
)

// RegisterCommandJobRoutes installs workbench routes behind ServeHTTP's
// existing login/CSRF middleware. Runtime-token requests never use this mux.
func (s *Server) RegisterCommandJobRoutes() {
	s.mux.HandleFunc("GET /api/tasks/{id}/command-jobs/{job_id}", s.handleCommandJob)
	s.mux.HandleFunc("POST /api/tasks/{id}/command-jobs/{job_id}/wait", s.handleCommandJob)
	s.mux.HandleFunc("POST /api/tasks/{id}/command-jobs/{job_id}/stop", s.handleCommandJob)
	s.mux.HandleFunc("PATCH /api/tasks/{id}/command-jobs/{job_id}", s.handleCommandJob)
	s.mux.HandleFunc("POST /api/tasks/{id}/command-jobs/{job_id}/acknowledge-cleanup", s.handleAcknowledgeCommandJobCleanup)
	s.mux.HandleFunc("GET /api/projects/{id}/command-jobs/unconfirmed", s.handleCommandJobsAwaitingCleanup)
}

func (s *Server) handleCommandJobsAwaitingCleanup(w http.ResponseWriter, r *http.Request) {
	ctx, projectID := r.Context(), r.PathValue("id")
	project, err := s.store.GetProject(ctx, projectID)
	if err != nil {
		writeError(w, 500, "project unavailable")
		return
	}
	if project == nil {
		writeError(w, 404, "project not found")
		return
	}
	jobs, err := s.store.CommandJobsAwaitingCleanup(ctx, projectID)
	if err != nil {
		writeError(w, 500, "command cleanup state unavailable")
		return
	}
	writeJSON(w, 200, jobs)
}

func (s *Server) handleAcknowledgeCommandJobCleanup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Verified bool  `json:"verified_externally"`
		Revision int64 `json:"expected_revision"`
	}
	if !decodeToolEnvelope(w, r, &req) {
		return
	}
	if !req.Verified || req.Revision <= 0 {
		writeError(w, 400, "explicit external process-tree verification and expected_revision required")
		return
	}
	ctx := r.Context()
	taskID, jobID := r.PathValue("id"), r.PathValue("job_id")
	if _, err := s.store.CommandJobForTask(ctx, taskID, jobID); err != nil {
		writeCommandJobResult(w, engine.CommandJobResult{}, err)
		return
	}
	result, err := s.engine.AcknowledgeCommandJobCleanup(ctx, taskID, jobID, req.Revision)
	writeCommandJobResult(w, result, err)
}

type commandJobArguments struct {
	JobID     string `json:"job_id"`
	TimeoutMS int    `json:"timeout_ms"`
}

func boundedCommandWait(ms int) (time.Duration, bool) {
	if ms < 0 || ms > int(engine.CommandMaxWait/time.Millisecond) {
		return 0, false
	}
	return time.Duration(ms) * time.Millisecond, true
}

func (s *Server) handleCommandJob(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	job, err := s.store.CommandJobForTask(ctx, r.PathValue("id"), r.PathValue("job_id"))
	if err != nil {
		writeCommandJobResult(w, engine.CommandJobResult{}, err)
		return
	}
	jobs := s.engine.CommandJobs()
	var result engine.CommandJobResult
	switch {
	case r.Method == http.MethodPatch:
		var req struct {
			Enabled  *bool `json:"notifyOnExit"`
			Revision int64 `json:"expected_revision"`
		}
		if !decodeToolEnvelope(w, r, &req) {
			return
		}
		if req.Enabled == nil || req.Revision <= 0 {
			writeError(w, 400, "explicit notifyOnExit and expected_revision required")
			return
		}
		result, err = jobs.SetNotifyOnExit(ctx, job.ID, job.Owner, req.Revision, *req.Enabled)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/stop"):
		result, err = jobs.Stop(ctx, job.ID, job.Owner)
	case r.Method == http.MethodPost:
		var req struct {
			TimeoutMS int `json:"timeout_ms"`
		}
		if !decodeToolEnvelope(w, r, &req) {
			return
		}
		wait, ok := boundedCommandWait(req.TimeoutMS)
		if !ok {
			writeError(w, 400, "invalid wait duration")
			return
		}
		result, err = jobs.Wait(ctx, job.ID, job.Owner, wait)
	default:
		result, err = jobs.Wait(ctx, job.ID, job.Owner, 0)
	}
	writeCommandJobResult(w, result, err)
}

// ServeRuntimeCommandJob must be called by the authenticated Pi runtime
// dispatcher with its joined request/Run context. Never register it on the
// public mux. cmd/name/args cannot choose identity, a launcher or isolation.
func (s *Server) ServeRuntimeCommandJob(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run) {
	var req struct {
		Name   string          `json:"name"`
		CallID string          `json:"call_id"`
		Args   json.RawMessage `json:"args"`
	}
	if !decodeToolEnvelope(w, r, &req) {
		return
	}
	if !run.AllowsTool(req.Name) {
		writeError(w, 403, "Shell tool is not enabled for this Run")
		return
	}
	if !engine.LocalBashCommandJobsAvailable() || run.WorkspaceMissing != "" || permissions.IsRemoteRootKey(run.Root) {
		writeCommandJobResult(w, engine.CommandJobResult{}, engine.ErrCommandJobUnsupported)
		return
	}
	ctx = s.withRuntimeProject(ctx, run.ProjectID)
	project, err := s.runtimeProject(ctx, run.ProjectID)
	if err != nil || project == nil || remoteProject(project) || core.IsDirectorylessProject(project) {
		writeCommandJobResult(w, engine.CommandJobResult{}, engine.ErrCommandJobUnsupported)
		return
	}
	task, err := s.store.GetTask(ctx, run.TaskID)
	if err != nil || task == nil || task.ProjectID != run.ProjectID || task.AssignedEmployeeID != run.EmployeeID {
		writeCommandJobResult(w, engine.CommandJobResult{}, store.ErrCommandJobNotFound)
		return
	}
	owner := store.CommandJobOwner{ProjectID: run.ProjectID, EmployeeID: run.EmployeeID,
		SessionKey: engine.CommandJobSessionKey(task, project, run.EmployeeID)}
	if target, ok := engine.PreparedExecution(run.Context); ok {
		owner.SessionKey = managedServiceKey(target.Ref.BindingID, target.Ref.Generation) + ":" + owner.SessionKey
	}
	jobs := s.engine.CommandJobs()
	logs := jobs.RunLogManager(s.services.DataDir)
	scope := logOwner(run, task)
	var logRun *runlog.Run
	var result engine.CommandJobResult
	switch req.Name {
	case "bash":
		if s.services.Permissions == nil {
			writeError(w, 403, "Shell is not enabled")
			return
		}
		if req.CallID == "" || len(req.CallID) > 256 || strings.ContainsRune(req.CallID, 0) || len(req.Args) > 128<<10 {
			writeError(w, 400, "invalid Bash request")
			return
		}
		if !normalizeToolRequest(w, "bash", &req.Args) {
			return
		}
		var args struct {
			Command string `json:"command"`
			Timeout *int   `json:"timeout"`
			Sudo    bool   `json:"sudo"`
		}
		if json.Unmarshal(req.Args, &args) != nil || strings.TrimSpace(args.Command) == "" || strings.ContainsRune(args.Command, 0) || args.Sudo ||
			(args.Timeout != nil && (*args.Timeout < 1 || *args.Timeout > int(engine.CommandMaxTimeout/time.Second))) {
			writeError(w, 400, "invalid local Bash arguments")
			return
		}
		// Refuse before approval: the user should not be asked to run a command
		// whose detached part would be killed (or escape) when the call returns.
		if guidance := engine.LocalBashDetachGuidance(args.Command); guidance != "" {
			writeError(w, 400, guidance)
			return
		}
		if !commandRootAvailable(run.Root) {
			writeError(w, 403, "project directory changed or is unavailable")
			return
		}
		capability, resource, reason, authErr := s.builtinPermissionContext(ctx, run, "bash", req.Args)
		if authErr != nil {
			writeError(w, 403, "Bash permission unavailable")
			return
		}
		if authErr = s.services.Permissions.Ask(ctx, run, capability, resource, reason); authErr != nil {
			writeError(w, 403, "Bash permission denied")
			return
		}
		if !commandRootAvailable(run.Root) {
			writeError(w, 403, "project directory changed or is unavailable")
			return
		}
		if err = s.validateRunRoot(ctx, run); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		timeout := engine.CommandDefaultTimeout
		if args.Timeout != nil {
			timeout = time.Duration(*args.Timeout) * time.Second
		}
		if logs != nil && run.AllowsTool("read") && run.AllowsPermission("file_read") {
			logRun = logs.Register(run.Context, scope)
		}
		result, err = jobs.RunBash(ctx, engine.CommandBash{LogRun: logRun, Owner: owner, TaskID: run.TaskID, RunID: run.RunID,
			ToolCallID: req.CallID, BindingRevision: run.BindingRevision, Root: run.Root, Command: args.Command, Timeout: timeout})
	case "task_wait", "task_stop":
		var args commandJobArguments
		var values map[string]json.RawMessage
		if json.Unmarshal(req.Args, &values) != nil || json.Unmarshal(req.Args, &args) != nil || args.JobID == "" || len(args.JobID) > 128 {
			writeError(w, 400, "invalid command job arguments")
			return
		}
		for key, value := range values {
			if string(value) == "null" || (key != "job_id" && (key != "timeout_ms" || req.Name != "task_wait")) {
				writeError(w, 400, "invalid command job arguments")
				return
			}
		}
		if req.Name == "task_stop" {
			result, err = jobs.Stop(ctx, args.JobID, owner)
		} else if wait, ok := boundedCommandWait(args.TimeoutMS); ok {
			result, err = jobs.Wait(ctx, args.JobID, owner, wait)
		} else {
			writeError(w, 400, "invalid wait duration")
			return
		}
	default:
		writeError(w, 400, "unsupported command job tool")
		return
	}
	if err == nil && result.State != "running" {
		if report, ok := modelCommandLog(logs, scope, run, result); ok {
			result.Output, result.Truncated = report.Output, report.Truncated
			writeJSON(w, 200, struct {
				engine.CommandJobResult
				LogRef     string `json:"log_ref,omitempty"`
				TotalLines int    `json:"total_lines"`
				Bytes      int    `json:"bytes"`
				Complete   bool   `json:"complete"`
				Redacted   bool   `json:"redacted"`
			}{result, report.LogRef, report.TotalLines, report.Bytes, report.Complete, report.Redacted})
			return
		}
	}
	writeCommandJobResult(w, result, err)
}

func commandRootAvailable(root string) bool {
	if !filepath.IsAbs(root) {
		return false
	}
	info, err := os.Lstat(root)
	return err == nil && info.IsDir()
}

func writeCommandJobResult(w http.ResponseWriter, result engine.CommandJobResult, err error) {
	if err == nil {
		writeJSON(w, 200, result)
		return
	}
	status, code := 500, "command_job_unavailable"
	switch {
	case errors.Is(err, store.ErrCommandJobNotFound):
		status, code = 404, "job_not_found"
	case errors.Is(err, store.ErrCommandJobConflict):
		status, code = 409, "job_state_changed"
	case errors.Is(err, engine.ErrCommandNotifyDisabled):
		status, code = 422, "notify_on_exit_unavailable"
	case errors.Is(err, engine.ErrCommandJobUnsupported):
		status, code = 422, "command_jobs_unsupported"
	case errors.Is(err, engine.ErrCommandJobCapacity):
		status, code = 503, "command_job_capacity"
	case errors.Is(err, process.ErrCleanupUnknown):
		status, code = 503, "cleanup_unconfirmed"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		status, code = 408, "observation_cancelled"
	}
	writeJSON(w, status, map[string]string{"error": code, "code": code})
}
