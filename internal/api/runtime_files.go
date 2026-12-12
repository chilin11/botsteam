package api

import (
	"botsteam/internal/permissions"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Only independent numeric metadata leaves the file executor's write result.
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
	if req.Name != "read" {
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
	if ctx.Err() != nil || s.allowedFile(run.Root, name) != nil {
		writeError(w, 403, "project file changed or operation cancelled")
		return
	}
	if req.Name != "read" {
		unlock := lockLocalFile(run.Root, name)
		defer unlock()
	}
	root, err := os.OpenRoot(run.Root)
	if err != nil {
		writeError(w, 400, "cannot open project root")
		return
	}
	defer root.Close()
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
	defer root.Remove(tmp)
	_, err = f.WriteString(after)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	mode := os.FileMode(0644)
	if st, e := root.Stat(name); e == nil {
		mode = st.Mode().Perm()
	}
	if err == nil {
		err = root.Chmod(tmp, checkpointMode(mode))
	}
	// Catch non-cooperating editor/shell changes before publication. This is not
	// an OS filesystem transaction; external writers still have a final race.
	if err == nil {
		current, readErr := readText(root, name)
		if s.allowedFile(run.Root, name) != nil || (readErr == nil) != existed || (readErr != nil && !os.IsNotExist(readErr)) || string(current) != string(before) {
			writeError(w, 409, "file changed during operation; inspect before retrying")
			return
		}
	}
	if err == nil {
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
	writeJSON(w, 200, result)
}
