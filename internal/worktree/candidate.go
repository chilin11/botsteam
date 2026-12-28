package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"botsteam/internal/gitref"
	"botsteam/internal/safefile"
)

var ErrStale = errors.New("preview_stale")
var ErrBranch = errors.New("invalid_branch_name")
var ErrBranchExists = errors.New("branch_exists")
var ErrConflict = errors.New("merge_conflict")
var ErrTargetHead = errors.New("target_head_changed")
var ErrTargetBranch = errors.New("target_branch_changed")

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func gitLine(ctx context.Context, root string, args ...string) (string, error) {
	out, err := runGit(ctx, root, args...)
	return strings.TrimSuffix(string(out), "\n"), err
}
func names(ctx context.Context, root string, args ...string) ([]string, error) {
	raw, err := runGit(ctx, root, args...)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	if raw[len(raw)-1] != 0 || !utf8.Valid(raw) {
		return nil, ErrState
	}
	return strings.Split(string(raw[:len(raw)-1]), "\x00"), nil
}
func listOther(ctx context.Context, root string, ignored bool) ([]string, error) {
	args := []string{"ls-files", "--others", "--exclude-standard", "-z"}
	if ignored {
		args = append(args, "--ignored")
	}
	return names(ctx, root, args...)
}
func changedNames(ctx context.Context, root, from, to string) ([]string, error) {
	return names(ctx, root, "diff-tree", "--no-commit-id", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-r", "-z", from, to, "--")
}
func indexWitness(ctx context.Context, root string) (string, error) {
	raw, err := runGit(ctx, root, "ls-files", "-v", "--stage", "-z")
	if err != nil {
		return "", err
	}
	for _, item := range bytes.Split(raw, []byte{0}) {
		if len(item) == 0 {
			continue
		}
		header, _, ok := bytes.Cut(item, []byte{'\t'})
		if bytes.Contains(header, []byte(" 160000 ")) {
			return "", ErrGitlink
		}
		if !ok || (!bytes.HasPrefix(header, []byte("H 100644 ")) && !bytes.HasPrefix(header, []byte("H 100755 "))) || !bytes.HasSuffix(header, []byte(" 0")) {
			return "", ErrState
		}
	}
	return digest(raw), nil
}

// Walk independently of Git: a nested repository, special file, or an
// unenumerated ignored file must never disappear under a force removal.
func manifest(ctx context.Context, root string) (string, []string, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", nil, err
	}
	defer dir.Close()
	h := sha256.New()
	var paths []string
	err = fs.WalkDir(dir.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if path == "." || path == ".git" {
			return nil
		}
		if !utf8.ValidString(path) || strings.EqualFold(d.Name(), ".git") || strings.ContainsAny(path, "\r\n") || len(paths) >= 100000 {
			return ErrState
		}
		if d.IsDir() {
			fmt.Fprintf(h, "dir\x00%s\x00", path)
			return nil
		}
		f, err := safefile.OpenRegular(dir, filepath.FromSlash(path))
		if err != nil {
			return ErrState
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !singleLink(f, st) || st.Mode()&(os.ModeSticky|os.ModeSetuid|os.ModeSetgid) != 0 {
			return ErrState
		}
		fmt.Fprintf(h, "%s\x00%d:%d\x00", path, st.Mode(), st.Size())
		n, err := io.Copy(h, f)
		if err != nil {
			return err
		}
		after, err := dir.Lstat(filepath.FromSlash(path))
		if err != nil || !os.SameFile(st, after) || n != st.Size() || after.Size() != n || !st.ModTime().Equal(after.ModTime()) || st.Mode() != after.Mode() {
			return ErrStale
		}
		paths = append(paths, path)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), paths, err
}
func safeAttributes(ctx context.Context, root string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	attrs := []string{"filter", "working-tree-encoding", "ident", "eol", "text", "merge"}
	raw, err := gitref.ManagedGit(ctx, root, strings.NewReader(strings.Join(paths, "\x00")+"\x00"), 32<<20, append([]string{"check-attr", "-z", "--stdin"}, attrs...)...)
	if err != nil {
		return err
	}
	for _, p := range paths {
		for _, attr := range attrs {
			path, next, ok := bytes.Cut(raw, []byte{0})
			key, next, k := bytes.Cut(next, []byte{0})
			val, next, v := bytes.Cut(next, []byte{0})
			if !ok || !k || !v || string(path) != p || string(key) != attr || string(val) != "unspecified" && string(val) != "unset" {
				return ErrUnsafe
			}
			raw = next
		}
	}
	if len(raw) != 0 {
		return ErrState
	}
	return nil
}
func candidate(ctx context.Context, root string, paths, ignored []string, plan *FinishPlan) (string, error) {
	tmp, err := os.MkdirTemp("", "bt-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	index := filepath.Join(tmp, "index")
	git := func(args ...string) ([]byte, error) {
		return gitref.ManagedPlumbing(ctx, root, nil, 32<<20, index, 0, args...)
	}
	// Start from the actual staging set, including forced additions and staged deletions.
	entries, err := runGit(ctx, root, "ls-files", "--stage", "-z")
	if err != nil {
		return "", err
	}
	if _, err = git("read-tree", "--empty"); err != nil {
		return "", err
	}
	if _, err = gitref.ManagedPlumbing(ctx, root, bytes.NewReader(entries), 1024, index, 0, "update-index", "-z", "--index-info"); err != nil {
		return "", ErrState
	}
	stage, err := git("write-tree")
	if err != nil {
		return "", err
	}
	plan.StagedTree = strings.TrimSpace(string(stage))
	if _, err = git("-c", "core.filemode=true", "add", "-A", "--", "."); err != nil {
		return "", err
	}
	raw, err := git("write-tree")
	if err != nil {
		return "", err
	}
	tree := strings.TrimSpace(string(raw))
	files, err := names(ctx, root, "ls-tree", "-r", "--name-only", "-z", tree)
	if err != nil {
		return "", err
	}
	accounted := map[string]bool{}
	for _, p := range files {
		accounted[p] = true
	}
	for _, p := range ignored {
		if accounted[p] {
			return "", ErrState
		}
		accounted[p] = true
	}
	if len(accounted) != len(paths) {
		return "", ErrState
	}
	for _, p := range paths {
		if !accounted[p] {
			return "", ErrState
		}
	}
	if _, err = estimateCheckout(ctx, root, tree); err != nil {
		return "", err
	}
	return tree, nil
}
func commitTree(ctx context.Context, root, tree string, stamp int64, parents ...string) (string, error) {
	args := []string{"commit-tree", "--no-gpg-sign", tree}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	raw, err := gitref.ManagedPlumbing(ctx, root, strings.NewReader("BotsTeam workspace delivery\n"), 256, "", stamp, args...)
	return strings.TrimSpace(string(raw)), err
}
