package api

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"sort"
	"strings"

	"botsteam/internal/remotessh"
)

// Downloads copy local or SSH workspace files to the user's device. Both
// sources are root-confined and exclude protected paths and symbolic links;
// a file that changes mid-download aborts the response.
const (
	maxDownloadFolderFiles = 20000
	maxDownloadFolderBytes = int64(2 << 30)
	maxDownloadFolderDirs  = 20000
)

// Dependency/cache folders are rebuilt locally and would dominate a code download.
var downloadSkippedDirs = map[string]bool{"node_modules": true, ".venv": true, "venv": true, "__pycache__": true, ".gradle": true, ".cache": true, ".next": true, ".turbo": true}

// Already-compressed formats are stored, not deflated again.
var storedExtensions = map[string]bool{".apk": true, ".aab": true, ".zip": true, ".jar": true, ".gz": true, ".tgz": true, ".xz": true, ".zst": true, ".bz2": true, ".7z": true, ".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true, ".mp4": true, ".mov": true, ".mp3": true, ".woff2": true, ".ipa": true, ".dmg": true}

type downloadFile struct {
	path string
	size int64
}

func attachment(name string) string {
	if value := mime.FormatMediaType("attachment", map[string]string{"filename": name}); value != "" {
		return value
	}
	return "attachment"
}

// handleRemoteDownload serves GET /api/files/download?project_id=&path=[&folder=1][&check=1].
// check=1 validates and returns {name, files, bytes} without streaming content.
func (s *Server) handleRemoteDownload(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	id := query.Get("project_id")
	if id == "" {
		writeError(w, 400, "project_id required")
		return
	}
	p, err := s.store.GetProject(r.Context(), id)
	if err != nil {
		writeError(w, 500, "cannot load project")
		return
	}
	if p == nil {
		writeError(w, 404, "project not found")
		return
	}
	folder := query.Get("folder") == "1"
	name := query.Get("path")
	var files downloadSource
	if remoteProject(p) {
		name = strings.Trim(path.Clean("/"+strings.TrimSpace(name)), "/")
		if (!folder && name == "") || (name != "" && blockedPath(name)) {
			remoteError(w, remotessh.ErrEscape)
			return
		}
		files, err = s.openRemoteFiles(r.Context(), p)
	} else {
		if !localDownloadPath(name, folder) {
			downloadError(w, errLocalDownloadProtected)
			return
		}
		var rootPath string
		rootPath, err = s.projectRoot(r, id)
		if err != nil {
			writeError(w, 400, "project working directory required")
			return
		}
		files, err = s.openLocalDownload(rootPath)
	}
	if err != nil {
		downloadError(w, err)
		return
	}
	defer files.Close()
	reader, ok := files.(remotessh.ChunkReader)
	if !ok {
		downloadError(w, remotessh.ErrHelperOutdated)
		return
	}
	if folder {
		s.downloadFolder(w, r, files, reader, p.Name, name, query.Get("check") == "1")
		return
	}
	check := query.Get("check") == "1"
	length := remotessh.MaxChunkBytes
	if check {
		length = 1
	}
	first, err := reader.ReadChunk(r.Context(), name, 0, length)
	if err != nil {
		downloadError(w, err)
		return
	}
	if check {
		// Preflight: report what would be downloaded; errors stay in the app UI.
		writeJSON(w, 200, map[string]any{"name": path.Base(name), "files": 1, "bytes": first.Size})
		return
	}
	header := w.Header()
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Disposition", attachment(path.Base(name)))
	header.Set("Content-Length", fmt.Sprint(first.Size))
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if err := streamChunks(r.Context(), reader, name, first, func(b []byte) error { _, e := w.Write(b); return e }); err != nil {
		// Headers are sent: abort so the client sees a failed, not a short, download.
		panic(http.ErrAbortHandler)
	}
}

// streamChunks writes first and every following range of one file, requiring
// the same file identity and contiguous offsets throughout.
func streamChunks(ctx context.Context, reader remotessh.ChunkReader, name string, first remotessh.FileChunk, write func([]byte) error) error {
	chunk, offset := first, int64(0)
	for {
		if chunk.Identity != first.Identity || chunk.Size != first.Size || chunk.Offset != offset || int64(len(chunk.Data)) > first.Size-offset {
			return remotessh.ErrConflict
		}
		if len(chunk.Data) > 0 {
			if err := write(chunk.Data); err != nil {
				return err
			}
		}
		offset += int64(len(chunk.Data))
		if offset == first.Size {
			return nil
		}
		if len(chunk.Data) == 0 {
			return errors.New("remote file ended early")
		}
		next, err := reader.ReadChunk(ctx, name, offset, remotessh.MaxChunkBytes)
		if err != nil {
			return err
		}
		chunk = next
	}
}

// downloadSource is deliberately read-only and independent of the SSH helper.
type downloadSource interface {
	List(context.Context, string) ([]remotessh.FileEntry, error)
	Close() error
}

// downloadFolder streams one workspace folder as a zip. The whole tree is listed
// and bounded before any byte is sent, so limits fail as a clear JSON error.
func (s *Server) downloadFolder(w http.ResponseWriter, r *http.Request, files downloadSource, reader remotessh.ChunkReader, projectName, root string, check bool) {
	var found []downloadFile
	var total int64
	queue, visited := []string{root}, 0
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		if visited++; visited > maxDownloadFolderDirs {
			writeError(w, 413, "folder has too many subfolders to download; choose a smaller folder")
			return
		}
		entries, err := files.List(r.Context(), dir)
		if err != nil {
			downloadError(w, err)
			return
		}
		for _, entry := range entries {
			if entry.Name == "" || entry.Name == "." || entry.Name == ".." || strings.ContainsAny(entry.Name, "/\\\x00") {
				downloadError(w, remotessh.ErrEscape)
				return
			}
			name := entry.Name
			if dir != "" {
				name = dir + "/" + name
			}
			if blockedPath(name) {
				continue
			}
			if entry.Directory {
				if !downloadSkippedDirs[entry.Name] && strings.Count(name, "/") < 64 {
					queue = append(queue, name)
				}
				continue
			}
			found = append(found, downloadFile{path: name, size: entry.Size})
			total += entry.Size
			if len(found) > maxDownloadFolderFiles || total > maxDownloadFolderBytes {
				writeError(w, 413, "folder exceeds the download limit (20000 files / 2 GiB, dependency folders excluded); choose a smaller folder")
				return
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].path < found[j].path })
	base := path.Base(root)
	if root == "" {
		base = strings.TrimSpace(projectName)
	}
	// Project names are UI labels, not archive paths.
	base = path.Base(strings.ReplaceAll(base, "\\", "/"))
	base = strings.Map(func(c rune) rune {
		if c < 32 || c == 127 || c == ':' {
			return '_'
		}
		return c
	}, base)
	if base == "" || base == "." || base == ".." || base == "/" {
		base = "workspace"
	}
	if check {
		writeJSON(w, 200, map[string]any{"name": base + ".zip", "files": len(found), "bytes": total})
		return
	}
	header := w.Header()
	header.Set("Content-Type", "application/zip")
	header.Set("Content-Disposition", attachment(base+".zip"))
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	archive := zip.NewWriter(w)
	var skipped []string
	for _, file := range found {
		first, err := reader.ReadChunk(r.Context(), file.path, 0, remotessh.MaxChunkBytes)
		if err == nil && first.Size != file.size {
			err = remotessh.ErrConflict // Keep the preflight's aggregate byte bound.
		}
		if err != nil {
			if r.Context().Err() != nil || errors.Is(err, remotessh.ErrOffline) {
				panic(http.ErrAbortHandler)
			}
			// Removed, replaced by a link or unreadable since listing: note and continue.
			skipped = append(skipped, fmt.Sprintf("%s: %v", file.path, err))
			continue
		}
		relative := file.path
		if root != "" {
			relative = strings.TrimPrefix(file.path, root+"/")
		}
		entry := &zip.FileHeader{Name: base + "/" + relative, Method: zip.Deflate, Modified: first.Modified}
		if storedExtensions[strings.ToLower(path.Ext(file.path))] {
			entry.Method = zip.Store
		}
		entry.SetMode(fs.FileMode(first.Mode & 0o777))
		out, err := archive.CreateHeader(entry)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		if err := streamChunks(r.Context(), reader, file.path, first, func(b []byte) error { _, e := out.Write(b); return e }); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	if len(skipped) > 0 {
		if out, err := archive.Create(base + "/BOTSTEAM-SKIPPED.txt"); err == nil {
			fmt.Fprintf(out, "These files changed or became unreadable during the download and were not included:\n%s\n", strings.Join(skipped, "\n"))
		}
	}
	if err := archive.Close(); err != nil {
		panic(http.ErrAbortHandler)
	}
}
