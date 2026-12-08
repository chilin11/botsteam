package pluginkit

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"botsteam/internal/safefile"
)

var appDataParents = map[string]bool{"application support": true, ".config": true, "share": true, "roaming": true, "local": true}

// Protected reports paths the workbench never exposes to Bots. It must stay
// identical to blockedPath in internal/api/files.go; a parity test there
// compares both.
func Protected(name string) bool {
	parent := ""
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		p := strings.ToLower(part)
		if p == ".git" || p == ".botsteam" || p == ".pi" || p == ".ssh" || p == ".aws" || p == ".gnupg" || strings.HasPrefix(p, ".env") || p == "auth.json" || p == "models.json" || p == "models-store.json" || p == "credentials" || p == "credentials.json" || p == "botsteam" && appDataParents[parent] {
			return true
		}
		if runtime.GOOS == "windows" && shortNameAlias(p) {
			return true
		}
		parent = p
	}
	lower := strings.ToLower(name)
	for _, ext := range []string{".db", ".db-wal", ".db-shm", ".pem", ".key", ".p12", ".pfx"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// shortNameAlias reports a component shaped like a Windows 8.3 short name
// (GIT~1, ENV~1.LOC, CREDEN~1.JSO). NTFS resolves these to long names, so a
// name-only denylist cannot tell what they reach (.git, .env, .ssh); deny
// them on Windows, as git does with core.protectNTFS.
func shortNameAlias(part string) bool {
	base, ext, _ := strings.Cut(part, ".")
	tilde := strings.LastIndexByte(base, '~')
	if tilde <= 0 || tilde == len(base)-1 || len(base) > 8 || len(ext) > 3 || strings.Contains(ext, ".") {
		return false
	}
	for _, r := range base[tilde+1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// SkipDirs are never descended into by Walk: dependency trees, build output
// and caches that are large and not project source.
var SkipDirs = map[string]bool{"node_modules": true, "vendor": true, "target": true, "dist": true, "build": true, ".venv": true, "venv": true, "__pycache__": true, ".gradle": true, ".idea": true, ".next": true, ".cache": true}

// Workspace opens the run's project directory; the caller closes it.
func Workspace(ctx Context) (*os.Root, error) {
	if ctx.Workspace == "" || !filepath.IsAbs(ctx.Workspace) {
		return nil, errors.New("this project has no local directory")
	}
	root, err := os.OpenRoot(ctx.Workspace)
	if err != nil {
		return nil, errors.New("project directory is unavailable")
	}
	return root, nil
}

// Rel validates a workspace-relative path and returns its cleaned OS form.
// Absolute paths, "..", protected paths and symlink components are rejected,
// matching the workbench file API.
func Rel(root *os.Root, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("path is required")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if !filepath.IsLocal(clean) || Protected(clean) {
		return "", errors.New("path must be a workspace-relative, non-protected path")
	}
	current := ""
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		st, err := root.Lstat(current)
		if err != nil {
			if os.IsNotExist(err) {
				return "", errors.New("path does not exist in the project")
			}
			return "", errors.New("path is unavailable")
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("symbolic links are not followed")
		}
	}
	return clean, nil
}

// Open opens a regular workspace file for reading and returns its size.
// maxBytes > 0 rejects larger files before any content is read.
func Open(root *os.Root, name string, maxBytes int64) (*os.File, int64, error) {
	clean, err := Rel(root, name)
	if err != nil {
		return nil, 0, err
	}
	file, err := safefile.OpenRegular(root, clean)
	if err != nil {
		return nil, 0, errors.New("a regular file is required")
	}
	st, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, 0, errors.New("file is unavailable")
	}
	if maxBytes > 0 && st.Size() > maxBytes {
		file.Close()
		return nil, 0, errors.New("file exceeds the size limit for this tool")
	}
	return file, st.Size(), nil
}

// ReadFile reads a whole regular workspace file of at most maxBytes.
func ReadFile(root *os.Root, name string, maxBytes int64) ([]byte, error) {
	file, _, err := Open(root, name, maxBytes)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(raw)) > maxBytes {
		return nil, errors.New("file exceeds the size limit for this tool")
	}
	return raw, nil
}

// Walk visits regular files below dir ("." is the workspace root) in lexical
// order with slash-separated workspace-relative paths. Symlinks, protected
// paths and SkipDirs are skipped. It reports truncated when maxDepth or
// maxEntries stopped the traversal early. A visit error aborts the walk.
func Walk(root *os.Root, dir string, maxDepth, maxEntries int, visit func(rel string, size int64) error) (truncated bool, err error) {
	start := "."
	if d := strings.TrimSpace(dir); d != "" && d != "." {
		clean, relErr := Rel(root, d)
		if relErr != nil {
			return false, relErr
		}
		start = filepath.ToSlash(clean)
	}
	st, err := root.Lstat(filepath.FromSlash(start))
	if err != nil || !st.IsDir() {
		return false, errors.New("a project directory is required")
	}
	seen := 0
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if seen >= maxEntries {
			truncated = true
			return nil
		}
		entries, readErr := fs.ReadDir(root.FS(), dir)
		if readErr != nil {
			truncated = true
			return nil
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if seen >= maxEntries {
				truncated = true
				return nil
			}
			seen++
			rel := entry.Name()
			if dir != "." {
				rel = dir + "/" + entry.Name()
			}
			if entry.Type()&fs.ModeSymlink != 0 || Protected(rel) {
				continue
			}
			if entry.IsDir() {
				if SkipDirs[entry.Name()] {
					continue
				}
				if depth >= maxDepth {
					truncated = true
					continue
				}
				if err := walk(rel, depth+1); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			info, infoErr := entry.Info()
			if infoErr != nil {
				continue
			}
			if err := visit(rel, info.Size()); err != nil {
				return err
			}
		}
		return nil
	}
	err = walk(start, 0)
	return truncated, err
}
