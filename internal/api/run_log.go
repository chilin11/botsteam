package api

import (
	"context"
	"net/http"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/runlog"
)

func logOwner(run permissions.Run, task *core.Task) runlog.Owner {
	return runlog.Owner{RunID: run.RunID, ProjectID: run.ProjectID, ConversationID: task.ConversationID, EmployeeID: run.EmployeeID, TaskID: run.TaskID}
}

// Never project a stored pointer via a workbench request or a later Run's wait.
func modelCommandLog(logs *runlog.Manager, scope runlog.Owner, run permissions.Run, result engine.CommandJobResult) (runlog.Report, bool) {
	if logs != nil && run.Context != nil && run.Context.Err() == nil && run.AllowsTool("read") && run.AllowsPermission("file_read") {
		if report, ok := logs.Report(scope, result.JobID); ok {
			return report, true
		}
	}
	if result.ModelReport != nil {
		r := *result.ModelReport
		r.LogRef = ""
		r.Complete = false
		return r, true
	}
	return runlog.Report{}, false
}

type runLogArgs struct {
	Path    string `json:"path"`
	Glob    string `json:"glob"`
	Context int    `json:"context"`
	runlog.Query
}

func (args runLogArgs) validFilters(w http.ResponseWriter) bool {
	if args.Glob != "" || args.Context != 0 {
		writeArgumentFailure(w, &argumentFailure{Code: "filters_only_for_files", Fields: []string{"glob", "context"}})
		return false
	}
	return true
}

// ServeRuntimeRunLog is for the authenticated local runtime dispatcher only.
// A handle is not a path and is never passed through ordinary file resolution.
func (s *Server) ServeRuntimeRunLog(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run) {
	var req struct {
		Name   string     `json:"name"`
		CallID string     `json:"call_id"`
		Args   runLogArgs `json:"args"`
	}
	if !decodeToolEnvelope(w, r, &req) || !req.Args.validFilters(w) {
		return
	}
	deny := func() { writeError(w, http.StatusForbidden, "run log unavailable") }
	live := func() bool {
		if s.services.Permissions == nil {
			return false
		}
		current, err := s.services.Permissions.Lookup(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		return err == nil && current.RunID == run.RunID && current.TaskID == run.TaskID && current.ProjectID == run.ProjectID && current.EmployeeID == run.EmployeeID && current.BindingRevision == run.BindingRevision && current.Root == run.Root && current.AllowsTool(req.Name) && current.AllowsPermission("file_read")
	}
	if !live() || (req.Name != "read" && req.Name != "grep") || !run.AllowsTool(req.Name) || !run.AllowsPermission("file_read") ||
		req.CallID == "" || len(req.CallID) > 256 || strings.ContainsRune(req.CallID, 0) || !strings.HasPrefix(req.Args.Path, runlog.Prefix) ||
		run.Context == nil || run.Context.Err() != nil || run.WorkspaceMissing != "" || permissions.IsRemoteRootKey(run.Root) || s.validateRunRoot(ctx, run) != nil {
		deny()
		return
	}
	task, err := s.store.GetTaskIdentity(ctx, run.TaskID)
	if err != nil || task == nil || task.ProjectID != run.ProjectID || task.AssignedEmployeeID != run.EmployeeID {
		deny()
		return
	}
	logs := s.engine.CommandJobs().RunLogManager(s.services.DataDir)
	if logs == nil {
		deny()
		return
	}
	owner := logOwner(run, task)
	jobID := logs.Origin(owner, req.Args.Path)
	if jobID == "" {
		deny()
		return
	}
	active, err := s.store.CommandLogActive(ctx, jobID, run.TaskID, run.RunID, run.ProjectID, run.EmployeeID, task.ConversationID, run.BindingRevision)
	if err != nil || !active {
		deny()
		return
	}
	var page runlog.Page
	if req.Name == "read" {
		page, err = logs.ReadLines(ctx, owner, req.Args.Path, req.Args.Offset, req.Args.Limit)
	} else {
		page, err = logs.Grep(ctx, owner, req.Args.Path, req.Args.Query)
	}
	if err != nil || run.Context.Err() != nil || ctx.Err() != nil || !live() || logs.Origin(owner, req.Args.Path) != jobID {
		deny()
		return
	}
	writeJSON(w, http.StatusOK, page)
}
