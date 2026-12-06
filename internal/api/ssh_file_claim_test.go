//go:build linux || darwin

package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
)

func TestSSHFileClaimUsesAuthorityNotProjectOrRoot(t *testing.T) {
	f := newLocalAgentSSHFixture(t)
	ctx := t.Context()
	ws := f.project.Workspace
	var approvals []permissions.Request
	broker := permissions.New(time.Second, func(r permissions.Request) { approvals = append(approvals, r) })
	rootKey := permissions.RemoteRootKey(ws.AuthorityID, ws.RootIdentity)
	s := NewServer(f.db, nil, nil)
	s.ConfigureServices(Services{Remote: f.svc, Permissions: broker})
	if err := broker.SetPolicy(permissions.Policy{ProjectID: f.project.ID, Root: rootKey, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	run := permissions.Run{RunID: "writer", TaskID: "writer-task", ProjectID: f.project.ID, Root: rootKey}
	_, finish := broker.Register(ctx, run)
	defer finish()
	ref, err := f.svc.Manager.Resolve(ctx, f.id, f.remoteRoot)
	if err != nil {
		t.Fatal(err)
	}
	nonce, err := newRunNonce()
	if err != nil {
		t.Fatal(err)
	}
	tools, err := f.svc.Manager.BindTools(f.id, remotessh.ToolRunRequest{RunHandle: run.RunID, RunNonce: nonce, Workspace: ref})
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Stop(context.Background())
	f.svc.mu.Lock()
	f.svc.localTools[run.RunID] = &remoteToolBinding{runID: run.RunID, tools: tools}
	f.svc.mu.Unlock()
	const name = "input.txt"
	resource := remoteResource(ws.CanonicalRoot, name)
	post := func(call string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"call_id":%q,"name":"write","args":{"path":%q,"content":"published"}}`, call, name)
		s.serveSSHFile(ctx, w, httptest.NewRequest("POST", "/api/runtime/file", strings.NewReader(body)), run)
		return w
	}
	// The other project has a different checkout root but reaches the same
	// absolute resource. Only the authority should decide these two outcomes.
	for _, authority := range []string{ws.AuthorityID, "unrelated-authority"} {
		other := permissions.Run{RunID: "other-" + authority, TaskID: "other-task", ProjectID: "other-project", Root: permissions.RemoteRootKey(authority, "parent-checkout")}
		_, done := broker.Register(ctx, other)
		if err := broker.BeginSSHFile(ctx, other, "reserve", authority, resource); err != nil {
			t.Fatal(err)
		}
		broker.Release(other, "reserve")
		w := post("attempt-" + authority)
		done()
		if authority == ws.AuthorityID {
			if w.Code != 403 || !strings.Contains(w.Body.String(), resource) || strings.Contains(w.Body.String(), authority) || len(broker.List(run.ProjectID)) != 0 {
				t.Fatalf("same authority: %d %s", w.Code, w.Body.String())
			}
		} else if w.Code != 200 || !strings.Contains(w.Body.String(), `"path":"input.txt"`) {
			t.Fatalf("different authority: %d %s", w.Code, w.Body.String())
		}
	}
	if got := broker.Claims(run.ProjectID); len(got) != 1 || got[resource] != run.TaskID {
		t.Fatalf("display claim: %v", got)
	}
	if len(approvals) != 1 || approvals[0].Resource != resource {
		t.Fatalf("approval target: %+v", approvals)
	}
	if got, err := os.ReadFile(filepath.Join(f.remoteRoot, name)); err != nil || string(got) != "published" {
		t.Fatalf("published file: %q, %v", got, err)
	}
}
