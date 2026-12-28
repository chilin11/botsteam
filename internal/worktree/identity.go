package worktree

import (
	"botsteam/internal/gitref"
	"botsteam/internal/safefile"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	ErrIdentity    = errors.New("workspace_binding_changed")
	ErrDirty       = errors.New("main_workspace_dirty")
	ErrUnsafe      = errors.New("unsafe_content_conversion")
	ErrState       = errors.New("unsupported_git_state")
	ErrPaused      = fmt.Errorf("%w: merge_or_rebase_in_progress", ErrState)
	ErrGitlink     = fmt.Errorf("%w: submodule_gitlink_present", ErrState)
	ErrObstructed  = fmt.Errorf("%w: obstructing_local_files", ErrDirty)
	ErrUnavailable = fmt.Errorf("%w: workspace_storage_unavailable", ErrIdentity)
	ErrExists      = errors.New("workspace_exists")
)

func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return gitref.ManagedGit(ctx, dir, nil, 32<<20, args...)
}

func (m *Manager) projectDir(project string, create bool) (string, error) {
	if !safeScope.MatchString(project) || !filepath.IsLocal(project) || !filepath.IsAbs(m.baseDir) {
		return "", ErrBadName
	}
	data := filepath.Dir(m.baseDir)
	if err := checkStorage(data); err != nil {
		return "", err
	}
	if st, err := os.Lstat(data); err != nil || !st.IsDir() {
		return "", ErrUnavailable
	}
	root, err := filepath.EvalSymlinks(data)
	if err != nil {
		return "", err
	}
	for _, part := range []string{"worktrees", project} {
		root = filepath.Join(root, part)
		if create {
			err = safefile.EnsurePrivateDir(root)
		} else {
			err = safefile.CheckPrivateDir(root)
		}
		if err != nil {
			return "", err
		}
		if real, err := filepath.EvalSymlinks(root); err != nil || !gitref.SamePath(real, root) {
			return "", ErrIdentity
		}
	}
	return root, nil
}

func checkout(ctx context.Context, root string) (gitref.RestoreState, string, error) {
	st, dir, err := gitref.InspectCheckout(ctx, root)
	if err != nil {
		return st, "", errors.Join(ErrNotGit, err)
	}
	if len(st.Head) < 41 || st.Head[40] != ':' {
		return st, "", ErrState
	}
	for _, path := range []string{dir, st.CommonDir, filepath.Join(st.CommonDir, "worktrees")} {
		real, err := filepath.EvalSymlinks(path)
		if err != nil && os.IsNotExist(err) && path == filepath.Join(st.CommonDir, "worktrees") {
			if _, e := os.Lstat(path); os.IsNotExist(e) {
				continue
			}
		}
		if err != nil || !gitref.SamePath(real, path) {
			return st, "", ErrIdentity
		}
	}
	if st.Linked {
		if !gitref.SamePath(filepath.Dir(dir), filepath.Join(st.CommonDir, "worktrees")) {
			return st, "", ErrIdentity
		}
		for name, want := range map[string]string{filepath.Join(root, ".git"): dir, filepath.Join(dir, "gitdir"): filepath.Join(root, ".git")} {
			info, err := os.Lstat(name)
			if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
				return st, "", ErrIdentity
			}
			raw, err := os.ReadFile(name)
			got := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
			if name == filepath.Join(root, ".git") {
				var ok bool
				got, ok = strings.CutPrefix(got, "gitdir: ")
				if !ok {
					return st, "", ErrIdentity
				}
			}
			if err != nil || !gitref.SamePath(got, want) {
				return st, "", ErrIdentity
			}
		}
	} else if !gitref.SamePath(dir, filepath.Join(root, ".git")) {
		return st, "", ErrIdentity
	}
	return st, dir, nil
}

func registered(ctx context.Context, repo, path string) (head string, detached bool, err error) {
	raw, err := runGit(ctx, repo, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", false, err
	}
	found := false
	for _, chunk := range bytes.Split(raw, []byte{0, 0}) {
		parts := bytes.Split(chunk, []byte{0})
		listed, ok := strings.CutPrefix(string(parts[0]), "worktree ")
		if !ok {
			continue
		}
		if !gitref.SamePath(listed, path) {
			// A stale registration has no object for SameFile. Never reuse it.
			if runtime.GOOS == "windows" && strings.EqualFold(filepath.FromSlash(listed), path) {
				return "", false, ErrIdentity
			}
			continue
		}
		if found {
			return "", false, ErrIdentity
		}
		found = true
		for _, line := range parts[1:] {
			if bytes.HasPrefix(line, []byte("HEAD ")) {
				head = string(line[5:])
			}
			if string(line) == "detached" {
				detached = true
			}
		}
		if head == "" {
			return "", false, ErrIdentity
		}
	}
	return head, detached, nil
}

func inspect(ctx context.Context, repo, path string, main gitref.RestoreState) (gitref.RestoreState, error) {
	var zero gitref.RestoreState
	if real, err := filepath.EvalSymlinks(path); err != nil || !gitref.SamePath(real, path) || gitref.SamePath(repo, path) {
		return zero, ErrIdentity
	}
	head, detached, err := registered(ctx, repo, path)
	if err != nil {
		return zero, err
	}
	if head == "" || !detached {
		return zero, ErrIdentity
	}
	st, _, err := checkout(ctx, path)
	if err != nil {
		return zero, err
	}
	if !st.Linked || !st.Detached || !gitref.SamePath(st.CommonDir, main.CommonDir) || st.Head[:40] != head || st.Identity == main.Identity {
		return zero, ErrIdentity
	}
	return st, nil
}

// Only commands that can read live files or check out blobs require a clean
// operation state. A staged edit does not invalidate worktree identity.
func safeConfig(ctx context.Context, root, dir string) error {
	if err := checkPaused(dir); err != nil {
		return err
	}
	for _, name := range []string{"CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer", "index.lock", "BISECT_START"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			return ErrState
		}
	}
	raw, err := runGit(ctx, root, "config", "--name-only", "--list", "-z")
	if err != nil {
		return err
	}
	for _, key := range strings.Split(strings.ToLower(string(raw)), "\x00") {
		if key == "core.autocrlf" {
			value, err := runGit(ctx, root, "config", "--get", "core.autocrlf")
			if err != nil || strings.TrimSpace(string(value)) != "false" {
				return ErrUnsafe
			}
		}
		switch key {
		case "diff.external", "core.sparsecheckout", "core.worktree", "extensions.partialclone", "core.alternaterefscommand", "core.gitproxy":
			return ErrUnsafe
		}
		if strings.HasPrefix(key, "filter.") || strings.HasPrefix(key, "includeif.") || strings.HasSuffix(key, ".promisor") ||
			strings.HasPrefix(key, "merge.") && strings.HasSuffix(key, ".driver") ||
			strings.HasPrefix(key, "diff.") && (strings.HasSuffix(key, ".textconv") || strings.HasSuffix(key, ".command")) {
			return ErrUnsafe
		}
	}
	return nil
}

func clean(ctx context.Context, root string, ignored bool) error {
	index, err := runGit(ctx, root, "ls-files", "-v", "--stage", "-z")
	if err != nil {
		return err
	}
	for _, item := range bytes.Split(index, []byte{0}) {
		if len(item) == 0 {
			continue
		}
		header, _, ok := bytes.Cut(item, []byte{'\t'})
		if bytes.Contains(header, []byte(" 160000 ")) {
			return ErrGitlink
		}
		if !ok || !bytes.HasPrefix(header, []byte("H ")) || !bytes.HasSuffix(header, []byte(" 0")) {
			return ErrState
		}
	}
	args := []string{"status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none"}
	if ignored {
		args = append(args, "--ignored")
	}
	out, err := runGit(ctx, root, args...)
	if err != nil {
		return err
	}
	if len(out) != 0 {
		return ErrDirty
	}
	return nil
}

func checkPaused(dir string) error {
	for _, name := range []string{"MERGE_HEAD", "AUTO_MERGE", "MERGE_AUTOSTASH", "REBASE_HEAD", "rebase-apply", "rebase-merge"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			return ErrPaused
		}
	}
	return nil
}

func removalSafety(ctx context.Context, root string) error {
	// A staged deletion can hide a gitlink from both the index and status.
	raw, err := runGit(ctx, root, "ls-tree", "-rz", "HEAD")
	if err != nil {
		return err
	}
	for len(raw) > 0 {
		entry, rest, ok := bytes.Cut(raw, []byte{0})
		if !ok {
			return ErrState
		}
		if bytes.HasPrefix(entry, []byte("160000 ")) {
			return ErrGitlink
		}
		raw = rest
	}
	killed, err := runGit(ctx, root, "ls-files", "--killed", "-z")
	if err != nil {
		return err
	}
	if len(killed) != 0 {
		return ErrObstructed
	}
	return nil
}
