package api

import (
	"path/filepath"
	"sync"

	"botsteam/internal/fileidentity"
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
	path := fileidentity.Local(filepath.Join(root, name))
	localFileLocks.Lock()
	if localFileLocks.paths[path] == nil {
		for held := range localFileLocks.paths {
			if fileidentity.Equal(held, path) {
				path = held
				break
			}
		}
	}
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
