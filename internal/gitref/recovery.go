package gitref

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SamePath accepts Git's slash spelling, but a case alias must resolve to
// the same object even on Windows (directories can be case sensitive).
func SamePath(a, b string) bool {
	a, b = filepath.FromSlash(a), filepath.FromSlash(b)
	if a == b {
		return true
	}
	if runtime.GOOS != "windows" || !strings.EqualFold(a, b) {
		return false
	}
	x, err := os.Lstat(a)
	if err != nil {
		return false
	}
	y, err := os.Lstat(b)
	return err == nil && os.SameFile(x, y)
}

const RecoveryPrefix = "refs/botsteam/recovery/"

type RestoreState struct {
	Identity, Head, Index, CommonDir string
	Linked, Detached                 bool
}

// No worktree diff, clean filters or real-index refresh. Index identity uses
// staged entries, not stat-cache bytes that an unrelated git status may refresh.
func InspectRestore(ctx context.Context, dir string) (RestoreState, error) {
	var st RestoreState
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(root) {
		return st, ErrNotGit
	}
	raw, err := runGit(ctx, root, nil, 16384, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir", "--verify", "HEAD^{commit}")
	if err != nil {
		return st, err
	}
	st, gitDir, err := parseCheckout(root, raw)
	if err != nil {
		return st, err
	}
	for _, name := range []string{"index.lock", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer"} {
		if _, err := os.Lstat(filepath.Join(gitDir, name)); !os.IsNotExist(err) {
			return st, errors.New("repository has unfinished operations")
		}
	}
	index, err := runGit(ctx, root, nil, 32<<20, "ls-files", "-v", "--stage", "-z")
	if err != nil {
		return st, err
	}
	st.Index = fmt.Sprintf("%x", sha256.Sum256(index))
	for len(index) > 0 {
		line, rest, ok := bytes.Cut(index, []byte{0})
		header, _, tab := bytes.Cut(line, []byte{'\t'})
		if !ok || !tab || !bytes.HasPrefix(header, []byte("H ")) || !bytes.HasSuffix(header, []byte(" 0")) {
			return st, errors.New("conflicted or special index entry")
		}
		index = rest
	}
	// diff-index --cached reads the index and HEAD only, never the live files.
	if _, err := runGit(ctx, root, nil, 128, "diff-index", "--cached", "--quiet", "--no-ext-diff", "--no-textconv", "HEAD", "--"); err != nil {
		return st, errors.New("staged changes")
	}
	return st, nil
}

// The immutable pre-publication tree already contains the exact bytes verified
// against the native receipts. Pin both sides independently of ordinary turn GC.
func ProtectRecovery(ctx context.Context, root, id, current, target string) error {
	if !safeTaskID.MatchString(id) || len(current) != 40 || len(target) != 40 || !safeCommit.MatchString(current) || !safeCommit.MatchString(target) {
		return ErrBadRef
	}
	prefix := RecoveryPrefix + id
	script := fmt.Sprintf("create %s %s\ncreate %s %s\n", prefix, current, prefix+"-target", target)
	if _, err := runGitInput(ctx, root, nil, strings.NewReader(script), 1024, "update-ref", "--no-deref", "--stdin"); err != nil {
		return err
	}
	return VerifyRecovery(ctx, root, id, current, target)
}
func VerifyRecovery(ctx context.Context, root, id, current, target string) error {
	if !safeTaskID.MatchString(id) {
		return ErrBadRef
	}
	for suffix, want := range map[string]string{"": current, "-target": target} {
		if got, ok := ResolveRef(ctx, root, RecoveryPrefix+id+suffix+"^{tree}"); !ok || got != want {
			return ErrBadRef
		}
	}
	return nil
}

func RestoreModes(ctx context.Context, root, tree string) (map[string]string, error) {
	if len(tree) != 40 || !safeCommit.MatchString(tree) {
		return nil, ErrBadRef
	}
	raw, err := runGit(ctx, root, nil, 32<<20, "ls-tree", "-rz", tree)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, item := range strings.Split(string(raw), "\x00") {
		if item == "" {
			continue
		}
		header, name, ok := strings.Cut(item, "\t")
		if !ok || len(header) < 6 {
			return nil, ErrBadRef
		}
		m[name] = header[:6]
	}
	return m, nil
}

// Refuse paths with content conversions: a tree blob need not be a byte-for-byte
// representation of a working file. check-attr does not invoke the filter.
func RawRestorePaths(ctx context.Context, dir string, paths []string) (map[string]bool, error) {
	input := strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	raw, err := runGitInput(ctx, dir, nil, input, maxOutputBytes, "check-attr", "-z", "--stdin", "filter", "working-tree-encoding", "ident", "eol", "text")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(string(raw), "\x00")
	if len(fields) != len(paths)*15+1 {
		return nil, ErrBadRef
	}
	result := map[string]bool{}
	for i, path := range paths {
		ok := true
		for j := range 5 {
			offset := i*15 + j*3
			if fields[offset] != path {
				return nil, ErrBadRef
			}
			value := fields[offset+2]
			if value != "unspecified" && value != "unset" {
				ok = false
			}
		}
		result[path] = ok
	}
	return result, nil
}
