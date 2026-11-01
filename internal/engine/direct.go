package engine

import (
	"context"
	"os"
	"path/filepath"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// AttachDirectorylessChat shares the dispatch mutex with submit, retry and job
// registration/removal. A terminal DB row alone does not prove cleanup is done.
func (e *Engine) AttachDirectorylessChat(ctx context.Context, employeeID, projectID string) (*store.DirectAttachment, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	sourceID := core.DirectorylessProjectID(employeeID)
	for _, c := range e.compactions {
		if c.task.ProjectID == sourceID {
			return nil, store.ErrDirectActive
		}
	}
	for _, j := range e.jobs {
		if j.projectID == sourceID {
			return nil, store.ErrDirectActive
		}
	}
	p, err := e.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, store.ErrDirectNotFound
	}
	if core.IsDirectorylessProject(p) || p.RootPath == "" || !filepath.IsAbs(p.RootPath) {
		return nil, store.ErrDirectoryRequired
	}
	info, err := os.Stat(p.RootPath)
	if err != nil || !info.IsDir() {
		return nil, store.ErrDirectoryRequired
	}
	return e.store.AttachDirectorylessChat(ctx, employeeID, projectID)
}
