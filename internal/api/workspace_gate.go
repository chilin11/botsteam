package api

import (
	"botsteam/internal/fileidentity"
	"net/http"
	"path/filepath"
	"sync"
)

// A workspace writer never owns the global publication gate during Git or
// script execution. Relink/restore take that gate first, then check this index.
type workspaceGate struct {
	mu     sync.Mutex
	active map[*workspaceClaim]struct{}
}
type workspaceClaim struct {
	project, conversation, repo string
	roots                       []string
	review                      bool
}

func rootsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if fileidentity.Equal(a, b) {
		return true
	}
	rel, e := filepath.Rel(a, b)
	rev, r := filepath.Rel(b, a)
	return e == nil && filepath.IsLocal(rel) || r == nil && filepath.IsLocal(rev)
}
func (g *workspaceGate) enter(claim workspaceClaim) (func(), bool) {
	for i, path := range claim.roots {
		claim.roots[i] = fileidentity.Local(path)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for held := range g.active {
		if !held.review && !claim.review && held.conversation == "" && claim.conversation == "" {
			continue
		}
		if claim.conversation != "" && claim.conversation == held.conversation || claim.repo != "" && claim.repo == held.repo {
			return nil, false
		}
		for _, a := range claim.roots {
			for _, b := range held.roots {
				if rootsOverlap(a, b) {
					return nil, false
				}
			}
		}
	}
	if g.active == nil {
		g.active = map[*workspaceClaim]struct{}{}
	}
	g.active[&claim] = struct{}{}
	return func() { g.mu.Lock(); delete(g.active, &claim); g.mu.Unlock() }, true
}
func (g *workspaceGate) busy(project, root string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for held := range g.active {
		if !held.review && held.conversation == "" {
			continue
		}
		if held.project == project {
			return true
		}
		for _, path := range held.roots {
			if rootsOverlap(root, path) {
				return true
			}
		}
	}
	return false
}
func (s *Server) workspaceClaim(v workspaceState, route, action string) (func(), bool) {
	c := workspaceClaim{project: v.project.ID, conversation: v.conversation.ID}
	if v.binding.CanonicalRoot != "" {
		c.roots = []string{v.binding.CanonicalRoot}
	}
	if route == "finish" || route == "reconcile" || route == "finish-preview" || route == "switch" {
		c.repo = fileidentity.Local(v.project.RootPath)
	}
	if action == "merge" && route != "finish-preview" {
		c.roots = append(c.roots, v.project.RootPath)
	}
	return s.workspaceGate.enter(c)
}
func (s *Server) rootPublication(w http.ResponseWriter, root string) (func(), bool) {
	release, ok := s.workspaceGate.enter(workspaceClaim{roots: []string{root}})
	if !ok {
		workspaceError(w, "workspace_busy", nil)
	}
	return release, ok
}
