//go:build darwin || linux

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
)

type managedProbe struct {
	run  permissions.Run
	done chan struct{}
}

func TestExecutionThreeRoots(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "probe.db"))
	notificationMust(t, err)
	f := &restoreFixture{t: t, db: db, root: t.TempDir(), project: "proj_botsteam"}
	f.git("init", "-q")
	f.put("index.html", "MAIN")
	f.put("theme.css", "MAIN")
	f.git("add", ".")
	f.git("-c", "user.name=Tester", "-c", "user.email=test@example.com", "commit", "-qm", "base")
	p, err := db.GetProject(ctx, f.project)
	f.must(err)
	p.RootPath = f.root
	f.must(db.UpsertProject(ctx, p))
	emp, err := db.GetEmployee(ctx, "bot_frontend")
	f.must(err)
	emp.ProviderID = "offline"
	emp.ModelID = "offline-model"
	f.must(db.UpsertEmployee(ctx, emp))
	m := worktree.NewManager(dir)
	probes := make(chan managedProbe, 1)
	// Exercise only the pre-launch boundary; a production broker is not supplied.
	eng := engine.NewEngine(db, engine.Options{Worktrees: m, PiPath: "/nonexistent", PrepareManagedRun: func(ctx context.Context, task *core.Task, p *core.Project, emp *core.Employee, id string, target core.ExecutionTarget) (engine.RunSetup, error) {
		probe := managedProbe{run: permissions.Run{RunID: id, TaskID: task.ID, ProjectID: p.ID, EmployeeID: emp.ID, Root: target.Root, Context: ctx, BindingRevision: target.Ref.ProjectBindingRevision}, done: make(chan struct{})}
		select {
		case probes <- probe:
		case <-ctx.Done():
			return engine.RunSetup{}, ctx.Err()
		}
		select {
		case <-probe.done:
		case <-ctx.Done():
		}
		return engine.RunSetup{}, errors.New("end offline probe before Pi launch")
	}})
	t.Cleanup(func() { eng.Close(context.Background()) })
	f.s = NewServer(db, eng, nil)
	broker := permissions.New(time.Second, nil)
	f.s.ConfigureServices(Services{DataDir: dir, Permissions: broker, Worktrees: m})
	bin := t.TempDir()
	f.must(os.WriteFile(filepath.Join(bin, "gopls"), []byte(`#!/bin/sh
read -r line
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}'
read -r line
read -r line
printf '{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"%s"}]}}\n' "$(cat index.html)"
`), 0700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	token := f.s.LoginToken()
	get := func(path string) map[string]any { t.Helper(); return f.call("GET", path, token, false, nil, 200) }
	selectors := map[string]string{"MAIN": ""}
	roots := map[string]string{"MAIN": f.root}
	bindings := map[string]core.ExecutionBinding{}
	for _, name := range []string{"AAAA", "BBBB"} {
		c, err := db.CreateConversation(ctx, f.project, name)
		f.must(err)
		x, err := m.Ensure(ctx, f.project, f.root, name)
		f.must(err)
		b, err := db.CreateExecutionBinding(ctx, core.ExecutionBinding{ID: "wb_" + name, ProjectID: f.project, ConversationID: c.ID, Scope: name, Kind: core.BindingManaged, Generation: 1, RepositoryRoot: x.RepositoryRoot, RepositoryIdentity: x.RepositoryIdentity, CommonDir: x.CommonDir, CanonicalRoot: x.CanonicalRoot, BaseCommit: x.BaseCommit, BaseTree: x.BaseTree})
		f.must(err)
		f.must(db.ReadyExecutionBinding(ctx, b, x.WorktreeIdentity, x.HeadSHA))
		f.must(db.SelectExecution(ctx, f.project, c.ID, core.ExecutionRef{BindingID: b.ID, Generation: 1}))
		bindings[name] = b
		selectors[name] = "&binding_id=" + b.ID + "&generation=1&selection_revision=1&conversation_id=" + c.ID
		roots[name] = x.CanonicalRoot
		f.must(os.WriteFile(filepath.Join(x.CanonicalRoot, "theme.css"), []byte(name), 0600))
		f.call("POST", "/api/file", token, true, map[string]any{"project_id": f.project, "path": "index.html", "version": fileVersion([]byte("MAIN")), "content": name, "generation": 1, "binding_id": b.ID, "selection_revision": 1, "conversation_id": c.ID}, 200)
		for _, method := range []string{"POST", "DELETE"} {
			route := "/api/projects/" + f.project + "/worktrees/" + name
			if method == "POST" {
				route += "/run-setup"
			}
			if result := f.call(method, route, token, true, nil, 409); result["error"] != "workspace_owned_by_conversation" {
				t.Fatal(result)
			}
		}
	}
	if list := get("/api/projects/" + f.project + "/worktrees"); len(list["worktrees"].([]any)) != 0 {
		t.Fatal(list)
	}
	links := map[string]string{}
	for _, name := range []string{"MAIN", "AAAA", "BBBB"} {
		q := "?project_id=" + f.project + "&path=index.html" + selectors[name]
		if data := get("/api/file" + q); data["content"] != name {
			t.Fatal(data)
		}
		diff := get("/api/diff" + q)
		if name != "MAIN" && !strings.Contains(diff["diff"].(string), "+"+name) {
			t.Fatal(diff)
		}
		link := get("/api/preview" + q)["url"].(string)
		links[name] = link
		for _, asset := range []string{link, strings.TrimSuffix(link, "index.html") + "theme.css"} {
			w := notifyLocal(f.s, "GET", asset, "")
			if w.Code != 200 || w.Body.String() != name {
				t.Fatal(asset, w.Code, w.Body.String())
			}
		}
		run := permissions.Run{RunID: "main", TaskID: "main", ProjectID: f.project, EmployeeID: emp.ID, Root: roots[name], Context: ctx}
		var probe managedProbe
		if name != "MAIN" {
			b := bindings[name]
			_, err := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: f.project, ConversationID: b.ConversationID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: name})
			f.must(err)
			select {
			case probe = <-probes:
			case <-time.After(5 * time.Second):
				t.Fatal("no managed setup")
			}
			run = probe.run
		} else {
			run.Root, err = filepath.EvalSymlinks(run.Root)
			f.must(err)
		}
		f.must(broker.SetPolicy(permissions.Policy{ProjectID: f.project, Root: run.Root, Capabilities: []string{"mcp_execute", "file_read", "file_write"}}))
		testToken, cleanup := broker.Register(run.Context, run)
		registered, err := broker.Lookup(testToken)
		f.must(err)
		w := httptest.NewRecorder()
		f.s.serveCodeQuery(ctx, w, registered, json.RawMessage(`{"operation":"go_search","args":{"query":"Probe"}}`))
		if w.Code != 200 || !strings.Contains(w.Body.String(), name) {
			t.Fatal(w.Code, w.Body.String())
		}
		data := f.call("POST", "/api/runtime/file", testToken, false, map[string]any{"name": "read", "call_id": "read-" + name, "args": map[string]string{"path": "index.html"}}, 200)
		encoded, _ := json.Marshal(data)
		if !strings.Contains(string(encoded), name) {
			t.Fatal(data)
		}
		if probe.done != nil {
			f.call("POST", "/api/runtime/file", testToken, false, map[string]any{"name": "write", "call_id": "write-" + name, "args": map[string]string{"path": "output.txt", "content": name}}, 200)
			raw, err := os.ReadFile(filepath.Join(roots[name], "output.txt"))
			f.must(err)
			if string(raw) != name {
				t.Fatal("native write crossed roots")
			}
			if _, err = os.Stat(filepath.Join(f.root, "output.txt")); !os.IsNotExist(err) {
				t.Fatal("native write reached main")
			}
		}
		cleanup()
		if probe.done != nil {
			execution, ok := engine.PreparedExecution(run.Context)
			if !ok {
				t.Fatal("no frozen target")
			}
			runtimeURL := f.s.previewCapability(execution, "index.html", run.RunID)
			if w := notifyLocal(f.s, "GET", runtimeURL, ""); w.Code != 200 || w.Body.String() != name {
				t.Fatal("runtime preview", w.Code, w.Body.String())
			}
			lists := make(chan string, 5)
			for range 5 {
				go func() {
					w := notifyLocal(f.s, "GET", "/api/files?project_id="+f.project+selectors[name], "")
					if w.Code != 200 || !strings.Contains(w.Body.String(), "output.txt") {
						lists <- w.Body.String()
						return
					}
					lists <- ""
				}()
			}
			close(probe.done)
			for range 5 {
				if failure := <-lists; failure != "" {
					t.Fatal("file list at release", failure)
				}
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				b, err := db.ExecutionBinding(ctx, bindings[name].ID)
				f.must(err)
				if b.State == core.BindingRetained {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("lease not released", b)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err = f.s.validateRunRoot(ctx, run); err == nil {
				t.Fatal("stale run valid")
			}
			if w := notifyLocal(f.s, "GET", runtimeURL, ""); w.Code != 404 {
				t.Fatal("runtime preview survived release", w.Code)
			}
		}
	}
	f.must(db.SelectExecution(ctx, f.project, bindings["AAAA"].ConversationID, core.ExecutionRef{SelectionRevision: 1}))
	if notifyLocal(f.s, "GET", links["AAAA"], "").Code != 404 {
		t.Fatal("stale preview still served")
	}
	if notifyLocal(f.s, "GET", links["BBBB"], "").Body.String() != "BBBB" {
		t.Fatal("wrong binding invalidated")
	}
	f.call("GET", "/api/file?project_id="+f.project+"&path=index.html"+selectors["AAAA"], token, false, nil, 400)
}
