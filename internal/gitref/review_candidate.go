package gitref

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/safefile"
)

// Only an explicit Git negative with no repository marker can enable the
// legacy non-Git path. Missing executables and damaged checkouts are unknown.
func ConfirmNonGit(ctx context.Context, dir string) bool {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(root) {
		return false
	}
	for d := root; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); !os.IsNotExist(err) {
			return false
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	_, err = runGit(ctx, root, nil, 256, "rev-parse", "--is-inside-work-tree")
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 128 && strings.Contains(err.Error(), "fatal: not a git repository") && ctx.Err() == nil
}

// ReviewCandidate constructs an unreferenced tree from raw bytes. Never use
// git add: attributes could change between a filter check and staging.
func ReviewCandidate(ctx context.Context, root, parentID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if !safeTaskID.MatchString(parentID) {
		return "", ErrBadRef
	}
	st, err := InspectRestore(ctx, root)
	if err != nil {
		return "", err
	}
	before, ok := ResolveRef(ctx, root, RefPrefix+parentID+"/before^{tree}")
	if !ok {
		return "", ErrBadRef
	}
	cfg, err := runGit(ctx, root, nil, 1<<20, "config", "--null", "--list")
	if err != nil {
		return "", err
	}
	for entry := range strings.SplitSeq(string(cfg), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		if strings.HasPrefix(key, "filter.") || key == "core.autocrlf" && value != "false" || key == "core.sparsecheckout" && value != "false" {
			return "", ErrBadRef
		}
	}
	list, err := runGit(ctx, root, nil, maxOutputBytes, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return "", err
	}
	var paths []string
	for name := range strings.SplitSeq(string(list), "\x00") {
		if name == "" {
			continue
		}
		if !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:") {
			return "", ErrBadRef
		}
		paths = append(paths, name)
	}
	if len(paths) > 0 {
		raw, err := RawRestorePaths(ctx, root, paths)
		if err != nil {
			return "", err
		}
		for _, name := range paths {
			if !raw[name] {
				return "", ErrBadRef
			}
		}
		input := strings.NewReader(strings.Join(paths, "\x00") + "\x00")
		legacy, err := runGitInput(ctx, root, nil, input, maxOutputBytes, "check-attr", "-z", "--stdin", "crlf")
		if err != nil {
			return "", err
		}
		fields := strings.Split(string(legacy), "\x00")
		if len(fields) != len(paths)*3+1 {
			return "", ErrBadRef
		}
		for i, name := range paths {
			if fields[3*i] != name || fields[3*i+2] != "unspecified" && fields[3*i+2] != "unset" {
				return "", ErrBadRef
			}
		}
	}
	base, err := runGit(ctx, root, nil, 32<<20, "ls-tree", "-rz", before)
	if err != nil {
		return "", err
	}
	known := map[string]string{}
	for item := range strings.SplitSeq(string(base), "\x00") {
		if item == "" {
			continue
		}
		header, name, ok := strings.Cut(item, "\t")
		fields := strings.Fields(header)
		if !ok || len(fields) != 3 || fields[1] != "blob" {
			return "", ErrBadRef
		}
		known[name] = fields[2]
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	var index bytes.Buffer
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		mode, oid, err := candidateBlob(ctx, root, dir, name, known[name])
		if err != nil {
			return "", err
		}
		if oid != "" {
			fmt.Fprintf(&index, "%s %s\t%s\x00", mode, oid, name)
		}
	}
	tmp, err := os.MkdirTemp("", "botsteam-review-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	if _, err = runGitInput(ctx, root, env, &index, 256, "-c", "core.splitIndex=false", "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	out, err := runGit(ctx, root, env, 256, "-c", "core.splitIndex=false", "write-tree")
	if err != nil {
		return "", err
	}
	tree := strings.TrimSpace(string(out))
	if len(tree) != 40 || !safeCommit.MatchString(tree) {
		return "", ErrBadRef
	}
	if now, err := InspectRestore(ctx, root); err != nil || now != st {
		return "", ErrBadRef
	}
	if current, ok := ResolveRef(ctx, root, RefPrefix+parentID+"/before^{tree}"); !ok || current != before {
		return "", ErrBadRef
	}
	return tree, ctx.Err()
}

func candidateBlob(ctx context.Context, root string, dir *os.Root, name, known string) (string, string, error) {
	for p := filepath.Dir(name); p != "."; p = filepath.Dir(p) {
		info, err := dir.Lstat(p)
		if os.IsNotExist(err) {
			return "", "", nil
		}
		if err != nil || !info.IsDir() {
			return "", "", ErrBadRef
		}
	}
	file, err := safefile.OpenRegular(dir, name)
	if os.IsNotExist(err) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > 32<<20 {
		return "", "", ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, info.Size()+1))
	if err != nil {
		return "", "", err
	}
	now, err := dir.Lstat(name)
	if err != nil || !os.SameFile(info, now) || info.Mode() != now.Mode() || !now.ModTime().Equal(info.ModTime()) || info.Size() != int64(len(data)) || now.Size() != info.Size() {
		return "", "", ErrBadRef
	}
	mode := "100644"
	if info.Mode()&0100 != 0 {
		mode = "100755"
	}
	// Reuse baseline objects without a Git subprocess per unchanged file.
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	oid := fmt.Sprintf("%x", h.Sum(nil))
	if known != oid {
		out, err := runGitInput(ctx, root, nil, bytes.NewReader(data), 256, "hash-object", "-w", "--no-filters", "--stdin")
		if err != nil {
			return "", "", err
		}
		if strings.TrimSpace(string(out)) != oid {
			return "", "", ErrBadRef
		}
	}
	return mode, oid, nil
}
