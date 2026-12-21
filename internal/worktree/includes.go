package worktree

import (
	"botsteam/internal/permissions"
	"botsteam/internal/safefile"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	includeFileName  = ".worktreeinclude"
	maxIncludeFiles  = 64
	maxIncludeBytes  = 2 << 20
	maxIncludeTotal  = 16 << 20
	maxManifestBytes = 64 << 10
	maxIncludeLines  = 256
)

type SkippedInclude struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}
type include struct {
	path string
	data []byte
}
type includePlan struct {
	files   []include
	skipped []SkippedInclude
	size    int64
}

func (p *includePlan) skip(path, reason string) {
	p.skipped = append(p.skipped, SkippedInclude{path, reason})
}

var credentialName = regexp.MustCompile(`(?i)(^|[./_-])(secret[s]?|credential[s]?|token[s]?|password[s]?|private[_-]?key|auth|api[_-]?key|id_rsa|id_ed25519|id_dsa|id_ecdsa|npmrc|netrc|pypirc|git-credentials|kube|docker)([./_-]|$)|\.(pem|key|pfx|p12|jks|env)$`)
var credentialContent = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY|(?:password|passwd|secret|token|api[_-]?key|authorization|access[_-]?key)["']?\s*[:=]|bearer\s+\S+|(?:gh[pousr]_|github_pat_|sk-|xox[baprs]-)[a-z0-9_-]{12,}|AKIA[A-Z0-9]{16}|://[^/\s:@]+:[^/\s@]+@`)

func validInclude(path string) bool {
	return len(path) <= 1024 && path != "." && fs.ValidPath(path) && filepath.IsLocal(path) && !strings.ContainsAny(path, `\:*?[]{}!`) && strings.IndexFunc(path, unicode.IsControl) < 0 && permissions.ClassifyPath(path) == permissions.PathNormal && !credentialName.MatchString(path)
}
func parents(root *os.Root, path string, create bool) error {
	dir := ""
	parts := strings.Split(path, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		st, err := root.Lstat(dir)
		if create && os.IsNotExist(err) {
			if err = root.Mkdir(dir, 0700); err != nil {
				return err
			}
			st, err = root.Lstat(dir)
		}
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return os.ErrPermission
		}
	}
	return nil
}
func readRegular(root *os.Root, path string, limit int64) ([]byte, error) {
	if err := parents(root, path, false); err != nil {
		return nil, err
	}
	f, err := safefile.OpenRegular(root, filepath.FromSlash(path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() > limit || !singleLink(f, st) {
		return nil, os.ErrPermission
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	after, err := root.Lstat(filepath.FromSlash(path))
	if err != nil || !os.SameFile(st, after) || !singleLink(f, after) || after.Size() != st.Size() || int64(len(data)) != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return nil, os.ErrInvalid
	}
	return data, nil
}
func ignored(ctx context.Context, root, path string) bool {
	out, err := runGit(ctx, root, "check-ignore", "--", path)
	return err == nil && len(out) > 0
}
func planIncludes(ctx context.Context, repo string) (includePlan, error) {
	var p includePlan
	root, err := os.OpenRoot(repo)
	if err != nil {
		return p, err
	}
	defer root.Close()
	raw, err := readRegular(root, includeFileName, maxManifestBytes)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	lines := strings.Split(string(raw), "\n")
	if err != nil || len(lines) > maxIncludeLines || !utf8.Valid(raw) {
		p.skip(includeFileName, "unsafe_manifest")
		return p, nil
	}
	for _, line := range lines {
		path := strings.TrimSuffix(line, "\r")
		if path == "" || strings.HasPrefix(path, "#") {
			continue
		}
		if !validInclude(path) || credentialContent.MatchString(path) {
			if len(path) > 1024 || strings.IndexFunc(path, unicode.IsControl) >= 0 || credentialContent.MatchString(path) || filepath.IsAbs(path) {
				path = includeFileName
			}
			p.skip(path, "protected_or_invalid")
			continue
		}
		if len(p.files) >= maxIncludeFiles {
			p.skip(path, "file_limit")
			continue
		}
		if !ignored(ctx, repo, path) {
			p.skip(path, "not_ignored")
			continue
		}
		data, err := readRegular(root, path, maxIncludeBytes)
		if err != nil {
			p.skip(path, "unsafe_source")
			continue
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || credentialContent.Match(data) {
			p.skip(path, "private_content")
			continue
		}
		if p.size+int64(len(data)) > maxIncludeTotal {
			p.skip(path, "total_limit")
			continue
		}
		p.files = append(p.files, include{path, data})
		p.size += int64(len(data))
	}
	return p, ctx.Err()
}
func (p *includePlan) copy(ctx context.Context, repo, wt string) ([]string, error) {
	var copied []string
	src, err := os.OpenRoot(repo)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	dst, err := os.OpenRoot(wt)
	if err != nil {
		return nil, err
	}
	defer dst.Close()
	for _, item := range p.files {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		path := item.path
		current, err := readRegular(src, path, maxIncludeBytes)
		if err != nil || !bytes.Equal(current, item.data) || !ignored(ctx, repo, path) {
			p.skip(path, "source_changed")
			continue
		}
		if !ignored(ctx, wt, path) {
			p.skip(path, "tracked_or_not_ignored")
			continue
		}
		if err := parents(dst, path, true); err != nil {
			if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) {
				p.skip(path, "unsafe_parent")
				continue
			}
			return copied, err
		}
		f, err := dst.OpenFile(filepath.FromSlash(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			p.skip(path, "target_exists")
			continue
		}
		if err != nil {
			return copied, err
		}
		n, err := f.Write(item.data)
		if err == nil && n != len(item.data) {
			err = io.ErrShortWrite
		}
		if err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return copied, err
		}
		written, err := readRegular(dst, path, maxIncludeBytes)
		if err != nil || !bytes.Equal(written, item.data) {
			return copied, ErrIdentity
		}
		copied = append(copied, path)
	}
	return copied, ctx.Err()
}
