package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

func newProjectRelinkAPI(t *testing.T, deps ProjectRelinkDeps) (*Server, string, string) {
	t.Helper()
	ctx := context.Background()
	state := t.TempDir()
	db, err := store.Open(filepath.Join(state, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.MigrateProjectRelink(ctx); err != nil {
		t.Fatal(err)
	}
	old, next := t.TempDir(), t.TempDir()
	source := &core.Project{ID: "proj_relink_source", Name: "keep source", RootPath: old, Mode: core.ModeLeader,
		LeaderEmployeeID: "bot_leader", DefaultEmployeeID: "bot_backend_senior", SettingsJSON: `{"chosen":"keep"}`}
	if err = db.UpsertProject(ctx, source); err != nil {
		t.Fatal(err)
	}
	broker := permissions.New(time.Second, nil)
	if err = broker.LoadPolicies(filepath.Join(state, "permissions.json"), db); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: db, workspaceRoot: t.TempDir(), mux: http.NewServeMux(), security: newSecurityState()}
	s.ConfigureServices(Services{Permissions: broker})
	s.RegisterProjectRelinkRoutes(deps)
	s.mux.HandleFunc("POST /api/projects", s.handleUpsertProject)
	return s, old, next
}

func relinkAPIRequest(s *Server, method, path string, body any, authenticated bool) *httptest.ResponseRecorder {
	data, _ := json.Marshal(body)
	r := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(data))
	r.RemoteAddr = "127.0.0.1:50000"
	if authenticated {
		r.Header.Set("Authorization", "Bearer "+s.LoginToken())
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func relinkPatch(s *Server, path string, rev int64) *httptest.ResponseRecorder {
	return relinkAPIRequest(s, "PATCH", "/api/projects/proj_relink_source/path", map[string]any{
		"path": path, "expected_binding_revision": rev,
	}, true)
}

func relinkWait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for relink fixture")
		var zero T
		return zero
	}
}

func TestProjectRelinkConcurrentOpenAndAdmission(t *testing.T) {
	entered, release := make(chan ProjectRelinkScope, 1), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	gate := &ProjectPublicationGate{}
	var runtimeAdmissions sync.RWMutex // implements the injected host runtime-fence contract
	s, old, target := newProjectRelinkAPI(t, ProjectRelinkDeps{Publications: gate,
		WithRuntimeFence: func(ctx context.Context, scope ProjectRelinkScope, change func() error) error {
			runtimeAdmissions.Lock()
			defer runtimeAdmissions.Unlock()
			entered <- scope
			select {
			case <-release:
				return change()
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	// Use a real directory rename: workspace files are not empty and must stay
	// intact. The target here has no registered project yet.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "kept.txt"), []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, target); err != nil {
		t.Fatal(err)
	}
	patch := make(chan *httptest.ResponseRecorder, 1)
	go func() { patch <- relinkPatch(s, target, 0) }()
	if scope := relinkWait(t, entered); scope.SourceID != "proj_relink_source" || len(scope.TargetIDs) != 0 {
		t.Fatalf("wrong fence scope: %+v", scope)
	}
	if rw, ok := gate.Begin(); ok {
		rw()
		t.Fatal("allowed publication during relink")
	}
	// Simulate the task-submit edge of the injected runtime fence. Record a
	// real SQLite task only on successful admission, never on 409.
	s.mux.HandleFunc("POST /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		if !runtimeAdmissions.TryRLock() {
			writeProjectRelinkError(w, store.ErrRelinkBusy)
			return
		}
		defer runtimeAdmissions.RUnlock()
		if err := s.store.CreateTask(r.Context(), &core.Task{ID: "task_relink_admission", ProjectID: "proj_relink_source",
			Title: "admitted", Mode: core.ModeLeader, AssignedEmployeeID: "bot_leader"}); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		w.WriteHeader(201)
	})
	if reply := relinkAPIRequest(s, "POST", "/api/tasks", nil, true); reply.Code != 409 || !strings.Contains(reply.Body.String(), `"project_busy"`) {
		t.Fatalf("task admission: %d %s", reply.Code, reply.Body)
	}
	opened, started := make(chan *httptest.ResponseRecorder, 1), make(chan bool, 1)
	go func() {
		started <- true
		opened <- relinkAPIRequest(s, "POST", "/api/projects", map[string]string{"root_path": target}, true)
	}()
	relinkWait(t, started)
	finish()
	if reply := relinkWait(t, patch); reply.Code != 200 || !strings.Contains(reply.Body.String(), `"binding_revision":1`) {
		t.Fatalf("relink response: %d %s", reply.Code, reply.Body)
	}
	if reply := relinkWait(t, opened); reply.Code != 200 || !strings.Contains(reply.Body.String(), `"id":"proj_relink_source"`) {
		t.Fatalf("concurrent opening created a second binding: %d %s", reply.Code, reply.Body)
	}
	if got, err := os.ReadFile(filepath.Join(target, "kept.txt")); err != nil || string(got) != "kept" {
		t.Fatalf("workspace file changed: %q %v", got, err)
	}
	if reply := relinkAPIRequest(s, "POST", "/api/tasks", nil, true); reply.Code != 201 {
		t.Fatalf("task admission failed after fence release: %d %s", reply.Code, reply.Body)
	}
	if reply := relinkPatch(s, t.TempDir(), 1); reply.Code != 409 || !strings.Contains(reply.Body.String(), `"project_busy"`) {
		t.Fatalf("persisted queued task was ignored: %d %s", reply.Code, reply.Body)
	}
	var cursor int64
	var out bytes.Buffer
	if sent, err := s.WriteProjectPathChange(&out, context.Background(), "proj_relink_source", &cursor); err != nil || !sent || cursor != 1 || !strings.Contains(out.String(), "event: project_path_changed\n") {
		t.Fatalf("invalid path change notification: %v %v %d %s", sent, err, cursor, &out)
	}
	if sent, err := s.WriteProjectPathChange(&out, context.Background(), "proj_relink_source", &cursor); err != nil || sent {
		t.Fatalf("repeated path change notification: %v %v", sent, err)
	}
}

func TestProjectRelinkAbsorptionInvalidatesBrokerInsideFence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var broker *permissions.Broker
	var token, otherID string
	gate := &ProjectPublicationGate{}
	s, _, root := newProjectRelinkAPI(t, ProjectRelinkDeps{Publications: gate,
		ExternalProjectEmpty: func(context.Context, core.Project) (bool, error) { return true, nil },
		WithRuntimeFence: func(_ context.Context, scope ProjectRelinkScope, change func() error) error {
			if len(scope.TargetIDs) != 1 || scope.TargetIDs[0] != otherID {
				t.Fatalf("placeholder not fenced: %+v", scope)
			}
			if err := change(); err != nil {
				return err
			}
			if _, err := broker.Lookup(token); !errors.Is(err, permissions.ErrInactive) {
				t.Fatalf("absorbed epoch-zero broker authority remained live inside fence: %v", err)
			}
			return nil
		},
	})
	placeholder := &core.Project{ID: "proj_relink_shell", Name: "empty auto-open", RootPath: root, Mode: core.ModeLeader,
		LeaderEmployeeID: "bot_leader", DefaultEmployeeID: "bot_backend_senior"}
	if err := s.store.CreateProjectRelinkPlaceholder(ctx, placeholder); err != nil {
		t.Fatal(err)
	}
	broker, otherID = s.services.Permissions, placeholder.ID
	// This token has no actual job. It models stale broker state after the
	// runtime admits relink; an epoch-zero absorbed ID has no SQL row left.
	var cleanup func()
	token, cleanup = broker.Register(ctx, permissions.Run{RunID: "stale-token", ProjectID: otherID, Root: root})
	defer cleanup()
	if reply := relinkPatch(s, root, 0); reply.Code != 200 || !strings.Contains(reply.Body.String(), `"absorbed_project_id":"`+otherID+`"`) {
		t.Fatalf("absorption response: %d %s", reply.Code, reply.Body)
	}
}

func TestProjectRelinkErrorsAndOfflineSSH(t *testing.T) {
	s, _, root := newProjectRelinkAPI(t, ProjectRelinkDeps{Publications: &ProjectPublicationGate{},
		WithRuntimeFence: func(_ context.Context, _ ProjectRelinkScope, work func() error) error { return work() },
	})
	body := map[string]any{"path": root, "expected_binding_revision": 0}
	if r := relinkAPIRequest(s, "PATCH", "/api/projects/proj_relink_source/path", body, false); r.Code != 401 {
		t.Fatalf("unauthenticated PATCH: %d %s", r.Code, r.Body)
	}
	if w := relinkPatch(s, "relative", 0); w.Code != 400 || !strings.Contains(w.Body.String(), `"invalid_path"`) {
		t.Fatalf("invalid path response: %d %s", w.Code, w.Body)
	}
	if w := relinkPatch(s, root, 1); w.Code != 409 || !strings.Contains(w.Body.String(), `"stale_binding"`) {
		t.Fatalf("stale binding response: %d %s", w.Code, w.Body)
	}
	occupied := &core.Project{ID: "proj_existing", Name: "already configured", RootPath: root}
	if err := s.store.UpsertProject(context.Background(), occupied); err != nil {
		t.Fatal(err)
	}
	if w := relinkPatch(s, root, 0); w.Code != 409 || !strings.Contains(w.Body.String(), `"path_in_use"`) ||
		!strings.Contains(w.Body.String(), `"target_project_id":"proj_existing"`) || !strings.Contains(w.Body.String(), `"target_project_name":"already configured"`) {
		t.Fatalf("conflict response: %d %s", w.Code, w.Body)
	}
	remote := &core.Project{ID: "proj_ssh_relink", Name: "remote", Workspace: &core.WorkspaceRef{
		Kind: core.WorkspaceSSH, AuthorityID: "verified-authority", CanonicalRoot: "/old", RootIdentity: "disk:1", OS: "linux", Arch: "amd64", PathFlavor: "posix"}}
	if err := s.store.UpsertProject(context.Background(), remote); err != nil {
		t.Fatal(err)
	}
	if w := relinkAPIRequest(s, "PATCH", "/api/projects/proj_ssh_relink/path", body, true); w.Code != 403 || !strings.Contains(w.Body.String(), `"inaccessible"`) {
		t.Fatalf("offline SSH fell back to the valid local folder: %d %s", w.Code, w.Body)
	}
}
