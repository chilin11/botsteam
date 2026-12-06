package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/permissions"
)

func TestPiFileAuthorizationKeepsWorkspaceBoundaryAndWriteApprovals(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	root, outside := t.TempDir(), t.TempDir()
	projectID := "proj_botsteam"
	pending := make(chan permissions.Request, 2)
	broker := permissions.New(5*time.Second, func(r permissions.Request) {
		if r.Status == "pending" {
			pending <- r
		}
	})
	if err := broker.SetPolicy(permissions.Policy{ProjectID: projectID, Root: root}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker})
	register := func(id string, groups []string) string {
		token, cleanup := broker.Register(ctx, permissions.Run{RunID: id, TaskID: id, ProjectID: projectID, Root: root, ToolCapabilities: groups})
		t.Cleanup(cleanup)
		return token
	}
	pi, disabled := register("pi", nil), register("disabled", []string{})
	post := func(token, endpoint string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		r := request("POST", "/api/runtime/"+endpoint, strings.NewReader(string(raw))).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	file := filepath.Join(outside, "01_home.png")
	if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := map[string]any{"tool": "read", "call_id": "read", "input": map[string]string{"path": file}}
	for _, tc := range []struct {
		token  string
		status int
	}{{pi, 403}, {disabled, 403}} {
		if w := post(tc.token, "authorize", read); w.Code != tc.status {
			t.Fatalf("want %d got %d %s", tc.status, w.Code, w.Body.String())
		}
	}
	read["acp_host_files"] = true
	if w := post(pi, "authorize", read); w.Code != 400 {
		t.Fatalf("request could override scope: %d", w.Code)
	}
	if w := post(pi, "file", map[string]any{"name": "read", "call_id": "direct", "args": map[string]string{"path": file}}); w.Code != 403 {
		t.Fatalf("BotsTeam's file executor escaped scope: %d %s", w.Code, w.Body.String())
	}
	newFile := filepath.Join(root, "new.txt")
	if w := post(disabled, "authorize", map[string]any{"tool": "write", "call_id": "disabled", "input": map[string]string{"path": "new.txt"}}); w.Code != 403 {
		t.Fatalf("disabled file group accepted a workspace write: %d", w.Code)
	}
	for _, allow := range []bool{false, true} {
		ch := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			ch <- post(pi, "authorize", map[string]any{"tool": "write", "call_id": "write", "input": map[string]string{"path": "new.txt"}})
		}()
		select {
		case r := <-pending:
			if r.Capability != "file_write" || r.Resource != newFile {
				t.Fatalf("wrong approval: %+v", r)
			}
			broker.Resolve(r.ID, allow)
		case w := <-ch:
			t.Fatalf("skipped write approval: %d %s", w.Code, w.Body.String())
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		want := 403
		if allow {
			want = 200
		}
		if w := <-ch; w.Code != want {
			t.Fatalf("approve=%t want %d, got %d %s", allow, want, w.Code, w.Body.String())
		}
		if _, err := os.Stat(newFile); !os.IsNotExist(err) {
			t.Fatalf("authorize performed file I/O: %v", err)
		}
		if !allow && len(broker.Claims(projectID)) != 0 {
			t.Fatal("refused write retained its lease")
		}
	}
}
