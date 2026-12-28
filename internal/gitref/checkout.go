package gitref

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// InspectCheckout verifies identity and HEAD without assuming a clean index.
func InspectCheckout(ctx context.Context, dir string) (RestoreState, string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(root) {
		return RestoreState{}, "", ErrNotGit
	}
	raw, err := ManagedGit(ctx, root, nil, 16384, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir", "--verify", "HEAD^{commit}")
	if err != nil {
		return RestoreState{}, "", err
	}
	return parseCheckout(root, raw)
}

func parseCheckout(root string, raw []byte) (RestoreState, string, error) {
	return parseCheckoutHead(root, raw, false)
}

func parseCheckoutHead(root string, raw []byte, unborn bool) (RestoreState, string, error) {
	var st RestoreState
	parts := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n"), "\n")
	if len(parts) != 4 || !SamePath(parts[0], root) || !(safeCommit.MatchString(parts[3]) || unborn && parts[3] == "") {
		return st, "", ErrNotGit
	}
	h := sha256.New()
	for i, line := range parts[:3] {
		name := filepath.FromSlash(line)
		if !filepath.IsAbs(name) || filepath.Clean(name) != name {
			return st, "", ErrNotGit
		}
		if runtime.GOOS == "windows" {
			real, err := filepath.EvalSymlinks(name)
			if err != nil || !SamePath(real, name) {
				return st, "", ErrNotGit
			}
			name = real
		}
		parts[i] = name
		info, err := os.Lstat(name)
		if err != nil || !info.IsDir() {
			return st, "", ErrNotGit
		}
		id, err := restoreFileID(name, info)
		if err != nil {
			return st, "", ErrNotGit
		}
		fmt.Fprintf(h, "%s\x00%s\x00", name, id)
	}
	st.Identity = fmt.Sprintf("%x", h.Sum(nil))
	st.CommonDir = parts[2]
	st.Linked = !SamePath(parts[1], parts[2])
	dotGit := filepath.Join(root, ".git")
	if info, err := os.Lstat(dotGit); err != nil || (!st.Linked && !info.IsDir()) || (st.Linked && !info.Mode().IsRegular()) {
		return st, "", ErrNotGit
	}
	if st.Linked {
		link := filepath.Join(parts[1], "gitdir")
		if info, err := os.Lstat(link); err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return st, "", ErrNotGit
		}
		back, err := os.ReadFile(link)
		if err != nil {
			return st, "", err
		}
		actual, err := filepath.EvalSymlinks(filepath.FromSlash(strings.TrimSuffix(strings.TrimSuffix(string(back), "\n"), "\r")))
		if err != nil || !SamePath(actual, dotGit) {
			return st, "", ErrNotGit
		}
	}
	headPath := filepath.Join(parts[1], "HEAD")
	if info, err := os.Lstat(headPath); err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return st, "", ErrBadRef
	}
	head, err := os.ReadFile(headPath)
	if err != nil {
		return st, "", err
	}
	ref := strings.TrimSpace(string(head))
	st.Detached = !unborn && ref == parts[3]
	if !st.Detached && !strings.HasPrefix(ref, "ref: refs/heads/") {
		return st, "", ErrBadRef
	}
	st.Head = parts[3] + ":" + ref
	return st, parts[1], nil
}
