package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

// ProjectPublicationGate is a host admission barrier shared by Relink and
// direct workspace publishers (file saves/uploads, patches, and project-scoped
// external settings). Until a per-target publisher index is available this
// deliberately fences all publications, so aliases cannot bypass it.
type ProjectPublicationGate struct{ mu sync.RWMutex }

// Begin must run before the publishing handler reads the binding, and must be
// held through publication, including remote acknowledgements. A false result
// is an immediate 409 project_busy; do not wait and publish against a new root.
func (g *ProjectPublicationGate) Begin() (release func(), ok bool) {
	if !g.mu.TryRLock() {
		return nil, false
	}
	return sync.OnceFunc(g.mu.RUnlock), true
}

// BeginProjectPublication is the HTTP adapter for all explicit publishers. Only
// call it after authentication, and defer the returned release even on failure.
func (g *ProjectPublicationGate) BeginProjectPublication(w http.ResponseWriter) (func(), bool) {
	release, ok := g.Begin()
	if !ok {
		writeProjectRelinkError(w, store.ErrRelinkBusy)
	}
	return release, ok
}

type ProjectRelinkScope struct {
	SourceID, AuthorityID string
	TargetIDs             []string
}

// ProjectRelinkDeps are installed during startup, before serving. The runtime
// fence must atomically inspect and deny runtime admission for all IDs in the
// scope (including Loop/retry/maintenance and background/cleanup/remote jobs),
// call work exactly once on success, and hold the fence until work returns.
// Never hold a DB transaction while acquiring the runtime or publication gate.
// A known busy target should return *store.RelinkBusyProject with its ID.
// ExternalProjectEmpty must prove no configuration/history outside SQLite;
// missing proof (nil, error, false) disallows absorption, not ordinary relink.
// External writers must share Publications and check project existence inside
// their lease. Runtime tools are covered by the runtime fence through cleanup.
type ProjectRelinkDeps struct {
	Publications         *ProjectPublicationGate
	WithRuntimeFence     func(context.Context, ProjectRelinkScope, func() error) error
	ExternalProjectEmpty func(context.Context, core.Project) (bool, error)
}

// RegisterProjectRelinkRoutes uses the ordinary workbench auth/CSRF mux. Do not
// expose it via serveRuntime. Also initialize Store.MigrateProjectRelink and
// load the broker with this exact Store as its authoritative policy store.
func (s *Server) RegisterProjectRelinkRoutes(deps ProjectRelinkDeps) {
	s.mux.HandleFunc("PATCH /api/projects/{id}/path", func(w http.ResponseWriter, r *http.Request) {
		s.handleProjectRelink(w, r, deps)
	})
}

type projectRelinkInput struct {
	Path                    string `json:"path"`
	ExpectedBindingRevision *int64 `json:"expected_binding_revision"`
}

func (s *Server) handleProjectRelink(w http.ResponseWriter, r *http.Request, deps ProjectRelinkDeps) {
	var input projectRelinkInput
	if decode(r, &input) != nil || input.ExpectedBindingRevision == nil || *input.ExpectedBindingRevision < 0 ||
		strings.TrimSpace(input.Path) == "" || len(input.Path) > 8192 || strings.ContainsAny(input.Path, "\x00\r\n") {
		writeProjectRelinkError(w, store.ErrRelinkInvalidPath)
		return
	}
	broker := s.services.Permissions
	if deps.Publications == nil || deps.WithRuntimeFence == nil || broker == nil || !broker.UsesProjectPolicyStore(s.store) {
		writeJSON(w, 503, map[string]string{"code": "relink_unavailable", "error": "project rebinding is not configured"})
		return
	}
	result, err := s.relinkProject(r.Context(), r.PathValue("id"), input, deps)
	if err != nil {
		writeProjectRelinkError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) relinkProject(ctx context.Context, id string, input projectRelinkInput, deps ProjectRelinkDeps) (*store.ProjectRelinkResult, error) {
	// Shared with ordinary local/SSH opens and project deletion. The publication
	// barrier is nonblocking; do not wait on a writer that may need projectMu.
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	if !deps.Publications.mu.TryLock() {
		return nil, store.ErrRelinkBusy
	}
	defer deps.Publications.mu.Unlock()
	p, err := s.store.GetProject(ctx, id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, store.ErrHistoryNotFound
	}
	if core.IsDirectorylessProject(p) || strings.HasPrefix(p.ID, "direct_") {
		return nil, store.ErrRelinkInvalidPath
	}
	rev, err := s.store.ProjectBindingRevision(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if rev != *input.ExpectedBindingRevision {
		return nil, store.ErrRelinkStale
	}
	// Bound helper calls and the whole exclusive operation even if a remote
	// peer stalls. Request cancellation still rolls back all DB writes.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	target, verify, err := s.resolveProjectRelinkTarget(ctx, p, input.Path)
	if err != nil {
		return nil, err
	}
	collisions, err := s.store.ProjectRelinkCollisions(ctx, id, target)
	if err != nil {
		return nil, err
	}
	scope := ProjectRelinkScope{SourceID: id}
	if p.Workspace.IsRemote() {
		scope.AuthorityID = p.Workspace.AuthorityID
	}
	for _, c := range collisions {
		scope.TargetIDs = append(scope.TargetIDs, c.ID)
	}
	if !p.Workspace.IsRemote() && (s.workspaceGate.busy(id, p.RootPath) || s.workspaceGate.busy(id, target.RootPath)) {
		return nil, store.ErrRelinkBusy
	}
	var result *store.ProjectRelinkResult
	err = deps.WithRuntimeFence(ctx, scope, func() error {
		input := store.ProjectRelinkRequest{Source: *p, Target: target, ExpectedBindingRevision: rev, VerifyTarget: verify}
		if len(collisions) == 1 && s.externalRelinkShellEmpty(ctx, collisions[0], deps) {
			input.AbsorbableProjectID = collisions[0].ID
		}
		result, err = s.store.RelinkProject(ctx, input)
		if err != nil {
			return err
		}
		// SQL has committed. Never use request cancellation to skip revocation.
		// Persistent grants are uncached; also discard stale live broker state
		// before ANY task admission or direct publication can resume.
		s.services.Permissions.InvalidateProjectBinding(id, result.AbsorbedProjectID)
		return nil
	})
	if result != nil {
		return result, nil // the commit is authoritative, even on disconnect
	}
	var busy *store.RelinkBusyProject
	if errors.As(err, &busy) {
		for _, other := range collisions {
			if busy.ProjectID == other.ID {
				return nil, &store.RelinkConflict{ProjectID: other.ID, Name: other.Name}
			}
		}
	}
	if err == nil {
		err = errors.New("runtime fence did not run relink")
	}
	return nil, err
}

func (s *Server) externalRelinkShellEmpty(ctx context.Context, p core.Project, deps ProjectRelinkDeps) bool {
	if deps.ExternalProjectEmpty == nil {
		return false
	}
	if s.services.MCP != nil {
		c, err := s.services.MCP.Get(p.ID)
		if err != nil || c.Revision != 0 || len(c.Servers) != 0 || len(c.GlobalEnabled) != 0 {
			return false
		}
	}
	empty, err := deps.ExternalProjectEmpty(ctx, p)
	return err == nil && empty
}

func (s *Server) resolveProjectRelinkTarget(ctx context.Context, p *core.Project, path string) (store.ProjectRelinkTarget, func() error, error) {
	if p.Workspace.IsRemote() {
		remote := s.services.Remote
		if err := remotessh.CheckRelinkPath(p.Workspace.OS, path); err != nil {
			return store.ProjectRelinkTarget{}, nil, store.ErrRelinkInvalidPath
		}
		ref, err := remote.resolveRelinkTarget(ctx, p.Workspace, path)
		if errors.Is(err, remotessh.ErrNotFound) {
			return store.ProjectRelinkTarget{}, nil, store.ErrRelinkInvalidPath
		}
		if err != nil {
			return store.ProjectRelinkTarget{}, nil, store.ErrRelinkInaccessible
		}
		return store.ProjectRelinkTarget{Workspace: ref}, func() error {
			current, err := remote.resolveRelinkTarget(ctx, p.Workspace, path)
			if err != nil || !ref.SameTarget(current) {
				return store.ErrRelinkInaccessible
			}
			return nil
		}, nil
	}
	root, identity, err := inspectLocalRelinkRoot(path)
	if err != nil {
		return store.ProjectRelinkTarget{}, nil, err
	}
	if err = s.checkProjectWorkspace(ctx, root); err != nil {
		return store.ProjectRelinkTarget{}, nil, err
	}
	legacy, _ := filepath.Abs(s.workspaceRoot)
	target := store.ProjectRelinkTarget{RootPath: root, LocalIdentity: identity, LegacyLocalRoot: legacy}
	return target, func() error {
		checked, current, err := inspectLocalRelinkRoot(path)
		if err != nil || checked != root || !os.SameFile(identity, current) {
			return store.ErrRelinkInaccessible
		}
		return nil
	}, nil
}

func inspectLocalRelinkRoot(path string) (string, os.FileInfo, error) {
	canonical, err := canonicalProjectRoot(path)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "", nil, store.ErrRelinkInaccessible
		}
		return "", nil, store.ErrRelinkInvalidPath
	}
	pinned, err := os.OpenRoot(canonical)
	if err != nil {
		return "", nil, store.ErrRelinkInaccessible
	}
	defer pinned.Close()
	f, err := pinned.Open(".")
	if err != nil {
		return "", nil, store.ErrRelinkInaccessible
	}
	defer f.Close()
	identity, err := f.Stat()
	if err != nil || !identity.IsDir() {
		return "", nil, store.ErrRelinkInaccessible
	}
	// A directory we cannot list is not a usable project. Only inspect the
	// ability to enumerate; never persist names or require the folder be empty.
	if _, err = f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return "", nil, store.ErrRelinkInaccessible
	}
	observed, err := os.Lstat(canonical)
	if err != nil || !os.SameFile(identity, observed) {
		return "", nil, store.ErrRelinkInaccessible
	}
	return canonical, identity, nil
}

func (r *RemoteService) resolveRelinkTarget(ctx context.Context, old *core.WorkspaceRef, path string) (*core.WorkspaceRef, error) {
	id, status, err := r.Connection(old.AuthorityID) // READY, no reconnect and no fallback
	if err != nil {
		return nil, err
	}
	if status.Platform != old.OS+"/"+old.Arch {
		return nil, store.ErrRelinkInaccessible
	}
	ref, err := r.Manager.ResolveRelinkTarget(ctx, id, status, path)
	if err != nil {
		return nil, err
	}
	out := &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: old.AuthorityID, CanonicalRoot: ref.CanonicalRoot,
		RootIdentity: ref.RootIdentity, OS: ref.RemoteOS, Arch: old.Arch, PathFlavor: ref.PathFlavor}
	if out.OS != old.OS || out.PathFlavor != old.PathFlavor || out.Validate() != nil {
		return nil, store.ErrRelinkInaccessible
	}
	return out, nil
}

func writeProjectRelinkError(w http.ResponseWriter, err error) {
	status, code, message := 500, "relink_failed", "could not rebind project"
	var conflict *store.RelinkConflict
	switch {
	case errors.Is(err, store.ErrRelinkInvalidPath):
		status, code, message = 400, "invalid_path", store.ErrRelinkInvalidPath.Error()
	case errors.Is(err, store.ErrRelinkInaccessible):
		status, code, message = 403, "inaccessible", store.ErrRelinkInaccessible.Error()
	case errors.Is(err, store.ErrRelinkStale):
		status, code, message = 409, "stale_binding", store.ErrRelinkStale.Error()
	case errors.As(err, &conflict):
		writeJSON(w, 409, map[string]string{"code": "path_in_use", "error": conflict.Error(), "target_project_id": conflict.ProjectID, "target_project_name": conflict.Name})
		return
	case errors.Is(err, store.ErrRelinkBusy):
		status, code, message = 409, "project_busy", store.ErrRelinkBusy.Error()
	case errors.Is(err, store.ErrHistoryNotFound):
		status, code, message = 404, "project_not_found", "project not found"
	}
	writeJSON(w, status, map[string]string{"code": code, "error": message})
}

// WriteProjectPathChange emits a named, project-scoped SSE invalidation without
// advancing the task event cursor. Call on connect and each poll after ordinary
// workbench/project auth. Pass the client's known binding revision (default 0),
// not the DB's current revision, so reconnect also catches a missed commit.
func (s *Server) WriteProjectPathChange(w io.Writer, ctx context.Context, projectID string, after *int64) (bool, error) {
	event, err := s.store.LatestProjectPathChange(ctx, projectID, *after)
	if err != nil || event == nil {
		return false, err
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return false, err
	}
	if _, err := fmt.Fprintf(w, "event: project_path_changed\ndata: %s\n\n", raw); err != nil {
		return false, err
	}
	*after = event.BindingRevision
	return true, nil
}
