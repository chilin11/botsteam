package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func (s *Server) productionRelinkDeps() ProjectRelinkDeps {
	return ProjectRelinkDeps{
		Publications: &s.publications,
		WithRuntimeFence: func(ctx context.Context, scope ProjectRelinkScope, work func() error) error {
			if s.engine == nil {
				return store.ErrRelinkBusy
			}
			return s.engine.WithProjectRelinkFence(ctx, scope.SourceID, scope.AuthorityID, scope.TargetIDs, work)
		},
		ExternalProjectEmpty: s.localPlaceholderExternalEmpty,
	}
}

// Only the automatic local open flow creates a placeholder. Workspace-owned
// settings and cached/private project data are not proof of an empty shell.
// The Relink core separately checks MCP and every durable SQLite reference.
func (s *Server) localPlaceholderExternalEmpty(_ context.Context, p core.Project) (bool, error) {
	if p.Workspace.IsRemote() || s.services.DataDir == "" || !filepath.IsAbs(p.RootPath) || p.ID != filepath.Base(p.ID) {
		return false, nil
	}
	for _, name := range []string{filepath.Join(p.RootPath, ".botsteam"), filepath.Join(p.RootPath, ".pi"), filepath.Join(s.services.DataDir, "projects", p.ID), filepath.Join(s.services.DataDir, p.ID)} {
		if _, err := os.Lstat(name); err == nil {
			return false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

// Called only after the ordinary workbench auth and CSRF checks. A broad
// mutation gate prevents direct file and external config publishers from
// reading the old binding while Relink is committing (including LAN clients).
func (s *Server) serveWorkbench(w http.ResponseWriter, r *http.Request) {
	mutating := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
	relink := r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/api/projects/") && strings.HasSuffix(r.URL.Path, "/path") && strings.Count(r.URL.Path, "/") == 4
	restore := r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/api/tasks/") && (strings.HasSuffix(r.URL.Path, "/restore") || strings.HasSuffix(r.URL.Path, "/restore/undo"))
	reconcile := r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/api/restore-operations/") && strings.HasSuffix(r.URL.Path, "/reconcile")
	workspace := r.Method == "POST" && (strings.HasPrefix(r.URL.Path, "/api/conversations/") && strings.Contains(r.URL.Path, "/workspace/") || strings.HasPrefix(r.URL.Path, "/api/workspace-operations/") && strings.HasSuffix(r.URL.Path, "/reconcile"))
	if mutating && !workspace && !relink && !restore && !reconcile && strings.HasPrefix(r.URL.Path, "/api/") {
		release, ok := s.publications.BeginProjectPublication(w)
		if !ok {
			return
		}
		defer release()
	}
	s.mux.ServeHTTP(w, r)
}

type projectBindingView struct {
	core.Project
	BindingRevision int64 `json:"binding_revision"`
}

func listProjectBindings(projects []core.Project, revisions map[string]int64) []projectBindingView {
	visible := make([]projectBindingView, 0, len(projects))
	for _, p := range projects {
		if core.IsDirectorylessProject(&p) {
			continue
		}
		p.RootMissing = core.LocalRootUnavailable(&p) != nil
		visible = append(visible, projectBindingView{p, revisions[p.ID]})
	}
	return visible
}
