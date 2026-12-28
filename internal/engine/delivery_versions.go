package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/safefile"
	"botsteam/internal/store"
)

const incompleteObservationNote = "File observation incomplete; review before reuse."

func (o *observedChanges) version() store.DeliveryVersion {
	v := store.DeliveryVersion{Source: "post_tool_observation", EffectScope: "native_files", PathsComplete: !o.incomplete && len(o.pending) == 0 && !o.unsupported && !o.untrackedTool}
	switch {
	case o.shellStarted || o.shellTried || o.shell:
		v.EffectScope = "shell_unknown"
		v.PathsComplete = false
	case o.unsupported || o.untrackedTool:
		v.EffectScope = "unsupported"
	}
	if !o.unsupported && o.root != "" {
		v.Workspace = shortHash(filepath.Clean(o.root))
	}
	for _, path := range o.files {
		if f, ok := o.versions[path]; ok {
			v.Files = append(v.Files, f)
		} else {
			v.PathsComplete = false
		}
	}
	return v
}

// A tool completion precedes this sample. It can invalidate a report but cannot
// prove which writer published the bytes or authorize an overwrite.
func observeDeliveryFile(dir, path string) (store.FileObservation, bool) {
	out := store.FileObservation{Path: path}
	if !filepath.IsAbs(dir) || !fs.ValidPath(path) || path == "." || !filepath.IsLocal(path) || strings.ContainsAny(path, "\\:\x00") || permissions.ClassifyPath(path) != permissions.PathNormal {
		return out, false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return out, false
	}
	defer root.Close()
	for prefix := filepath.Dir(path); prefix != "."; prefix = filepath.Dir(prefix) {
		st, err := root.Lstat(prefix)
		if os.IsNotExist(err) {
			out.Type = "missing"
			return out, true
		}
		if err != nil || !st.IsDir() {
			return out, false
		}
	}
	f, err := safefile.OpenRegular(root, path)
	if os.IsNotExist(err) {
		out.Type = "missing"
		return out, true
	}
	if err != nil {
		return out, false
	}
	defer f.Close()
	const limit = 512 << 10
	before, err := f.Stat()
	if err != nil || before.Size() > limit {
		return out, false
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	if err != nil || n != before.Size() {
		return out, false
	}
	after, err := root.Lstat(path)
	if err != nil || !os.SameFile(before, after) || after.Size() != n || !after.ModTime().Equal(before.ModTime()) {
		return out, false
	}
	out.Exists = true
	out.Type = "regular"
	out.SHA256 = hex.EncodeToString(h.Sum(nil))
	return out, true
}

func (e *Engine) deliveryStates(ctx context.Context, parent *core.Task, rows []core.Task, cursor, next map[string]string) ([]childState, error) {
	states := resumedChildStates(rows, cursor, next)
	if len(rows) == 0 {
		return states, nil
	}
	versions, err := e.store.ChildDeliveryVersions(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return states, nil
	}
	project, err := e.store.GetProject(ctx, parent.ProjectID)
	if err != nil {
		return nil, err
	}
	root := ""
	if project != nil && !remoteProject(project) && filepath.IsAbs(project.RootPath) {
		root = filepath.Clean(project.RootPath)
	}
	if target, err := e.ResolveTaskTarget(ctx, parent.ID); err != nil {
		return nil, err
	} else if target != nil {
		root = target.Root
	}
	samples := map[string]store.FileObservation{}
	affected := map[string]string{}
	for i, row := range rows {
		v, ok := versions[row.ID]
		if !ok {
			continue
		}
		st := &states[i]
		if row.Status == core.TaskCompleted && row.Kind != core.TaskKindReview && !takeoverStopped(row.Control) && len(v.CitedReads) > 0 {
			st.readSource = &v
		}
		st.EffectScope = v.EffectScope
		st.PathsComplete = &v.PathsComplete
		if row.Handoff == nil || row.Handoff.Revision != v.HandoffRevision || v.EffectScope != "native_files" || !v.PathsComplete {
			affected[row.ID] = "unknown"
		}
		if len(v.Files) == 0 {
			continue
		}
		if root == "" || v.Workspace != shortHash(root) {
			affected[row.ID] = "unknown"
			continue
		}
		for _, expected := range v.Files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			actual, known := samples[expected.Path]
			if !known && len(samples) < maxObservedFiles {
				actual, known = observeDeliveryFile(root, expected.Path)
				samples[expected.Path] = actual
			}
			if !known || actual.Type == "" {
				affected[row.ID] = "unknown"
				continue
			}
			if actual != expected {
				affected[row.ID] = "stale"
				break
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for _, row := range rows {
			for _, dep := range row.DependencyTaskIDs {
				if reason := affected[dep]; reason != "" && affected[row.ID] != "stale" && affected[row.ID] != reason {
					affected[row.ID] = reason
					changed = true
				}
			}
		}
	}
	for i, row := range rows {
		if reason := affected[row.ID]; reason != "" {
			states[i].Applicability = reason
			states[i].PriorDelivery = "check_changed_scope_before_reuse"
		}
	}
	return states, nil
}
