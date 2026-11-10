package api

import (
	"path/filepath"
	"sync"
)

// Shared by editor and runtime publication, never held during permission prompts.
var localFileLocks = struct {
	sync.Mutex
	paths map[string]*localFileLock
}{paths: make(map[string]*localFileLock)}

type localFileLock struct {
	mu   sync.Mutex
	refs int
}

func lockLocalFile(root, name string) func() {
	path, _ := filepath.Abs(filepath.Join(root, name))
	// Resolve existing parent aliases as well as an existing destination.
	parent := filepath.Dir(path)
	if resolved, err := filepath.EvalSymlinks(parent); err == nil {
		path = filepath.Join(resolved, filepath.Base(path))
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	localFileLocks.Lock()
	l := localFileLocks.paths[path]
	if l == nil {
		l = &localFileLock{}
		localFileLocks.paths[path] = l
	}
	l.refs++
	localFileLocks.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		localFileLocks.Lock()
		l.refs--
		if l.refs == 0 {
			delete(localFileLocks.paths, path)
		}
		localFileLocks.Unlock()
	}
}
