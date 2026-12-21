package api

import (
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Only independent numeric metadata enters the durable file activity result.
// Never return a file body/patch or accept model-supplied counts as observations.
type lineChanges struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
}

func concurrentEditWarning(broker *permissions.Broker, run permissions.Run, resource string) string {
	if broker == nil {
		return ""
	}
	owner, ok := broker.FileOwner(run, resource)
	if !ok {
		return ""
	}
	verb := "actively modifying"
	if owner.Declared {
		verb = "assigned to edit"
	}
	if owner.TaskTitle != "" {
		return fmt.Sprintf("Note: parallel teammate %s (%s: %q) is %s this file; contents may still change until that task finishes.", owner.EmployeeID, owner.TaskID, owner.TaskTitle, verb)
	}
	return fmt.Sprintf("Note: parallel teammate %s (%s) is %s this file; contents may still change until that task finishes.", owner.EmployeeID, owner.TaskID, verb)
}

func observedLineChanges(before, after string) *lineChanges {
	return observeFileLines(before, after, nil)
}

// A private receipt may collect only changed lines. The model-facing result
// remains numeric; both views use exactly the same edit script and EOF rules.
func observeFileLines(before, after string, patch *turnPatch) *lineChanges {
	lines := func(s string) []string {
		if s == "" {
			return nil
		}
		out := strings.SplitAfter(s, "\n")
		if out[len(out)-1] == "" {
			out = out[:len(out)-1]
		}
		return out // retain newlines so final-newline changes are observable, too
	}
	old, next := lines(before), lines(after)
	out := &lineChanges{}
	if before == after {
		return out
	}
	if before == "" {
		out.Added = len(next)
		if patch != nil {
			patch.collectAll("+", next)
		}
		return out
	}
	if after == "" {
		out.Removed = len(old)
		if patch != nil {
			patch.collectAll("-", old)
		}
		return out
	}
	ops, ok := myers(old, next)
	if !ok {
		if patch != nil {
			patch.omit("limit")
		}
		return nil
	} // bounded computation: unknown, never a fabricated zero
	for _, op := range ops {
		if op.kind == '+' {
			out.Added++
			if patch != nil {
				patch.collect("+", op.b+1, next[op.b])
			}
		}
		if op.kind == '-' {
			out.Removed++
			if patch != nil {
				patch.collect("-", op.a+1, old[op.a])
			}
		}
	}
	return out
}

func filePermissionClass(root, resource string) permissions.PathPolicy {
	name, err := filepath.Rel(root, resource)
	if err != nil || !filepath.IsLocal(name) {
		return permissions.PathDenied
	}
	return permissions.ClassifyPath(name)
}

// The pinned Pi bridge uses /file read only for its internal edit snapshot;
// native read uses /authorize and SSH explicit read uses /ssh-tool. Callers
// that actually want a read can explicitly say purpose:read.
func credentialSnapshotOperation(run permissions.Run, purpose string) string {
	if purpose == "read" || !run.AllowsTool("edit") {
		return "read"
	}
	return "edit"
}

func (s *Server) authorizeFileOperation(ctx context.Context, run permissions.Run, callID, operation, resource, version, reason, capability string, class permissions.PathPolicy) error {
	if class != permissions.PathApprovalOnce {
		if operation == "read" {
			return nil
		}
		return s.services.Permissions.Ask(ctx, run, capability, resource, reason)
	}
	if operation == "edit" && version != "" {
		return s.services.Permissions.AuthorizeCredentialEdit(ctx, run, callID, resource, version)
	}
	return s.services.Permissions.AskFileOnce(ctx, run, callID, operation, resource)
}

// Native Pi still owns edit matching/normalization. Its injected file operations
// use this root-confined executor; an edit must apply the exact snapshot it read.
// The internal read response is ephemeral, like the existing file-read API, and
// never enters an activity result. Only successful numeric changes do.
func (s *Server) serveRuntimeFile(ctx context.Context, w http.ResponseWriter, r *http.Request, run permissions.Run) {
	var req struct {
		Name    string          `json:"name"`
		CallID  string          `json:"call_id"`
		Purpose string          `json:"purpose"`
		Args    json.RawMessage `json:"args"`
	}
	if !decodeToolEnvelope(w, r, &req) {
		return
	}
	if (req.Name != "read" && req.Name != "write" && req.Name != "edit") || req.CallID == "" || (req.Purpose != "" && (req.Name != "read" || req.Purpose != "read")) {
		writeError(w, 400, "valid file tool request required")
		return
	}
	if !run.AllowsTool(req.Name) {
		writeError(w, 403, "tool category is disabled for this role")
		return
	}
	if !normalizeToolRequest(w, req.Name, &req.Args) {
		return
	}
	cap, resource, reason, err := s.builtinPermissionContext(ctx, run, req.Name, req.Args)
	if err != nil {
		writeError(w, 403, err.Error())
		return
	}
	var args struct {
		Path            string  `json:"path"`
		Content         *string `json:"content"`
		ExpectedVersion string  `json:"expected_version"`
	}
	if json.Unmarshal(req.Args, &args) != nil || (req.Name != "read" && args.Content == nil) || (req.Name == "edit" && args.ExpectedVersion == "") {
		writeError(w, 400, "file content and edit snapshot version required")
		return
	}
	name, err := filepath.Rel(run.Root, resource)
	if err != nil || s.allowedFile(run.Root, name) != nil {
		writeError(w, 403, "allowed project file required")
		return
	}
	var published publishedEdit
	if req.Name != "read" {
		defer published.respond(ctx, s, w, run, req.CallID)
		if err = s.services.Permissions.BeginFile(ctx, run, req.CallID, resource); err != nil {
			writeError(w, 403, err.Error())
			return
		}
	}
	success := false
	defer func() {
		if req.Name == "read" {
			return
		}
		if success {
			s.services.Permissions.Release(run, req.CallID)
		} else {
			s.services.Permissions.ReleaseFailed(run, req.CallID)
		}
	}()
	class := permissions.ClassifyPath(name)
	operation := req.Name
	if class == permissions.PathApprovalOnce && req.Name == "read" {
		operation = credentialSnapshotOperation(run, req.Purpose)
		if st, statErr := os.Lstat(resource); statErr != nil || !st.Mode().IsRegular() {
			writeError(w, 403, "an exact regular project file is required")
			return
		}
	}
	if err = s.authorizeFileOperation(ctx, run, req.CallID, operation, resource, args.ExpectedVersion, reason, cap, class); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	// Revalidate after any approval delay before opening content.
	if ctx.Err() != nil || s.validateRunRoot(ctx, run) != nil || s.allowedFile(run.Root, name) != nil {
		writeError(w, 403, "project file changed or operation cancelled")
		return
	}
	if req.Name != "read" {
		release, ok := s.publications.Begin()
		if !ok {
			writeError(w, 409, "workspace publication in progress")
			return
		}
		defer release()
		leave, ok := s.rootPublication(w, run.Root)
		if !ok {
			return
		}
		defer leave()
		unlock := lockLocalFile(run.Root, name)
		defer unlock()
	}
	root, err := os.OpenRoot(run.Root)
	if err != nil {
		writeError(w, 400, "cannot open project root")
		return
	}
	defer root.Close()
	initial, statErr := root.Lstat(name)
	before, err := readText(root, name)
	existed := err == nil
	if err != nil && !(os.IsNotExist(err) && req.Name == "write") {
		writeError(w, 400, "cannot read regular UTF-8 file (512 KiB maximum)")
		return
	}
	if req.Name == "read" {
		version := fileVersion(before)
		if class == permissions.PathApprovalOnce && operation == "edit" {
			if err = s.services.Permissions.BindCredentialEditSnapshot(run, req.CallID, resource, version); err != nil {
				writeError(w, 403, err.Error())
				return
			}
		}
		resp := map[string]string{"content": string(before), "version": version}
		if warn := concurrentEditWarning(s.services.Permissions, run, resource); warn != "" {
			resp["concurrent_edit_warning"] = warn
		}
		writeJSON(w, 200, resp)
		return
	}
	if existed != (statErr == nil) || statErr != nil && !os.IsNotExist(statErr) {
		writeError(w, 409, "file changed during operation; inspect before retrying")
		return
	}
	if req.Name == "edit" && fileVersion(before) != args.ExpectedVersion {
		writeError(w, 409, "file changed since edit snapshot; inspect before retrying")
		return
	}
	after := *args.Content
	if len(after) > maxFileBytes || !utf8.ValidString(after) || strings.ContainsRune(after, 0) {
		writeError(w, 400, "valid UTF-8 text <=512 KiB required")
		return
	}
	if ctx.Err() != nil {
		writeError(w, 408, "file operation cancelled")
		return
	}
	if err = root.MkdirAll(filepath.Dir(name), 0755); err != nil {
		writeError(w, 400, "cannot create file parent")
		return
	}
	tmp := filepath.Join(filepath.Dir(name), ".botsteam-write-"+secret())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		writeError(w, 500, "cannot create file checkpoint")
		return
	}
	keepDisplaced := false
	defer func() {
		if !keepDisplaced {
			_ = root.Remove(tmp)
		}
	}()
	_, err = f.WriteString(after)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	mode := os.FileMode(0644)
	if existed {
		mode = initial.Mode().Perm()
	}
	if err == nil {
		err = root.Chmod(tmp, checkpointMode(mode))
	}
	unchanged := func() bool {
		if s.allowedFile(run.Root, name) != nil {
			return false
		}
		current, readErr := readText(root, name)
		st, e := root.Lstat(name)
		if !existed {
			return os.IsNotExist(readErr) && os.IsNotExist(e)
		}
		return readErr == nil && e == nil && os.SameFile(initial, st) && initial.Mode() == st.Mode() && string(current) == string(before)
	}
	var seq int64
	if err == nil && class == permissions.PathNormal && s.store != nil {
		if !unchanged() {
			writeError(w, 409, "file changed during operation; inspect before retrying")
			return
		}
		n := store.NativePublication{TaskID: run.TaskID, RunID: run.RunID, Path: filepath.ToSlash(name), BeforeRawSHA256: fileVersion(before), AfterRawSHA256: fileVersion([]byte(after)), BeforeExists: existed, AfterExists: true, Mode: uint32(mode.Perm())}
		seq, err = s.store.BeginNativePublication(ctx, run.ProjectID, run.EmployeeID, n)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		} // legacy runtime without a durable Run is never restorable
	}
	var confirmed bool
	if err == nil && seq != 0 && restoreSupported {
		var vault *os.File
		object := "native-" + secret()
		if existed {
			vault, _ = s.recoveryVault(ctx, run.Root)
			if vault != nil {
				defer vault.Close()
				if err = s.store.ReserveRetainedFile(ctx, object, "", filepath.ToSlash(name), seq); err != nil {
					writeError(w, 409, "cannot register prior file")
					return
				}
			}
		}
		if !existed || vault != nil {
			err = s.validateRunRoot(ctx, run)
			if err == nil {
				confirmed, keepDisplaced, err = s.publishNativeTracked(run.Root, tmp, name, mode, fileVersion(before), fileVersion([]byte(after)), existed, vault, object)
			}
			if keepDisplaced {
				writeError(w, 409, "concurrent edit or sync error; prior file protected; inspect before retrying")
				return
			}
			if confirmed {
				_ = s.store.ConfirmNativePublication(ctx, seq)
			} else if vault != nil {
				if releaseErr := s.store.ReleaseNativeReservation(context.WithoutCancel(ctx), object, seq); releaseErr != nil {
					writeError(w, 409, "cannot release prior file reservation")
					return
				}
			}
			if err != nil {
				writeError(w, 409, "file publication failed; inspect before retrying")
				return
			}
		}
	}
	if err == nil && !confirmed {
		// Check again after vault setup or a failed exchange, immediately before rename.
		if ctx.Err() != nil || s.validateRunRoot(ctx, run) != nil || !unchanged() {
			writeError(w, 409, "file changed during operation; inspect before retrying")
			return
		}
		err = publishCheckpoint(root, tmp, name, mode)
	}
	if windowsReplaceDenied(err) {
		writeError(w, 423, windowsReplaceMessage)
		return
	}
	if err != nil {
		writeError(w, 500, "file write failed")
		return
	}
	success = true
	result := map[string]any{"ok": true, "path": args.Path}
	// Capture while the file lease is held, only after successful publication.
	// Receipt storage is best-effort; its failure must never replay a real write.
	if changes := s.observeWrite(run, req.Name, filepath.ToSlash(name), string(before), after, existed, true); changes != nil {
		result["changes"] = changes
	}
	published = publishedEdit{path: filepath.ToSlash(name), before: string(before), after: after, existed: existed, exact: true, result: result}
}
