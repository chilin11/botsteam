package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"botsteam/internal/codeindex"
	"botsteam/internal/gitref"
	"botsteam/internal/patch"
	"botsteam/internal/permissions"
	"botsteam/internal/readbatch"
	"botsteam/internal/remotessh"
)

func (s *Server) boundRemoteTools(ctx context.Context, run permissions.Run) (*remotessh.ToolRun, *remoteToolBinding, string, error) {
	project, io, err := s.sshRuntimeTarget(ctx, run)
	if err != nil {
		return nil, nil, "", err
	}
	defer io.Close()
	svc := s.services.Remote
	svc.mu.RLock()
	binding := svc.localTools[run.RunID]
	svc.mu.RUnlock()
	if binding == nil {
		return nil, nil, "", errors.New("SSH tool run no longer bound")
	}
	tools := binding.current()
	if tools == nil || tools.Offline() {
		return nil, nil, "", remotessh.ErrOffline
	}
	_, status := tools.CredentialTarget()
	if status.ID != io.Ref().AuthorityID {
		return nil, nil, "", errors.New("SSH tool session changed; no replay")
	}
	return tools, binding, project.Workspace.CanonicalRoot, nil
}

func (s *Server) remoteReadBatch(ctx context.Context, run permissions.Run, req readbatch.Request) (readbatch.Response, error) {
	tools, binding, _, err := s.boundRemoteTools(ctx, run)
	if err != nil {
		return readbatch.Response{}, err
	}
	if tools != binding.current() || tools.Offline() {
		return readbatch.Response{}, remotessh.ErrOffline
	}
	return tools.ReadBatch(ctx, req)
}

func (s *Server) remoteCodeContext(ctx context.Context, run permissions.Run, req codeindex.ContextRequest) (codeindex.ContextResponse, error) {
	tools, binding, _, err := s.boundRemoteTools(ctx, run)
	if err != nil {
		return codeindex.ContextResponse{}, err
	}
	if tools != binding.current() || tools.Offline() {
		return codeindex.ContextResponse{}, remotessh.ErrOffline
	}
	return tools.CodeContext(ctx, req)
}

func (s *Server) remoteTestImpact(ctx context.Context, run permissions.Run, req codeindex.ImpactRequest) (codeindex.ImpactResponse, error) {
	tools, binding, _, err := s.boundRemoteTools(ctx, run)
	if err != nil {
		return codeindex.ImpactResponse{}, err
	}
	if tools != binding.current() || tools.Offline() {
		return codeindex.ImpactResponse{}, remotessh.ErrOffline
	}
	return tools.TestImpact(ctx, req)
}

func (s *Server) remoteGitInspect(ctx context.Context, run permissions.Run, opts gitref.InspectOptions) (gitref.InspectResult, error) {
	tools, binding, _, err := s.boundRemoteTools(ctx, run)
	if err != nil {
		return gitref.InspectResult{}, err
	}
	if tools != binding.current() || tools.Offline() {
		return gitref.InspectResult{}, remotessh.ErrOffline
	}
	return tools.GitInspect(ctx, opts)
}

func (s *Server) remoteApplyPatch(ctx context.Context, run permissions.Run, text string, expected []patch.ExpectedVersion) (remotessh.PatchResult, error) {
	parsed, err := patch.Parse(text, expected)
	if err != nil {
		return remotessh.PatchResult{}, err
	}
	paths := parsed.Paths()
	if len(paths) == 0 || len(paths) > 8 {
		return remotessh.PatchResult{}, errors.New("apply_patch supports 1–8 files")
	}
	for _, p := range paths {
		if _, err := remoteRelative(p, false); err != nil {
			return remotessh.PatchResult{}, err
		}
		if permissions.ClassifyPath(p) != permissions.PathNormal {
			return remotessh.PatchResult{}, errors.New("apply_patch only allows normal project files")
		}
	}
	tools, binding, remoteRoot, err := s.boundRemoteTools(ctx, run)
	if err != nil {
		return remotessh.PatchResult{}, err
	}
	batch, err := s.services.Permissions.BeginFiles(ctx, run, paths)
	if err != nil {
		return remotessh.PatchResult{}, err
	}
	var applied []string
	defer func() {
		batch.Release(applied)
	}()
	desc := fmt.Sprintf("Apply remote SSH multi-file patch to %d file(s): %s", len(paths), strings.Join(paths, ", "))
	if err := s.services.Permissions.Ask(ctx, run, "file_write", remoteResource(remoteRoot, paths[0]), permissions.SafeText(desc, 512)); err != nil {
		return remotessh.PatchResult{}, err
	}
	// Revalidate session/epoch after approval; never replay on changed session.
	if tools != binding.current() || tools.Offline() {
		return remotessh.PatchResult{}, remotessh.ErrOffline
	}
	res, err := tools.ApplyPatch(ctx, text, expected)
	if err == nil {
		applied = res.ChangedPaths
	}
	return res, err
}
