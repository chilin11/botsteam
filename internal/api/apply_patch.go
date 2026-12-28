package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"botsteam/internal/patch"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

type patchFileResult struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	MoveTo string `json:"move_to,omitempty"`
	Error  string `json:"error,omitempty"`
}

type applyPatchResponse struct {
	Status       string            `json:"status"` // complete | partial | rejected | unknown
	Applied      []patchFileResult `json:"applied"`
	Failed       []patchFileResult `json:"failed,omitempty"`
	NotAttempted []patchFileResult `json:"not_attempted,omitempty"`
	ChangedPaths []string          `json:"changed_paths,omitempty"`
	RecheckPath  string            `json:"recheck_path,omitempty"`
	RecheckPaths []string          `json:"recheck_paths,omitempty"`
	Error        string            `json:"error,omitempty"`
}

func (s *Server) serveApplyPatch(ctx context.Context, w http.ResponseWriter, run permissions.Run, callID string, raw json.RawMessage) {
	if !run.AllowsTool("apply_patch") || run.ReadOnly || run.ReviewOnly || run.WorkspaceMissing != "" || s.services.Permissions == nil {
		writeError(w, 403, "apply_patch requires write permissions and a live workspace")
		return
	}
	var args struct {
		Patch            string                  `json:"patch"`
		ExpectedVersions []patch.ExpectedVersion `json:"expected_versions"`
	}
	if json.Unmarshal(raw, &args) != nil || strings.TrimSpace(args.Patch) == "" {
		writeError(w, 400, "apply_patch requires patch text")
		return
	}
	parsed, err := patch.Parse(args.Patch, args.ExpectedVersions)
	if err != nil {
		writeJSON(w, 400, applyPatchResponse{Status: "rejected", Applied: []patchFileResult{}, Error: permissions.SafeText(err.Error(), 256)})
		return
	}
	paths := parsed.Paths()
	if len(paths) == 0 || len(paths) > 8 {
		writeJSON(w, 400, applyPatchResponse{Status: "rejected", Applied: []patchFileResult{}, Error: "apply_patch supports 1–8 file paths per call"})
		return
	}

	root, _, p, err := s.resolveLocalReadWorkspace(ctx, run)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if remoteProject(p) || permissions.IsRemoteRootKey(run.Root) {
		out, err := s.remoteApplyPatch(ctx, run, args.Patch, args.ExpectedVersions)
		if err != nil {
			remoteError(w, err)
			return
		}
		writeJSON(w, 200, out)
		return
	}

	// Preflight 1: validate every target path before acquiring claims or asking approval.
	for _, rel := range paths {
		if s.allowedFile(root, rel) != nil || permissions.ClassifyPath(rel) != permissions.PathNormal {
			writeJSON(w, 403, applyPatchResponse{Status: "rejected", Applied: []patchFileResult{}, Error: "apply_patch only allows normal project files"})
			return
		}
	}

	// Preflight 2: acquire sorted file claims for all paths atomically.
	batch, err := s.services.Permissions.BeginFiles(ctx, run, paths)
	if err != nil {
		writeError(w, 403, err.Error())
		return
	}
	var appliedPaths []string
	defer func() {
		batch.Release(appliedPaths)
	}()

	// Preflight 3: single approval covering all affected paths; denial => zero writes.
	desc := fmt.Sprintf("Apply multi-file patch to %d file(s): %s", len(paths), strings.Join(paths, ", "))
	if err := s.services.Permissions.Ask(ctx, run, "file_write", filepath.Join(root, paths[0]), permissions.SafeText(desc, 512)); err != nil {
		writeError(w, 403, err.Error())
		return
	}

	// Preflight 4: revalidate workspace and paths after approval delay.
	if ctx.Err() != nil || s.validateRunRoot(ctx, run) != nil {
		writeError(w, 409, "workspace changed or operation cancelled")
		return
	}
	for _, rel := range paths {
		if s.allowedFile(root, rel) != nil || permissions.ClassifyPath(rel) != permissions.PathNormal {
			writeError(w, 403, "target file became unavailable after approval")
			return
		}
	}

	releasePub, ok := s.publications.Begin()
	if !ok {
		writeError(w, 409, "workspace publication in progress")
		return
	}
	defer releasePub()
	leaveRoot, ok := s.rootPublication(w, root)
	if !ok {
		return
	}
	defer leaveRoot()

	// Lock all files in canonical sorted order to prevent deadlock.
	sortedPaths := slices.Clone(paths)
	slices.Sort(sortedPaths)
	unlocks := make([]func(), 0, len(sortedPaths))
	for _, rel := range sortedPaths {
		unlocks = append(unlocks, lockLocalFile(root, rel))
	}
	defer func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}()

	rootDir, err := os.OpenRoot(root)
	if err != nil {
		writeError(w, 409, "cannot open project root")
		return
	}
	defer rootDir.Close()

	// Read fresh snapshots for all paths and build pure in-memory plan (zero writes on failure).
	snapshots := make(map[string]patch.Snapshot, len(sortedPaths))
	modes := make(map[string]os.FileMode, len(sortedPaths))
	for _, rel := range sortedPaths {
		st, statErr := rootDir.Lstat(rel)
		if os.IsNotExist(statErr) {
			snapshots[rel] = patch.Snapshot{Exists: false}
			modes[rel] = 0o644
			continue
		}
		if statErr != nil || !st.Mode().IsRegular() {
			writeJSON(w, 400, applyPatchResponse{Status: "rejected", Applied: []patchFileResult{}, Error: "target is not a regular file"})
			return
		}
		rawBytes, readErr := readText(rootDir, rel)
		if readErr != nil {
			writeJSON(w, 400, applyPatchResponse{Status: "rejected", Applied: []patchFileResult{}, Error: "target is not valid UTF-8 text <=512 KiB"})
			return
		}
		snapshots[rel] = patch.Snapshot{Exists: true, Content: string(rawBytes)}
		modes[rel] = st.Mode().Perm()
	}

	ops, recheck, err := parsed.PlanWithRechecks(snapshots)
	if err != nil {
		writeJSON(w, 409, applyPatchResponse{Status: "rejected", Applied: []patchFileResult{}, RecheckPath: recheck.Path, RecheckPaths: recheck.Paths, Error: permissions.SafeText(err.Error(), 256)})
		return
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

	resp := applyPatchResponse{Status: "complete", Applied: make([]patchFileResult, 0, len(ops))}
	for i, op := range ops {
		primary, moveTo := opPrimary(op)
		if ctx.Err() != nil {
			resp.Status = "partial"
			if len(resp.Applied) == 0 {
				resp.Status = "rejected"
			}
			for _, rem := range ops[i:] {
				rp, rm := opPrimary(rem)
				resp.NotAttempted = append(resp.NotAttempted, patchFileResult{Path: rp, Kind: string(rem.Kind), MoveTo: rm})
			}
			break
		}
		changed, opErr := s.executePatchOp(ctx, run, root, rootDir, op, snapshots, modes)
		// A move can publish its destination before removal of the source fails.
		for _, cp := range changed {
			if !slices.Contains(appliedPaths, cp) {
				appliedPaths = append(appliedPaths, cp)
			}
			s.invalidateReadCachePath(run.ProjectID, "local", root, cp)
		}
		resp.ChangedPaths = appliedPaths
		if opErr != nil {
			resp.Failed = append(resp.Failed, patchFileResult{Path: primary, Kind: string(op.Kind), MoveTo: moveTo, Error: permissions.SafeText(opErr.Error(), 256)})
			for _, rem := range ops[i+1:] {
				rp, rm := opPrimary(rem)
				resp.NotAttempted = append(resp.NotAttempted, patchFileResult{Path: rp, Kind: string(rem.Kind), MoveTo: rm})
			}
			if len(resp.ChangedPaths) > 0 {
				resp.Status = "partial"
			} else {
				resp.Status = "rejected"
			}
			break
		}
		resp.Applied = append(resp.Applied, patchFileResult{Path: primary, Kind: string(op.Kind), MoveTo: moveTo})
	}

	code := 200
	if resp.Status == "rejected" {
		code = 409
	}
	writeJSON(w, code, resp)
}

func (s *Server) executePatchOp(ctx context.Context, run permissions.Run, root string, rootDir *os.Root, op patch.Operation, snapshots map[string]patch.Snapshot, modes map[string]os.FileMode) ([]string, error) {
	switch op.Kind {
	case patch.Add:
		if err := s.publishPatchWrite(ctx, run, root, rootDir, op.NewPath, "", op.Content, false, 0o644); err != nil {
			return nil, err
		}
		return []string{op.NewPath}, nil
	case patch.Update:
		snap := snapshots[op.OldPath]
		mode := modes[op.OldPath]
		if mode == 0 {
			mode = 0o644
		}
		if err := s.publishPatchWrite(ctx, run, root, rootDir, op.OldPath, snap.Content, op.Content, snap.Exists, mode); err != nil {
			return nil, err
		}
		return []string{op.OldPath}, nil
	case patch.Delete:
		snap := snapshots[op.OldPath]
		mode := modes[op.OldPath]
		if err := s.publishPatchDelete(ctx, run, root, rootDir, op.OldPath, snap.Content, mode); err != nil {
			return nil, err
		}
		return []string{op.OldPath}, nil
	case patch.Move:
		srcSnap := snapshots[op.OldPath]
		srcMode := modes[op.OldPath]
		if srcMode == 0 {
			srcMode = 0o644
		}
		if err := s.publishPatchWrite(ctx, run, root, rootDir, op.NewPath, "", op.Content, false, srcMode); err != nil {
			return nil, err
		}
		if err := s.publishPatchDelete(ctx, run, root, rootDir, op.OldPath, srcSnap.Content, srcMode); err != nil {
			return []string{op.NewPath}, err
		}
		return []string{op.NewPath, op.OldPath}, nil
	default:
		return nil, errors.New("unsupported patch operation")
	}
}

func (s *Server) publishPatchWrite(ctx context.Context, run permissions.Run, root string, rootDir *os.Root, rel, before, after string, existed bool, mode os.FileMode) error {
	if len(after) > maxFileBytes || !utf8.ValidString(after) || strings.ContainsRune(after, 0) {
		return errors.New("valid UTF-8 text <=512 KiB required")
	}
	if err := rootDir.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return errors.New("cannot create file parent")
	}
	tmp := filepath.Join(filepath.Dir(rel), ".botsteam-patch-"+secret())
	f, err := rootDir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("cannot create patch checkpoint")
	}
	keepDisplaced := false
	defer func() {
		if !keepDisplaced {
			_ = rootDir.Remove(tmp)
		}
	}()
	if _, err = f.WriteString(after); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = rootDir.Chmod(tmp, checkpointMode(mode))
	}
	if err != nil {
		return errors.New("failed to prepare patch checkpoint")
	}

	var seq int64
	if s.store != nil {
		n := store.NativePublication{
			TaskID:          run.TaskID,
			RunID:           run.RunID,
			Path:            filepath.ToSlash(rel),
			BeforeRawSHA256: fileVersion([]byte(before)),
			AfterRawSHA256:  fileVersion([]byte(after)),
			BeforeExists:    existed,
			AfterExists:     true,
			Mode:            uint32(mode.Perm()),
		}
		seq, err = s.store.BeginNativePublication(ctx, run.ProjectID, run.EmployeeID, n)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		if err != nil {
			return errors.New("cannot record native publication")
		}
	}

	confirmed := false
	if seq != 0 && restoreSupported {
		var vault *os.File
		object := "native-" + secret()
		if existed {
			vault, _ = s.recoveryVault(ctx, root)
			if vault != nil {
				defer vault.Close()
				if err := s.store.ReserveRetainedFile(ctx, object, "", filepath.ToSlash(rel), seq); err != nil {
					return errors.New("cannot register prior file")
				}
			}
		}
		if !existed || vault != nil {
			if err := s.validateRunRoot(ctx, run); err != nil {
				return err
			}
			confirmed, keepDisplaced, err = s.publishNativeTracked(root, tmp, rel, mode, fileVersion([]byte(before)), fileVersion([]byte(after)), existed, vault, object)
			if keepDisplaced {
				return errors.New("concurrent edit or sync error; prior file protected")
			}
			if confirmed {
				_ = s.store.ConfirmNativePublication(ctx, seq)
			} else if vault != nil {
				_ = s.store.ReleaseNativeReservation(context.WithoutCancel(ctx), object, seq)
			}
			if err != nil {
				return errors.New("file publication failed")
			}
		}
	}
	if !confirmed {
		if err := s.validateRunRoot(ctx, run); err != nil {
			return err
		}
		if err := publishCheckpoint(rootDir, tmp, rel, mode); err != nil {
			return errors.New("file write failed")
		}
		if seq != 0 {
			_ = s.store.ConfirmNativePublication(ctx, seq)
		}
	}
	s.observeWrite(run, "apply_patch", filepath.ToSlash(rel), before, after, existed, true)
	return nil
}

func (s *Server) publishPatchDelete(ctx context.Context, run permissions.Run, root string, rootDir *os.Root, rel, before string, mode os.FileMode) error {
	var seq int64
	var err error
	if s.store != nil {
		n := store.NativePublication{
			TaskID:          run.TaskID,
			RunID:           run.RunID,
			Path:            filepath.ToSlash(rel),
			BeforeRawSHA256: fileVersion([]byte(before)),
			AfterRawSHA256:  fileVersion(nil),
			BeforeExists:    true,
			AfterExists:     false,
			Mode:            uint32(mode.Perm()),
		}
		seq, err = s.store.BeginNativePublication(ctx, run.ProjectID, run.EmployeeID, n)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		if err != nil {
			return errors.New("cannot record delete publication")
		}
	}

	confirmed := false
	if seq != 0 && restoreSupported {
		vault, _ := s.recoveryVault(ctx, root)
		if vault != nil {
			defer vault.Close()
			object := "native-" + secret()
			if err := s.store.ReserveRetainedFile(ctx, object, "", filepath.ToSlash(rel), seq); err != nil {
				return errors.New("cannot register deleted file")
			}
			if err := s.validateRunRoot(ctx, run); err != nil {
				return err
			}
			var keep bool
			confirmed, keep, err = s.publishNativeDeleteTracked(root, rel, mode, fileVersion([]byte(before)), vault, object)
			if keep {
				return errors.New("concurrent edit or sync error during delete; prior file protected")
			}
			if confirmed {
				_ = s.store.ConfirmNativePublication(ctx, seq)
			} else {
				_ = s.store.ReleaseNativeReservation(context.WithoutCancel(ctx), object, seq)
			}
			if err != nil {
				return errors.New("file delete publication failed")
			}
		}
	}
	if !confirmed {
		if err := s.validateRunRoot(ctx, run); err != nil {
			return err
		}
		if err := rootDir.Remove(rel); err != nil {
			return errors.New("file delete failed")
		}
		if seq != 0 {
			_ = s.store.ConfirmNativePublication(ctx, seq)
		}
	}
	s.observeWrite(run, "apply_patch", filepath.ToSlash(rel), before, "", true, true)
	return nil
}
