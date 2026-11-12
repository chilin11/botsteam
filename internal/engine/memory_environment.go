package engine

import (
	"context"
	"path/filepath"
	"runtime"

	"botsteam/internal/core"
)

// An opaque execution identity, not proof that a recalled fact remains correct.
// Never derive this from model prose or export workspace paths/SSH credentials.
func memoryEnvironment(p *core.Project) string {
	if p == nil {
		return ""
	}
	if core.IsDirectorylessProject(p) {
		return "no-workspace"
	}
	if w := p.Workspace; w.IsRemote() {
		if w.Validate() != nil {
			return ""
		}
		return "ssh:" + w.OS + ":" + shortHash(w.AuthorityID, w.CanonicalRoot, w.RootIdentity, w.OS, w.Arch)
	}
	if p.RootPath == "" || !filepath.IsAbs(p.RootPath) {
		return ""
	}
	root, err := filepath.EvalSymlinks(p.RootPath)
	if err != nil {
		return ""
	}
	return "local:" + runtime.GOOS + ":" + shortHash(root, runtime.GOARCH)
}

func (e *Engine) taskMemoryEnvironment(ctx context.Context, t *core.Task) (string, error) {
	p, err := e.store.GetProject(ctx, t.ProjectID)
	if err != nil {
		return "", err
	}
	return memoryEnvironment(p), nil
}

func memoryApplicability(source, current string) string {
	if source == "" || current == "" {
		return "unknown; check environment before use"
	}
	if source != current {
		return "different execution environment; check applicability"
	}
	return "same execution identity; not fact verification"
}
