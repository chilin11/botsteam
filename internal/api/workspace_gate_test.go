//go:build darwin || linux

package api

import (
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkspacePublicationIsolation(t *testing.T) {
	for _, route := range []string{"setup", "finish-preview"} {
		t.Run(route, func(t *testing.T) {
			f := workspaceTest(t, true)
			ctx := t.Context()
			signal := t.TempDir()
			started, release := filepath.Join(signal, "started"), filepath.Join(signal, "release")
			pause := "touch '" + started + "'; while [ ! -e '" + release + "' ]; do sleep 0.05; done"
			if route == "setup" {
				f.must(os.Mkdir(filepath.Join(f.root, ".botsteam"), 0700))
				f.put(".botsteam/worktree.json", jsonString(map[string]string{"setup": pause}))
				f.git("add", ".")
				f.git("-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "setup")
			}
			f.create()
			conv, err := f.db.CreateConversation(ctx, f.project, "B")
			f.must(err)
			b := *f
			b.route = "/api/conversations/" + conv.ID + "/workspace"
			b.conv = conv.ID
			b.send("switch", map[string]any{"mode": "managed_worktree", "strategy": "create", "request_id": "create-B", "expected_selection_revision": 0}, 201)
			b.b, err = f.db.LatestExecution(ctx, b.project, b.conv)
			f.must(err)
			other := &core.Project{ID: "another", RootPath: t.TempDir(), Name: "Other", Mode: core.ModeDirect, DefaultEmployeeID: "bot_frontend"}
			f.must(f.db.UpsertProject(ctx, other))
			emp, err := f.db.GetEmployee(ctx, "bot_frontend")
			f.must(err)
			emp.ProviderID = core.ACPProviderID
			emp.ModelID = "gemini"
			f.must(f.db.UpsertEmployee(ctx, emp))
			broker := permissions.New(time.Second, nil)
			f.s.services.Permissions = broker
			main, err := filepath.EvalSymlinks(f.root)
			f.must(err)
			f.must(broker.SetPolicy(permissions.Policy{ProjectID: f.project, Root: main, Capabilities: []string{"file_write"}}))
			token, stop := broker.Register(ctx, permissions.Run{ProjectID: f.project, Root: main, RunID: "shared", TaskID: "shared", EmployeeID: "bot_leader"})
			defer stop()
			body := map[string]any{"project_id": f.project, "binding_id": f.b.ID, "generation": 1, "expected_selection_revision": 1}
			if route == "setup" {
				_, sha, _ := f.s.worktreeManager().InspectScripts(f.project, f.root)
				status := f.call("GET", f.route+"?project_id="+f.project, f.s.LoginToken(), false, nil, 200)
				if status["binding"].(map[string]any)["script_setup"] != pause {
					t.Fatal("setup command not disclosed before approval")
				}
				_, err := f.s.worktreeManager().ApproveScripts(f.project, f.root, sha)
				f.must(err)
				body["confirm"] = true
				body["request_id"] = "setup"
				body["script_sha"] = sha
			} else {
				body["action"] = "discard"
				git, err := exec.LookPath("git")
				f.must(err)
				script := "#!/bin/sh\ncase \" $* \" in *' write-tree '*) " + pause + ";; esac\nexec '" + git + "' \"$@\"\n"
				f.must(os.WriteFile(filepath.Join(signal, "git"), []byte(script), 0700))
				t.Setenv("PATH", signal+":"+os.Getenv("PATH"))
			}
			req := httptest.NewRequest("POST", "http://localhost:8099"+f.route+"/"+route, strings.NewReader(jsonString(body)))
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Authorization", "Bearer "+f.s.LoginToken())
			req.Header.Set("X-Botsteam-CSRF", f.s.security.csrf)
			out := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); f.s.ServeHTTP(out, req) }()
			defer func() {
				_ = os.WriteFile(release, nil, 0600)
				<-done
				if out.Code != 200 {
					t.Error(out.Code, out.Body.String())
				}
			}()
			for deadline := time.Now().Add(7 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(started); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("operation never reached pause")
				}
			}
			f.call("POST", "/api/tasks", f.s.LoginToken(), true, map[string]string{"project_id": other.ID, "assigned_employee_id": emp.ID, "mode": "direct", "title": "admit only"}, 201)
			f.call("POST", "/api/runtime/file", token, false, map[string]any{"name": "write", "call_id": "shared-write", "args": map[string]string{"path": "shared.txt", "content": "MAIN"}}, 200)
			b.call("POST", "/api/file", b.s.LoginToken(), true, map[string]any{"project_id": b.project, "conversation_id": b.conv, "binding_id": b.b.ID, "generation": 1, "selection_revision": 1, "path": "other.txt", "version": "new", "content": "B"}, 200)
			if f.read("shared.txt") != "MAIN" {
				t.Fatal("shared write missing")
			}
			if data, err := os.ReadFile(filepath.Join(b.b.CanonicalRoot, "other.txt")); err != nil || string(data) != "B" {
				t.Fatal(err)
			}
		})
	}
}
