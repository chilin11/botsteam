package permissions

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"botsteam/internal/fileidentity"
)

// Ownership is a workspace-scoped hint, not evidence of publication or authorship.
type Ownership struct {
	CurrentClaim, CurrentDeclared bool
	OtherClaim, OtherDeclared     bool
}

// ReadConflicts is advisory only. Snapshot one binding for the whole read,
// without exporting task identities or taking a write lease.
func (b *Broker) ReadConflicts(run Run, paths []string) map[string]string {
	if b == nil || len(paths) == 0 || len(paths) > 16 || run.ReadOnly || run.ProjectID == "" || run.WorkspaceMissing != "" {
		return nil
	}
	b.mu.Lock()
	if len(b.runs) < 2 {
		b.mu.Unlock()
		return nil
	}
	peers := make(map[string]bool)
	var scopes []string
	for _, other := range b.runs {
		if other.RunID != run.RunID && other.ProjectID == run.ProjectID && other.Root == run.Root && other.SSH == run.SSH &&
			other.BindingRevision == run.BindingRevision && other.WorkspaceMissing == "" && other.AllowsPermission("file_write") && other.Context.Err() == nil {
			peers[other.RunID] = true
			scopes = append(scopes, other.OwnedPaths...)
		}
	}
	if len(peers) == 0 || len(scopes) == 0 && len(b.claims) == 0 {
		b.mu.Unlock()
		return nil
	}
	live, ok := b.activeRunLocked(run)
	if !ok || live.BindingRevision != run.BindingRevision || live.SSH != run.SSH || live.WorkspaceMissing != "" || !live.AllowsPermission("file_write") {
		b.mu.Unlock()
		return nil
	}
	var held []fileKey
	for key, c := range b.claims {
		if peers[c.runID] {
			held = append(held, key)
		}
	}
	b.mu.Unlock()
	var out map[string]string
	for _, rel := range paths {
		if out[rel] != "" {
			continue
		}
		var warning string
		if matchesScope(rel, scopes) {
			warning = "teammate_scope"
		}
		if warning == "" && len(held) == 0 {
			continue
		}
		key, _, err := live.fileTarget(rel)
		if err != nil {
			continue
		}
		for _, claim := range held {
			if claim == key || (key.authority == "" && claim.authority == "" && fileidentity.Equal(claim.path, key.path)) {
				warning = "teammate_claim"
				break
			}
		}
		if warning != "" {
			if out == nil {
				out = make(map[string]string)
			}
			out[rel] = warning
		}
	}
	return out
}

// FileOwnership returns only flags for the requested ordinary relative path.
func (b *Broker) FileOwnership(run Run, relative string) (Ownership, error) {
	live, err := b.fileRun(run, "git_inspect")
	if err != nil {
		return Ownership{}, err
	}
	key, _, err := live.fileTarget(relative)
	if err != nil {
		return Ownership{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.activeLocked(live) {
		return Ownership{}, ErrInactive
	}
	var out Ownership
	c := b.claimLocked(key)
	for _, r := range b.runs {
		if r.ProjectID != live.ProjectID || r.Root != live.Root || r.ReadOnly || r.Context.Err() != nil || !b.bindingCurrentLocked(r) {
			continue
		}
		declared := matchesScope(relative, r.OwnedPaths)
		claimed := c != nil && c.runID == r.RunID
		if r.RunID == live.RunID {
			out.CurrentClaim = out.CurrentClaim || claimed
			out.CurrentDeclared = out.CurrentDeclared || declared
		} else {
			out.OtherClaim = out.OtherClaim || claimed
			out.OtherDeclared = out.OtherDeclared || declared
		}
	}
	return out, nil
}

func (b *Broker) fileRun(run Run, tool string) (Run, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	live, ok := b.activeRunLocked(run)
	if !ok {
		return Run{}, ErrInactive
	}
	if live.ProjectID == "" || live.WorkspaceMissing != "" || !live.AllowsTool(tool) || !live.AllowsPermission("file_read") || (tool == "apply_patch" && !live.AllowsPermission("file_write")) {
		return Run{}, ErrDenied
	}
	return live, nil
}

// The executor must revalidate filesystem identity and type at publication;
// remote filesystem checks always belong to the bound helper.
func (r Run) fileTarget(rel string) (fileKey, string, error) {
	if len(rel) > 4096 || !fs.ValidPath(rel) || rel == "." || strings.ContainsAny(rel, `\:`) || strings.IndexFunc(rel, unicode.IsControl) >= 0 || ClassifyPath(rel) != PathNormal {
		return fileKey{}, "", ErrDenied
	}
	if IsRemoteRootKey(r.Root) {
		if !r.validSSH() {
			return fileKey{}, "", ErrDenied
		}
		root := r.SSH.CanonicalRoot
		name := strings.TrimRight(root, `/\`) + "/" + rel
		if strings.Contains(root, `\`) {
			name = strings.ReplaceAll(name, "/", `\`)
		}
		return sshKey(r.SSH.AuthorityID, name), name, nil
	}
	if !filepath.IsAbs(r.Root) || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return fileKey{}, "", ErrDenied
	}
	if info, err := os.Lstat(r.Root); err != nil || !info.IsDir() {
		return fileKey{}, "", ErrDenied
	}
	name := filepath.Join(r.Root, filepath.FromSlash(rel))
	prefix := r.Root
	for _, part := range strings.Split(rel, "/") {
		prefix = filepath.Join(prefix, part)
		st, err := os.Lstat(prefix)
		if os.IsNotExist(err) {
			break
		}
		if err != nil || (prefix == name && !st.Mode().IsRegular()) || (prefix != name && !st.IsDir()) {
			return fileKey{}, "", ErrDenied
		}
	}
	return fileKey{path: fileidentity.Local(name)}, name, nil
}

type batchItem struct {
	relative, resource, id string
	key                    fileKey
	file                   *claim
}

// FileBatch holds independent, host-generated file leases. Defer Release(nil)
// immediately; commit only confirmed publications via Release(applied) first.
type FileBatch struct {
	broker *Broker
	run    Run
	items  []batchItem
}

func (f *FileBatch) CallID(relative string) string {
	for _, item := range f.items {
		if item.relative == relative {
			return item.id
		}
	}
	return ""
}

// Release is idempotent. Applied paths retain run ownership, not the gate.
func (f *FileBatch) Release(applied []string) {
	b := f.broker
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, item := range f.items {
		key := f.run.RunID + ":" + item.id
		if l, ok := b.leases[key]; ok && l.file == item.file {
			<-l.gate
			delete(b.leases, key)
			b.finishClaim(l.file, slices.Contains(applied, item.relative))
		}
	}
}

// BeginFiles reserves all paths together, then takes same-run gates in stable
// claim identity order. The caller supplies canonical slash-relative paths.
func (b *Broker) BeginFiles(ctx context.Context, run Run, paths []string) (*FileBatch, error) {
	if len(paths) == 0 || len(paths) > 8 {
		return nil, ErrDenied
	}
	live, err := b.fileRun(run, "apply_patch")
	if err != nil {
		return nil, err
	}
	batch := &FileBatch{broker: b, run: live}
	for _, rel := range paths {
		switch strings.ToLower(path.Base(rel)) {
		case "agents.md", "agents.override.md", "system.md", "append_system.md", "claude.md", "skill.md":
			return nil, ErrDenied
		}
		key, name, err := live.fileTarget(rel)
		if err != nil {
			return nil, err
		}
		batch.items = append(batch.items, batchItem{relative: rel, resource: name, key: key, id: randomID()})
	}
	b.mu.Lock()
	if !b.activeLocked(live) {
		b.mu.Unlock()
		return nil, ErrInactive
	}
	seen := make(map[*claim]bool)
	for i := range batch.items {
		item := &batch.items[i]
		item.file, err = b.reserveLocked(live, item.key, item.resource)
		if err != nil || seen[item.file] {
			for _, reserved := range batch.items[:i+1] {
				b.finishClaim(reserved.file, false)
			}
			b.mu.Unlock()
			if errors.Is(err, ErrClaimed) {
				return nil, ErrClaimed
			}
			if err != nil {
				return nil, err
			}
			return nil, ErrDenied
		}
		seen[item.file] = true
	}
	b.mu.Unlock()
	sort.Slice(batch.items, func(i, j int) bool { return batch.items[i].file.key.path < batch.items[j].file.key.path })
	for i, item := range batch.items {
		if err = ctx.Err(); err == nil {
			err = b.begin(ctx, live, item.id, item.file)
		}
		if err != nil {
			b.mu.Lock()
			for _, pending := range batch.items[i:] {
				b.finishClaim(pending.file, false)
			}
			b.mu.Unlock()
			batch.items = batch.items[:i]
			batch.Release(nil)
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		batch.Release(nil)
		return nil, err
	}
	return batch, nil
}
