package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/codeindex"
	"botsteam/internal/gitref"
	"botsteam/internal/patch"
	"botsteam/internal/permissions"
	"botsteam/internal/readbatch"
)

const (
	readBatchV1   = "read_batch_v1"
	codeContextV1 = "code_context_v1"
	testImpactV1  = "test_impact_v1"
	gitInspectV1  = "git_inspect_v1"
	applyPatchV1  = "apply_patch_v1"
)

type remoteToolEnvelope struct {
	Nonce     string          `json:"nonce"`
	Workspace WorkspaceRef    `json:"workspace"`
	Payload   json.RawMessage `json:"payload"`
}

type PatchFileReceipt struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	MoveTo string `json:"move_to,omitempty"`
	Error  string `json:"error,omitempty"`
}

type PatchResult struct {
	Status       string             `json:"status"`
	Applied      []PatchFileReceipt `json:"applied"`
	Failed       []PatchFileReceipt `json:"failed,omitempty"`
	NotAttempted []PatchFileReceipt `json:"not_attempted,omitempty"`
	ChangedPaths []string           `json:"changed_paths,omitempty"`
	RecheckPath  string             `json:"recheck_path,omitempty"`
	RecheckPaths []string           `json:"recheck_paths,omitempty"`
	Error        string             `json:"error,omitempty"`
}

func (s *helperServer) handleEfficiencyTool(ctx context.Context, f frame) (json.RawMessage, error) {
	var env remoteToolEnvelope
	if err := decodeToolRequest(f.Body, &env); err != nil {
		return nil, err
	}
	if f.Run == "" || env.Nonce == "" || f.Epoch != s.epoch {
		return nil, ErrOffline
	}
	s.mu.Lock()
	run := s.toolRuns[f.Run]
	s.mu.Unlock()
	if run == nil {
		return nil, ErrOffline
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.closed || run.ctx.Err() != nil || run.request.RunNonce != env.Nonce || run.request.Workspace != env.Workspace {
		return nil, ErrOffline
	}
	if err := run.verifyRoot(); err != nil {
		return nil, err
	}
	root := run.request.Workspace.CanonicalRoot
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		return nil, ErrOffline
	}
	defer rootDir.Close()

	switch f.Kind {
	case readBatchV1:
		var req readbatch.Request
		if json.Unmarshal(env.Payload, &req) != nil {
			return nil, errors.New("invalid read_batch request")
		}
		resp, err := readbatch.Execute(req, func(rel string) ([]byte, error) {
			clean := filepath.ToSlash(filepath.Clean(rel))
			if !filepath.IsLocal(clean) || permissions.ClassifyPath(clean) != permissions.PathNormal {
				return nil, os.ErrPermission
			}
			return readbatch.ReadRegular(rootDir, clean)
		}, 64*1024)
		if err != nil {
			return nil, err
		}
		return marshal(resp)

	case codeContextV1:
		var req codeindex.ContextRequest
		if json.Unmarshal(env.Payload, &req) != nil {
			return nil, errors.New("invalid code_context request")
		}
		ws := codeindex.Workspace{
			FS:              codeindex.RootFS(rootDir),
			Identity:        fmt.Sprintf("ssh:%d:%s", s.epoch, run.request.Workspace.RootIdentity),
			PermissionScope: "ssh:" + run.request.RunHandle,
		}
		resp, err := s.codeIndex.BuildContext(ctx, ws, req)
		if err != nil {
			return nil, err
		}
		return marshal(resp)

	case testImpactV1:
		var req codeindex.ImpactRequest
		if json.Unmarshal(env.Payload, &req) != nil {
			return nil, errors.New("invalid test_impact request")
		}
		ws := codeindex.Workspace{
			FS:              codeindex.RootFS(rootDir),
			Identity:        fmt.Sprintf("ssh:%d:%s", s.epoch, run.request.Workspace.RootIdentity),
			PermissionScope: "ssh:" + run.request.RunHandle,
		}
		resp, err := s.codeIndex.TestImpact(ctx, ws, req)
		if err != nil {
			return nil, err
		}
		return marshal(resp)

	case gitInspectV1:
		var opts gitref.InspectOptions
		if json.Unmarshal(env.Payload, &opts) != nil || opts.Validate() != nil {
			return nil, errors.New("invalid git_inspect request")
		}
		resp, err := gitref.Inspect(ctx, root, opts)
		if err != nil {
			return nil, err
		}
		return marshal(resp)

	case applyPatchV1:
		var req struct {
			Patch            string                  `json:"patch"`
			ExpectedVersions []patch.ExpectedVersion `json:"expected_versions"`
		}
		if json.Unmarshal(env.Payload, &req) != nil {
			return nil, errors.New("invalid apply_patch request")
		}
		res, err := applyRemotePatch(rootDir, req.Patch, req.ExpectedVersions)
		if err != nil {
			return nil, err
		}
		return marshal(res)
	default:
		return nil, ErrUnsupported
	}
}

func applyRemotePatch(rootDir *os.Root, text string, expected []patch.ExpectedVersion) (PatchResult, error) {
	parsed, err := patch.Parse(text, expected)
	if err != nil {
		return PatchResult{Status: "rejected", Applied: []PatchFileReceipt{}, Error: err.Error()}, nil
	}
	paths := parsed.Paths()
	if len(paths) == 0 || len(paths) > 8 {
		return PatchResult{Status: "rejected", Applied: []PatchFileReceipt{}, Error: "apply_patch supports 1–8 files"}, nil
	}
	for _, rel := range paths {
		if !filepath.IsLocal(rel) || permissions.ClassifyPath(rel) != permissions.PathNormal {
			return PatchResult{Status: "rejected", Applied: []PatchFileReceipt{}, Error: "protected or non-local path"}, nil
		}
	}
	snaps := make(map[string]patch.Snapshot, len(paths))
	modes := make(map[string]os.FileMode, len(paths))
	for _, rel := range paths {
		st, err := rootDir.Lstat(rel)
		if os.IsNotExist(err) {
			snaps[rel] = patch.Snapshot{Exists: false}
			modes[rel] = 0o644
			continue
		}
		if err != nil || !st.Mode().IsRegular() {
			return PatchResult{Status: "rejected", Applied: []PatchFileReceipt{}, Error: "target is not a regular file"}, nil
		}
		raw, err := readbatch.ReadRegular(rootDir, rel)
		if err != nil {
			return PatchResult{Status: "rejected", Applied: []PatchFileReceipt{}, Error: "cannot read UTF-8 target <=512 KiB"}, nil
		}
		snaps[rel] = patch.Snapshot{Exists: true, Content: string(raw)}
		modes[rel] = st.Mode().Perm()
	}
	ops, recheck, err := parsed.PlanWithRechecks(snaps)
	if err != nil {
		return PatchResult{Status: "rejected", Applied: []PatchFileReceipt{}, RecheckPath: recheck.Path, RecheckPaths: recheck.Paths, Error: err.Error()}, nil
	}
	res := PatchResult{Status: "complete", Applied: make([]PatchFileReceipt, 0, len(ops))}
	writeAtomic := func(rel, after string, mode os.FileMode) error {
		if len(after) > 512*1024 || !utf8.ValidString(after) || strings.ContainsRune(after, 0) {
			return errors.New("valid UTF-8 text <=512 KiB required")
		}
		if err := rootDir.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			return err
		}
		tmp := filepath.Join(filepath.Dir(rel), ".botsteam-patch-"+randomID()[:12])
		f, err := rootDir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(after)
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = rootDir.Chmod(tmp, mode)
		}
		if err == nil {
			err = rootDir.Rename(tmp, rel)
		}
		if err != nil {
			_ = rootDir.Remove(tmp)
		}
		return err
	}
	opPrimary := func(op patch.Operation) (path, moveTo string) {
		switch op.Kind {
		case patch.Add:
			return op.NewPath, ""
		case patch.Move:
			return op.OldPath, op.NewPath
		default:
			return op.OldPath, ""
		}
	}
	for i, op := range ops {
		var opErr error
		var changed []string
		primary, moveTo := opPrimary(op)
		switch op.Kind {
		case patch.Add:
			opErr = writeAtomic(op.NewPath, op.Content, 0o644)
			if opErr == nil {
				changed = []string{op.NewPath}
			}
		case patch.Update:
			m := modes[op.OldPath]
			if m == 0 {
				m = 0o644
			}
			opErr = writeAtomic(op.OldPath, op.Content, m)
			if opErr == nil {
				changed = []string{op.OldPath}
			}
		case patch.Delete:
			opErr = rootDir.Remove(op.OldPath)
			if opErr == nil {
				changed = []string{op.OldPath}
			}
		case patch.Move:
			m := modes[op.OldPath]
			if m == 0 {
				m = 0o644
			}
			opErr = writeAtomic(op.NewPath, op.Content, m)
			if opErr == nil {
				opErr = rootDir.Remove(op.OldPath)
				if opErr == nil {
					changed = []string{op.NewPath, op.OldPath}
				} else {
					changed = []string{op.NewPath}
				}
			}
		}
		for _, p := range changed {
			if !slices.Contains(res.ChangedPaths, p) {
				res.ChangedPaths = append(res.ChangedPaths, p)
			}
		}
		if opErr != nil {
			res.Failed = append(res.Failed, PatchFileReceipt{Path: primary, Kind: string(op.Kind), MoveTo: moveTo, Error: opErr.Error()})
			for _, rem := range ops[i+1:] {
				rp, rm := opPrimary(rem)
				res.NotAttempted = append(res.NotAttempted, PatchFileReceipt{Path: rp, Kind: string(rem.Kind), MoveTo: rm})
			}
			if len(res.ChangedPaths) > 0 {
				res.Status = "partial"
			} else {
				res.Status = "rejected"
			}
			break
		}
		res.Applied = append(res.Applied, PatchFileReceipt{Path: primary, Kind: string(op.Kind), MoveTo: moveTo})
	}
	return res, nil
}

func (r *ToolRun) callEfficiency(ctx context.Context, kind string, payload any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Offline() {
		return ErrOffline
	}
	if !r.conn.peer.capabilities.has(kind) {
		return ErrHelperOutdated
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := r.Begin(ctx); err != nil {
		return err
	}
	rawPayload, err := marshal(payload)
	if err != nil {
		return err
	}
	env := remoteToolEnvelope{
		Nonce:     r.request.RunNonce,
		Workspace: r.request.Workspace,
		Payload:   rawPayload,
	}
	err = r.conn.peer.call(ctx, r.request.RunHandle, kind, env, out)
	if err != nil && err.Error() == "helper request kind forbidden" {
		return ErrHelperOutdated
	}
	return err
}

func (r *ToolRun) ReadBatch(ctx context.Context, req readbatch.Request) (readbatch.Response, error) {
	var resp readbatch.Response
	err := r.callEfficiency(ctx, readBatchV1, req, &resp)
	return resp, err
}

func (r *ToolRun) CodeContext(ctx context.Context, req codeindex.ContextRequest) (codeindex.ContextResponse, error) {
	var resp codeindex.ContextResponse
	err := r.callEfficiency(ctx, codeContextV1, req, &resp)
	return resp, err
}

func (r *ToolRun) TestImpact(ctx context.Context, req codeindex.ImpactRequest) (codeindex.ImpactResponse, error) {
	var resp codeindex.ImpactResponse
	err := r.callEfficiency(ctx, testImpactV1, req, &resp)
	return resp, err
}

func (r *ToolRun) GitInspect(ctx context.Context, opts gitref.InspectOptions) (gitref.InspectResult, error) {
	var resp gitref.InspectResult
	err := r.callEfficiency(ctx, gitInspectV1, opts, &resp)
	return resp, err
}

func (r *ToolRun) ApplyPatch(ctx context.Context, text string, expected []patch.ExpectedVersion) (PatchResult, error) {
	var resp PatchResult
	err := r.callEfficiency(ctx, applyPatchV1, map[string]any{
		"patch":             text,
		"expected_versions": expected,
	}, &resp)
	return resp, err
}
