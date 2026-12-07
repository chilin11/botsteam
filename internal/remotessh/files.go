package remotessh

import (
	"botsteam/internal/permissions"
	"botsteam/internal/search"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

const MaxTextBytes = 512 * 1024

var ruleNames = []string{"AGENTS.md", "AGENTS.override.md", "SYSTEM.md", "APPEND_SYSTEM.md"}

func digest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func relative(p string, allowRoot bool) error {
	if allowRoot && (p == "" || p == ".") {
		return nil
	}
	if p == "" || len(p) > 4096 || strings.ContainsAny(p, "\\\x00\r\n:") || strings.HasPrefix(p, "/") {
		return ErrEscape
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return ErrEscape
		}
	}
	return nil
}

type FileWorkspace struct {
	mu     sync.Mutex
	native nativeRoot
	ref    WorkspaceRef
}

// OpenFileWorkspace is the helper-side executor. All access uses pinned,
// no-follow directory handles, not RealPath+prefix checks. Private helper
// storage and its parents/children cannot be opened as project workspaces.
func OpenFileWorkspace(absolute, private string) (*FileWorkspace, error) {
	if !filepath.IsAbs(absolute) || strings.HasPrefix(absolute, `\\`) || strings.HasPrefix(absolute, "//") {
		return nil, ErrEscape
	}
	canonical, e := filepath.EvalSymlinks(absolute)
	if e != nil {
		return nil, e
	}
	if private != "" {
		p, e := filepath.EvalSymlinks(private)
		if e != nil {
			return nil, e
		}
		if overlaps(canonical, p) {
			return nil, errors.New("helper private storage cannot overlap workspace")
		}
	}
	native, id, e := openNativeRoot(canonical)
	if e != nil {
		return nil, e
	}
	flavor := "posix"
	if runtime.GOOS == "windows" {
		flavor = "windows"
	}
	return &FileWorkspace{native: native, ref: WorkspaceRef{Kind: "ssh", RemoteOS: runtime.GOOS, PathFlavor: flavor, CanonicalRoot: canonical, RootIdentity: id}}, nil
}
func overlaps(a, b string) bool {
	r, e := filepath.Rel(a, b)
	if e == nil && (r == "." || r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))) {
		return true
	}
	r, e = filepath.Rel(b, a)
	return e == nil && (r == "." || r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)))
}

// CheckPrivateDirectory verifies existing private storage without creating it.
// Windows checks owner/DACL and reparse points rather than POSIX mode bits.
func CheckPrivateDirectory(path string) error { return checkPrivate(path, true) }

func (w *FileWorkspace) Ref() WorkspaceRef { return w.ref }
func (w *FileWorkspace) Close() error      { w.mu.Lock(); defer w.mu.Unlock(); return w.native.close() }
func (w *FileWorkspace) List(ctx context.Context, p string) ([]FileEntry, error) {
	return w.list(ctx, p, false)
}
func (w *FileWorkspace) list(ctx context.Context, p string, credentialSafe bool) ([]FileEntry, error) {
	if credentialSafe && permissions.ClassifyPath(p) != permissions.PathNormal {
		return nil, ErrEscape
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if e := relative(p, true); e != nil {
		return nil, e
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	entries, e := w.native.list(p, credentialSafe)
	if e != nil {
		return nil, e
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}
func (w *FileWorkspace) CheckCredentialPath(ctx context.Context, p string, mayCreate bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if relative(p, false) != nil || permissions.ClassifyPath(p) != permissions.PathApprovalOnce {
		return ErrEscape
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.native.checkCredentialPath(p, mayCreate)
}

func (w *FileWorkspace) read(p string) (FileSnapshot, error) {
	f, e := w.native.read(p)
	if e != nil {
		return FileSnapshot{}, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return FileSnapshot{}, e
	}
	if !st.Mode().IsRegular() {
		return FileSnapshot{}, ErrEscape
	}
	if st.Size() > MaxTextBytes {
		return FileSnapshot{}, errors.New("text exceeds 512 KiB")
	}
	b, e := io.ReadAll(io.LimitReader(f, MaxTextBytes+1))
	if e != nil {
		return FileSnapshot{}, e
	}
	if len(b) > MaxTextBytes || !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
		return FileSnapshot{}, errors.New("file is oversized or not UTF-8 text")
	}
	return FileSnapshot{Path: p, Content: string(b), Version: digest(b)}, nil
}
func (w *FileWorkspace) Read(ctx context.Context, p string) (FileSnapshot, error) {
	if e := ctx.Err(); e != nil {
		return FileSnapshot{}, e
	}
	if e := relative(p, false); e != nil {
		return FileSnapshot{}, e
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.read(p)
}

// Search runs native grep/find through an identity-checked workspace handle.
// The filesystem withholds protected paths and never resolves links.
func (w *FileWorkspace) Search(ctx context.Context, tool string, req search.GrepRequest) (any, error) {
	if tool != "grep" && tool != "find" {
		return nil, fmt.Errorf("%w: unknown search tool", search.ErrInvalid)
	}
	root, e := openSearchRoot(w.ref.CanonicalRoot, w.ref.RootIdentity)
	if e != nil {
		return nil, e
	}
	defer root.close()
	return search.Run(ctx, root, tool, req, nil)
}

// ReadChunk returns raw bytes of one root-confined regular file for a user
// download. It follows the same no-symlink walk as Read, bounds each range and
// fails with ErrConflict if the file changes while the range is read.
func (w *FileWorkspace) ReadChunk(ctx context.Context, p string, offset int64, length int) (FileChunk, error) {
	if e := ctx.Err(); e != nil {
		return FileChunk{}, e
	}
	if e := relative(p, false); e != nil {
		return FileChunk{}, e
	}
	if offset < 0 || length <= 0 {
		return FileChunk{}, errors.New("invalid byte range")
	}
	if length > MaxChunkBytes {
		length = MaxChunkBytes
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	f, e := w.native.read(p)
	if e != nil {
		return FileChunk{}, e
	}
	defer f.Close()
	before, e := f.Stat()
	if e != nil {
		return FileChunk{}, e
	}
	if !before.Mode().IsRegular() {
		return FileChunk{}, ErrEscape
	}
	if offset > before.Size() {
		return FileChunk{}, errors.New("byte range beyond end of file")
	}
	if remaining := before.Size() - offset; int64(length) > remaining {
		length = int(remaining)
	}
	data := make([]byte, length)
	n, e := f.ReadAt(data, offset)
	if e != nil && !(errors.Is(e, io.EOF) && n == length) {
		return FileChunk{}, e
	}
	after, e := f.Stat()
	if e != nil {
		return FileChunk{}, e
	}
	if fileIdentity(after) != fileIdentity(before) {
		return FileChunk{}, ErrConflict
	}
	return FileChunk{Path: p, Size: before.Size(), Identity: fileIdentity(before), Mode: uint32(before.Mode().Perm()), Modified: before.ModTime().UTC(), Offset: offset, Data: data[:n]}, nil
}

// WriteChunk appends one ordered piece of a new upload. Only files inside
// UploadDir can be written, the destination is never replaced, and the bytes
// are published only after the whole file matches the client's SHA-256.
func (w *FileWorkspace) WriteChunk(ctx context.Context, c UploadChunk) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := relative(c.Path, false); e != nil {
		return e
	}
	if !strings.HasPrefix(c.Path, UploadDir+"/") || strings.Count(c.Path, "/") > 8 {
		return fmt.Errorf("%w: uploads are limited to %s/", ErrEscape, UploadDir)
	}
	if !validUploadToken(c.Token) {
		return errors.New("invalid upload token")
	}
	if !c.Abort {
		if c.Total < 1 || c.Total > MaxUploadBytes || c.Offset < 0 || len(c.Data) == 0 || len(c.Data) > MaxChunkBytes || c.Offset+int64(len(c.Data)) > c.Total {
			return errors.New("invalid upload range")
		}
		if c.Offset+int64(len(c.Data)) == c.Total && len(c.SHA256) != 64 {
			return errors.New("final upload chunk requires a SHA-256")
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.native.upload(c)
}

func validUploadToken(t string) bool {
	if len(t) != 32 {
		return false
	}
	for _, c := range t {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Apply serializes helper CAS and atomically publishes in the pinned parent
// directory. External non-cooperating shell edits are not a filesystem transaction.
func (w *FileWorkspace) Apply(ctx context.Context, p, expected, content string) (FileSnapshot, error) {
	if e := ctx.Err(); e != nil {
		return FileSnapshot{}, e
	}
	if e := relative(p, false); e != nil {
		return FileSnapshot{}, e
	}
	if expected == "" {
		return FileSnapshot{}, ErrVersionRequired
	}
	if len(content) > MaxTextBytes || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return FileSnapshot{}, errors.New("invalid or oversized UTF-8 text")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	before, e := w.read(p)
	if e != nil && !os.IsNotExist(e) {
		return FileSnapshot{}, e
	}
	version := before.Version
	if os.IsNotExist(e) {
		version = "missing"
	}
	if version != expected {
		return FileSnapshot{}, ErrConflict
	}
	if e = w.native.replace(p, []byte(content), expected); e != nil {
		return FileSnapshot{}, e
	}
	return FileSnapshot{Path: p, Content: content, Version: digest([]byte(content))}, nil
}
func (w *FileWorkspace) Diff(ctx context.Context, p, proposed string) (FileDiff, error) {
	if len(proposed) > MaxTextBytes {
		return FileDiff{}, fmt.Errorf("diff exceeds text limit")
	}
	s, e := w.Read(ctx, p)
	if e != nil {
		return FileDiff{}, e
	}
	return FileDiff{Before: s.Content, After: proposed, Version: s.Version}, nil
}
func (w *FileWorkspace) Rules(ctx context.Context) ([]RuleSnapshot, error) {
	out := []RuleSnapshot{}
	for _, p := range ruleNames {
		s, e := w.Read(ctx, p)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if len(s.Content) > 64*1024 {
			return nil, errors.New("rule exceeds 64 KiB")
		}
		out = append(out, RuleSnapshot{Path: p, Content: s.Content, SHA256: s.Version})
	}
	return out, nil
}
