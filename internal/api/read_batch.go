package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/readbatch"
)

const readBatchResponseBudget = 64 * 1024

func (s *Server) invalidateReadCachePath(projectID, target, rootIdentity, relPath string) {
	s.toolStateMu.Lock()
	cache := s.readCache
	s.toolStateMu.Unlock()
	if cache == nil {
		return
	}
	cache.InvalidatePath(readbatch.WorkspaceKey{
		Project:      projectID,
		Target:       target,
		RootIdentity: rootIdentity,
	}, filepath.ToSlash(relPath))
}

func (s *Server) resolveLocalReadWorkspace(ctx context.Context, run permissions.Run) (string, uint64, *core.Project, error) {
	ctx = s.withRuntimeProject(ctx, run.ProjectID)
	p, err := s.runtimeProject(ctx, run.ProjectID)
	if err != nil || p == nil || core.IsDirectorylessProject(p) {
		return "", 0, nil, errWorkspaceRequired
	}
	if remoteProject(p) || permissions.IsRemoteRootKey(run.Root) {
		return "", 0, p, nil
	}
	if !filepath.IsAbs(p.RootPath) || !filepath.IsAbs(run.Root) {
		return "", 0, nil, errWorkspaceRequired
	}
	path := p.RootPath
	var bindingGen uint64
	if targetExec, ok := engine.PreparedExecution(run.Context); ok {
		if err := s.validateRunRoot(ctx, run); err != nil {
			return "", 0, nil, err
		}
		path = targetExec.Root
		if targetExec.Ref.Generation > 0 {
			bindingGen = uint64(targetExec.Ref.Generation)
		}
	}
	root, err := filepath.EvalSymlinks(path)
	if err != nil || root != run.Root {
		return "", 0, nil, errWorkspaceChanged
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return "", 0, nil, errWorkspaceUnavailable
	}
	return root, bindingGen, p, nil
}

var (
	errWorkspaceRequired    = fmt.Errorf("a live project folder is required")
	errWorkspaceChanged     = fmt.Errorf("project folder changed")
	errWorkspaceUnavailable = fmt.Errorf("project folder unavailable")
)

func (s *Server) annotateBatchConflicts(run permissions.Run, specs []readbatch.FileSpec, resp *readbatch.Response) {
	paths := make([]string, 0, len(specs))
	for i := range resp.Items {
		item := &resp.Items[i]
		item.WriteConflict = ""
		if i < len(specs) && item.Index == i && item.Path == specs[i].Path && item.Status == "ok" {
			paths = append(paths, item.Path)
		}
	}
	conflicts := s.services.Permissions.ReadConflicts(run, paths)
	if len(conflicts) == 0 {
		return
	}
	for i := range resp.Items {
		item := &resp.Items[i]
		if i < len(specs) && item.Index == i && item.Path == specs[i].Path && item.Status == "ok" {
			item.WriteConflict = conflicts[item.Path]
		}
	}
	// A hint must never displace file text or invalidate a continuation.
	bytes := resp.Bytes
	if resp.Recount(readBatchResponseBudget) != nil {
		for i := range resp.Items {
			resp.Items[i].WriteConflict = ""
		}
		resp.Bytes = bytes
	}
}

func (s *Server) serveReadBatch(ctx context.Context, w http.ResponseWriter, run permissions.Run, callID string, raw json.RawMessage) {
	if !run.AllowsTool("read_batch") || run.WorkspaceMissing != "" {
		writeError(w, 403, "read_batch requires an enabled files role and a workspace")
		return
	}
	var req struct {
		Files           []readbatch.FileSpec `json:"files"`
		Force           bool                 `json:"force"`
		RetainedCallIDs []string             `json:"-"`
	}
	if json.Unmarshal(raw, &req) != nil || len(req.Files) == 0 {
		writeError(w, 400, "invalid read_batch arguments")
		return
	}
	root, execGen, p, err := s.resolveLocalReadWorkspace(ctx, run)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if remoteProject(p) || permissions.IsRemoteRootKey(run.Root) {
		out, err := s.remoteReadBatch(ctx, run, readbatch.Request{Files: req.Files, Force: req.Force})
		if err != nil {
			remoteError(w, err)
			return
		}
		s.annotateBatchConflicts(run, req.Files, &out)
		writeJSON(w, 200, out)
		return
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		writeError(w, 409, "cannot open project root")
		return
	}
	defer rootDir.Close()

	reader := func(rel string) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		clean := filepath.ToSlash(filepath.Clean(rel))
		if s.allowedFile(root, clean) != nil {
			return nil, os.ErrPermission
		}
		// Sensitive files require explicit single-file approval, never implicit batch expansion.
		if permissions.ClassifyPath(clean) != permissions.PathNormal {
			return nil, os.ErrPermission
		}
		return readbatch.ReadRegular(rootDir, clean)
	}

	resp, err := readbatch.Execute(readbatch.Request{Files: req.Files, Force: req.Force}, reader, readBatchResponseBudget)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	// Record delivered slices in the Run-scoped in-memory version cache for P1-8.
	cache := s.ensureReadCache()
	permScope := runPermissionScope(run)
	for _, item := range resp.Items {
		if item.Status != "ok" {
			continue
		}
		k := readbatch.Key{
			WorkspaceKey: readbatch.WorkspaceKey{Project: run.ProjectID, Target: "local", RootIdentity: root},
			BindingGen:   execGen,
			Authority:    "local",
			PermScope:    permScope,
			RunID:        run.RunID,
			SessionID:    run.TaskID,
			Path:         item.Path,
		}
		cache.Record(k, item, callID)
	}
	s.annotateBatchConflicts(run, req.Files, &resp)
	writeJSON(w, 200, resp)
}

func (s *Server) serveReadVersionCheck(ctx context.Context, w http.ResponseWriter, run permissions.Run, raw json.RawMessage) {
	if !run.AllowsTool("read") || run.WorkspaceMissing != "" {
		writeError(w, 403, "read requires an enabled files role and a workspace")
		return
	}
	var req struct {
		Path            string            `json:"path"`
		Ranges          []readbatch.Range `json:"ranges,omitempty"`
		Force           bool              `json:"force,omitempty"`
		ContextGen      uint64            `json:"context_generation,omitempty"`
		RetainedCallIDs []string          `json:"retained_call_ids,omitempty"`
		CallID          string            `json:"call_id,omitempty"`
	}
	if json.Unmarshal(raw, &req) != nil || req.Path == "" {
		writeError(w, 400, "invalid read version request")
		return
	}
	root, execGen, p, err := s.resolveLocalReadWorkspace(ctx, run)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if remoteProject(p) || permissions.IsRemoteRootKey(run.Root) {
		writeError(w, 400, "use SSH tool endpoint for remote reads")
		return
	}
	clean := filepath.ToSlash(filepath.Clean(req.Path))
	if s.allowedFile(root, clean) != nil || permissions.ClassifyPath(clean) != permissions.PathNormal {
		writeError(w, 403, "allowed normal project file required")
		return
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		writeError(w, 409, "cannot open project root")
		return
	}
	defer rootDir.Close()
	resp, err := readbatch.Execute(readbatch.Request{
		Files: []readbatch.FileSpec{{Path: clean, Ranges: req.Ranges}},
		Force: req.Force,
	}, func(p string) ([]byte, error) {
		return readbatch.ReadRegular(rootDir, p)
	}, readBatchResponseBudget)
	if err != nil || len(resp.Items) != 1 {
		writeError(w, 400, "cannot evaluate read version")
		return
	}
	item := resp.Items[0]
	if item.Status != "ok" {
		writeJSON(w, 200, item)
		return
	}
	retained := make(map[string]bool, len(req.RetainedCallIDs))
	for _, id := range req.RetainedCallIDs {
		if id != "" {
			retained[id] = true
		}
	}
	k := readbatch.Key{
		WorkspaceKey: readbatch.WorkspaceKey{Project: run.ProjectID, Target: "local", RootIdentity: root},
		BindingGen:   execGen,
		Authority:    "local",
		PermScope:    runPermissionScope(run),
		RunID:        run.RunID,
		SessionID:    run.TaskID,
		ContextGen:   req.ContextGen,
		Path:         item.Path,
	}
	cache := s.ensureReadCache()
	evaluated := cache.Evaluate(k, item, retained, req.Force)
	if req.CallID != "" && (evaluated.Status == "ok" || evaluated.Status == "delta") {
		cache.Record(k, item, req.CallID)
	}
	writeJSON(w, 200, evaluated)
}
