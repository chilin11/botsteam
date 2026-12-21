package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/remotessh"
)

// File targets let the desktop host reveal or open one project file with the
// operating system. Only the Electron main process (dedicated host token) can
// call this; the renderer names a project and a relative path, never a local
// absolute path. Local files keep the file API's confinement rules. Remote
// files are copied through the helper's root-confined reader into the App's
// cache first, as non-executable data.
const (
	maxFileTargetBytes = int64(2 << 30)
	fileTargetCacheAge = 7 * 24 * time.Hour
)

// Opening these with the default application can execute code or launch other
// programs, so they may only be revealed in Finder/Explorer.
var launchExtensions = map[string]bool{
	".app": true, ".command": true, ".tool": true, ".terminal": true, ".workflow": true, ".action": true, ".scpt": true, ".scptd": true, ".applescript": true,
	".sh": true, ".bash": true, ".zsh": true, ".fish": true, ".csh": true, ".ksh": true, ".py": true, ".pyw": true, ".rb": true, ".pl": true, ".php": true, ".js": true, ".mjs": true, ".cjs": true, ".jar": true,
	".pkg": true, ".mpkg": true, ".prefpane": true, ".kext": true, ".webloc": true, ".inetloc": true, ".fileloc": true, ".url": true, ".desktop": true,
	".exe": true, ".com": true, ".bat": true, ".cmd": true, ".ps1": true, ".vbs": true, ".vbe": true, ".wsf": true, ".msi": true, ".msix": true, ".lnk": true, ".scr": true, ".reg": true,
}

// Windows has no executable bit, and ShellExecute also runs these types (or
// mounts/installs them); they are refused only on Windows hosts.
var windowsLaunchExtensions = map[string]bool{
	".hta": true, ".cpl": true, ".msc": true, ".jse": true, ".pif": true, ".chm": true, ".hlp": true, ".appref-ms": true, ".application": true,
	".msp": true, ".mst": true, ".msu": true, ".scf": true, ".sct": true, ".shb": true, ".shs": true, ".wsh": true, ".wsc": true, ".ws": true, ".inf": true, ".ins": true, ".isp": true,
	".settingcontent-ms": true, ".library-ms": true, ".search-ms": true, ".searchconnector-ms": true, ".diagcab": true, ".diagpkg": true, ".website": true, ".xbap": true,
	".appx": true, ".appxbundle": true, ".msixbundle": true, ".gadget": true, ".psm1": true, ".psd1": true, ".ps1xml": true, ".psc1": true, ".vb": true, ".xll": true,
}

func launchable(name string, mode os.FileMode) bool {
	if runtime.GOOS == "windows" {
		name = strings.TrimRight(name, ". ")
	}
	ext := strings.ToLower(path.Ext(name))
	return launchExtensions[ext] || mode&0o111 != 0 || runtime.GOOS == "windows" && windowsLaunchExtensions[ext]
}

func (s *Server) handleFileTarget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		workspaceSelector
		ProjectID string `json:"project_id"`
		Path      string `json:"path"`
		Action    string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ProjectID == "" || len(req.Path) > 4096 || (req.Action != "reveal" && req.Action != "open") {
		writeError(w, 400, "project_id, path and action reveal|open are required")
		return
	}
	name := strings.TrimSpace(req.Path)
	if name == "" || strings.HasPrefix(name, "/") || !filepath.IsLocal(filepath.FromSlash(name)) || blockedPath(name) {
		writeError(w, 403, "protected or non-local path")
		return
	}
	if err := req.attach(r); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if p, remote := s.remoteFileProject(r, req.ProjectID); remote && !hasSelector(r.URL.Query()) {
		s.remoteFileTarget(w, r, p, name, req.Action)
		return
	}
	rootPath, err := s.viewRoot(r, req.ProjectID)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	local := filepath.FromSlash(name)
	if err := s.allowedFile(rootPath, local); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		writeError(w, 400, "cannot open project root")
		return
	}
	defer root.Close()
	st, err := root.Lstat(local)
	if err != nil || !st.Mode().IsRegular() {
		writeError(w, 404, "project file not found")
		return
	}
	if req.Action == "open" && launchable(name, st.Mode()) {
		writeError(w, 403, "executable or script files can only be shown in the file manager")
		return
	}
	writeJSON(w, 200, map[string]any{"path": filepath.Join(rootPath, local), "remote": false, "bytes": st.Size()})
}

func (s *Server) remoteFileTarget(w http.ResponseWriter, r *http.Request, p *core.Project, name, action string) {
	if action == "open" && launchable(name, 0) {
		writeError(w, 403, "executable or script files can only be shown in the file manager")
		return
	}
	if s.services.DataDir == "" {
		writeError(w, 503, "application cache unavailable")
		return
	}
	files, err := s.openRemoteFiles(r.Context(), p)
	if err != nil {
		remoteError(w, err)
		return
	}
	defer files.Close()
	reader, ok := files.(remotessh.ChunkReader)
	if !ok {
		remoteError(w, remotessh.ErrHelperOutdated)
		return
	}
	target, size, err := copyRemoteTarget(r.Context(), reader, filepath.Join(s.services.DataDir, "remote-open"), p.ID, name)
	switch {
	case errors.Is(err, errFileTargetTooLarge):
		writeError(w, 413, "remote file exceeds the 2 GiB local copy limit")
	case errors.Is(err, remotessh.ErrConflict):
		writeError(w, 409, "remote file changed during the copy; try again")
	case errors.Is(err, errFileTargetLocal):
		writeError(w, 500, "cannot create local copy")
	case err != nil:
		remoteError(w, err)
	default:
		writeJSON(w, 200, map[string]any{"path": target, "remote": true, "bytes": size})
	}
}

var (
	errFileTargetTooLarge = errors.New("remote file too large")
	errFileTargetLocal    = errors.New("cannot write local copy")
)

// copyRemoteTarget streams one remote file into cache/<hash>/<basename>
// atomically, as owner-only data without execute bits.
func copyRemoteTarget(ctx context.Context, reader remotessh.ChunkReader, cache, projectID, name string) (string, int64, error) {
	if strings.HasPrefix(name, "/") || !filepath.IsLocal(filepath.FromSlash(name)) || blockedPath(name) {
		return "", 0, errors.New("protected or non-local path")
	}
	first, err := reader.ReadChunk(ctx, name, 0, remotessh.MaxChunkBytes)
	if err != nil {
		return "", 0, err
	}
	if first.Size > maxFileTargetBytes {
		return "", 0, errFileTargetTooLarge
	}
	pruneFileTargets(cache)
	sum := sha256.Sum256([]byte(projectID + "\x00" + name))
	dir := filepath.Join(cache, hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, errFileTargetLocal
	}
	temp, err := os.CreateTemp(dir, ".partial-*")
	if err != nil {
		return "", 0, errFileTargetLocal
	}
	defer os.Remove(temp.Name())
	err = temp.Chmod(0o600)
	if err == nil {
		err = streamChunks(ctx, reader, name, first, func(b []byte) error { _, e := temp.Write(b); return e })
	}
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil && closeErr != nil {
		err = errFileTargetLocal
	}
	if err != nil {
		return "", 0, err
	}
	target := filepath.Join(dir, path.Base(name))
	if err := os.Rename(temp.Name(), target); err != nil {
		return "", 0, errFileTargetLocal
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
	return target, first.Size, nil
}

// pruneFileTargets removes local copies not used for a week. Best effort.
func pruneFileTargets(cache string) {
	entries, err := os.ReadDir(cache)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-fileTargetCacheAge)
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && entry.IsDir() && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(cache, entry.Name()))
		}
	}
}
