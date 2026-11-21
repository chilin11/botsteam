package core

import (
	"os"
	"path/filepath"
	"strings"
)

// RootUnavailableError describes a LOCAL project folder that cannot be used now
// (deleted, moved, renamed or replaced by a file). The chat keeps working; only
// workspace features are unavailable until the folder returns.
type RootUnavailableError struct {
	Path   string
	Reason string // "missing", "not_directory" or "unavailable"
}

func (e *RootUnavailableError) Error() string {
	switch e.Reason {
	case "missing":
		return "project directory no longer exists: " + e.Path
	case "not_directory":
		return "project directory is no longer a folder: " + e.Path
	}
	return "project directory is unavailable: " + e.Path
}

// LocalRootUnavailable returns a *RootUnavailableError when a local project's
// folder cannot be used. Directoryless chats, legacy empty roots and SSH
// projects never resolve a local root here and always return nil.
func LocalRootUnavailable(p *Project) error {
	// "" and "." are legacy roots that resolve to the app workspace elsewhere.
	if p == nil || IsDirectorylessProject(p) || p.Workspace.IsRemote() || strings.TrimSpace(p.RootPath) == "" || p.RootPath == "." {
		return nil
	}
	root := filepath.Clean(p.RootPath)
	if !filepath.IsAbs(root) {
		return &RootUnavailableError{Path: root, Reason: "unavailable"}
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(resolved); err == nil && !info.IsDir() {
			return &RootUnavailableError{Path: root, Reason: "not_directory"}
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			return &RootUnavailableError{Path: root, Reason: "missing"}
		}
		return &RootUnavailableError{Path: root, Reason: "unavailable"}
	}
	return nil
}
