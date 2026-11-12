package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"botsteam/internal/remotessh"
)

type localDownloadError struct {
	status  int
	message string
}

func (e *localDownloadError) Error() string { return e.message }

var (
	errLocalDownloadProtected = &localDownloadError{403, "protected or non-local path"}
	errLocalDownloadNotFound  = &localDownloadError{404, "project file not found"}
	errLocalDownloadConflict  = &localDownloadError{409, "file changed during the download; try again"}
	errLocalDownloadRead      = &localDownloadError{500, "cannot read project file"}
)

func downloadError(w http.ResponseWriter, err error) {
	var local *localDownloadError
	if errors.As(err, &local) {
		writeError(w, local.status, local.message)
		return
	}
	remoteError(w, err)
}

func localReadError(err error) error {
	switch {
	case os.IsNotExist(err):
		return errLocalDownloadNotFound
	case os.IsPermission(err):
		return errLocalDownloadProtected
	default:
		return errLocalDownloadRead
	}
}

// Validate the raw query value before cleaning: never silently reinterpret an
// absolute, encoded traversal or Windows path as a different project file.
func localDownloadPath(name string, folder bool) bool {
	if name == "" {
		return folder
	}
	if path.IsAbs(name) || !filepath.IsLocal(filepath.FromSlash(name)) || strings.Contains(name, "\\") {
		return false
	}
	for _, c := range name {
		if c < 32 || c == 127 {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return false
		}
	}
	return !blockedPath(name)
}

type localDownload struct {
	server   *Server
	rootPath string
	root     *os.Root
	seen     map[string]os.FileInfo
}

func (s *Server) openLocalDownload(rootPath string) (*localDownload, error) {
	if s.allowedFile(rootPath, ".") != nil {
		return nil, errLocalDownloadProtected
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, localReadError(err)
	}
	return &localDownload{server: s, rootPath: rootPath, root: root, seen: make(map[string]os.FileInfo)}, nil
}

func (d *localDownload) Close() error { return d.root.Close() }

func (d *localDownload) info(name string) (os.FileInfo, error) {
	if !localDownloadPath(name, true) {
		return nil, errLocalDownloadProtected
	}
	if name == "" {
		name = "."
	}
	if d.server.allowedFile(d.rootPath, filepath.FromSlash(name)) != nil {
		return nil, errLocalDownloadProtected
	}
	st, err := d.root.Lstat(filepath.FromSlash(name))
	if err != nil {
		return nil, localReadError(err)
	}
	if st.Mode()&os.ModeSymlink != 0 || (!st.IsDir() && !st.Mode().IsRegular()) {
		return nil, errLocalDownloadProtected
	}
	return st, nil
}

// open compares the checked entry with the actual descriptor; os.Root separately
// prevents a concurrent rename/link swap from escaping the project root.
func (d *localDownload) open(name string, directory bool) (*os.File, os.FileInfo, error) {
	st, err := d.info(name)
	if err != nil {
		return nil, nil, err
	}
	if directory != st.IsDir() {
		return nil, nil, errLocalDownloadNotFound
	}
	if name == "" {
		name = "."
	}
	f, err := d.root.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, nil, localReadError(err)
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) || d.server.allowedFile(d.rootPath, filepath.FromSlash(name)) != nil {
		f.Close()
		return nil, nil, errLocalDownloadConflict
	}
	return f, actual, nil
}

func (d *localDownload) List(ctx context.Context, name string) ([]remotessh.FileEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, _, err := d.open(name, true)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Bound even a single exceptionally wide directory before allocating a list.
	const limit = maxDownloadFolderFiles + maxDownloadFolderDirs
	entries, err := f.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, localReadError(err)
	}
	if len(entries) > limit {
		return nil, &localDownloadError{413, "folder has too many entries to download; choose a smaller folder"}
	}
	out := make([]remotessh.FileEntry, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st, err := d.info(path.Join(name, entry.Name()))
		if err != nil { // Never expose links, special files or protected paths.
			continue
		}
		out = append(out, remotessh.FileEntry{Name: entry.Name(), Directory: st.IsDir(), Size: st.Size()})
	}
	return out, nil
}

func (d *localDownload) ReadChunk(ctx context.Context, name string, offset int64, length int) (remotessh.FileChunk, error) {
	if err := ctx.Err(); err != nil {
		return remotessh.FileChunk{}, err
	}
	if !localDownloadPath(name, false) {
		return remotessh.FileChunk{}, errLocalDownloadProtected
	}
	f, before, err := d.open(name, false)
	if err != nil {
		return remotessh.FileChunk{}, err
	}
	defer f.Close()
	if previous := d.seen[name]; previous != nil && !sameDownloadFile(previous, before) {
		return remotessh.FileChunk{}, errLocalDownloadConflict
	}
	if offset < 0 || offset > before.Size() || length <= 0 {
		return remotessh.FileChunk{}, errLocalDownloadConflict
	}
	if length > remotessh.MaxChunkBytes {
		length = remotessh.MaxChunkBytes
	}
	if remaining := before.Size() - offset; int64(length) > remaining {
		length = int(remaining)
	}
	data := make([]byte, length)
	n, err := f.ReadAt(data, offset)
	if err != nil && !(errors.Is(err, io.EOF) && n == length) {
		return remotessh.FileChunk{}, errLocalDownloadConflict
	}
	after, err := f.Stat()
	if err != nil || !sameDownloadFile(before, after) {
		return remotessh.FileChunk{}, errLocalDownloadConflict
	}
	d.seen[name] = before
	return remotessh.FileChunk{Path: name, Size: before.Size(), Offset: offset, Data: data[:n],
		Identity: fmt.Sprintf("%s:%d:%d:%d", name, before.Size(), before.ModTime().UnixNano(), before.Mode()),
		Mode:     uint32(before.Mode().Perm()), Modified: before.ModTime().UTC()}, nil
}

func sameDownloadFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode()
}
