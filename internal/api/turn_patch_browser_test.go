package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/api"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

// Explicit opt-in; no browser installation, user profile, model or app instance.
func TestTurnPatchBrowser(t *testing.T) {
	chrome := os.Getenv("BOTSTEAM_TEST_CHROME")
	if chrome == "" {
		t.Skip("set BOTSTEAM_TEST_CHROME to an installed Chromium")
	}
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	root, data := t.TempDir(), t.TempDir()
	project := "proj_botsteam"
	for _, task := range []*core.Task{{ID: "turn", ProjectID: project, Title: "Turn", AssignedEmployeeID: "bot_leader", Mode: core.ModeLeader}, {ID: "child", ParentID: "turn", ProjectID: project, Title: "Edit", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}} {
		if err := db.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	broker := permissions.New(time.Second, nil)
	if err := broker.SetPolicy(permissions.Policy{ProjectID: project, Root: root, Capabilities: []string{"file_write"}}); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureServices(api.Services{Permissions: broker, DataDir: data})
	token, end := broker.Register(ctx, permissions.Run{RunID: "write", TaskID: "child", ProjectID: project, Root: root, EmployeeID: "bot_frontend"})
	defer end()
	r := request("POST", "/api/runtime/file", strings.NewReader(`{"name":"write","call_id":"w","args":{"path":"ui.js","content":"<b>Historical line</b>\n"}}`))
	r.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if err := os.Remove(filepath.Join(root, "ui.js")); err != nil {
		t.Fatal(err)
	}
	if err := db.FinalizeTask(ctx, "child", "", core.TaskCompleted, core.RunSettled, "ok", "", &core.HandoffContract{SourceTaskID: "child", SourceEmployeeID: "bot_frontend", Summary: "ok", ChangedFiles: []string{"ui.js", "legacy.txt"}}); err != nil {
		t.Fatal(err)
	}
	solo := &core.Task{ID: "solo", ProjectID: project, Title: "Direct edit", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}
	if err := db.CreateTask(ctx, solo); err != nil {
		t.Fatal(err)
	}
	p := &core.Project{ID: project, RootPath: root, Mode: core.ModeLeader}
	emp := &core.Employee{ID: solo.AssignedEmployeeID, ProviderID: core.ACPProviderID}
	setup, err := srv.PrepareLocalACPRun(ctx, solo, p, emp, "observed")
	if err != nil || setup.ACPFileDiff == nil {
		t.Fatal("missing local diff observer", err)
	}
	const changed = "ui#menu%25.js"
	if got := setup.ACPFileDiff(filepath.Join(root, changed), "old render\n", "new render\n", true); got != changed {
		t.Fatalf("diff path=%q", got)
	}
	if err := os.WriteFile(filepath.Join(root, changed), []byte("unrelated worktree text"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../other.txt", ".env", filepath.Join(data, "private.txt")} {
		if got := setup.ACPFileDiff(path, "old", "new", true); got != "" {
			t.Fatalf("recorded protected path %q", got)
		}
	}
	if err := os.Symlink(data, filepath.Join(root, "alias")); err == nil {
		if got := setup.ACPFileDiff("alias/file.txt", "old", "new", true); got != "" {
			t.Fatal("retained through symbolic link")
		}
	}
	allow := map[string]bool{"dom.js": true, "messages.js": true, "turn-usage.js": true, "file-actions.js": true, "workbench.js": true, "file-editor.js": true, "turn-changes.js": true, "remote.js": true}
	web := filepath.Join("..", "..", "web")
	mux := http.NewServeMux()
	mux.Handle("/api/", srv)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if name := strings.TrimPrefix(r.URL.Path, "/"); allow[name] {
			http.ServeFile(w, r, filepath.Join(web, name))
			return
		}
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `<!doctype html><meta charset=utf-8><div id="turn"></div><div id="editor-pane" style="display:none"><textarea id="code-content"></textarea></div><output id="result"></output><script src="dom.js"></script><script src="remote.js"></script><script src="file-actions.js"></script><script src="workbench.js"></script><script src="messages.js"></script><script src="turn-usage.js"></script><script src="file-editor.js"></script><script src="turn-changes.js"></script><script>
(async()=>{try{
 await fetch('/api/session');const project={id:'proj_botsteam',root_path:'/isolated'}, seen=[], o={api:u=>(seen.push(u),fetch(u)),project:()=>project,language:()=>'en',workbench:()=>null,name:id=>id};
 const editor=new BotsTeamFileEditor(o);let pending; const changes=new BotsTeamTurnChanges({...o,open:(...args)=>pending=editor.openTurn(...args)}); const card=changes.card({id:'turn',children:[{id:'child',status:'completed'}]});document.querySelector('#turn').append(card);card.querySelector('summary').click();
 await new Promise(resolve=>{const check=()=>card.querySelectorAll('.turn-changes-row').length===2?resolve():setTimeout(check,10);check()});
 const [real,old]=card.querySelectorAll('.turn-changes-row'); real.click();await pending; const pane=()=>document.querySelector('#editor-pane + section');
 if(!pane().innerText.includes('<b>Historical line</b>')||pane().querySelector('b,textarea,[contenteditable]')||!pane().innerText.includes('Turn diff · read only'))throw Error('missing or editable historical content');
 old.click();await pending;if(!pane().innerText.includes('Diff unavailable')||pane().innerText.includes('Historical line'))throw Error('old diff was substituted');
 if(seen.length!==3||seen.some(u=>!u.startsWith('/api/tasks/turn/changes')))throw Error('unexpected requests '+seen.join(','));pane().querySelector('button').click();if(pane())throw Error('close failed');
 const solo={id:'solo',project_id:'proj_botsteam',assigned_employee_id:'bot_frontend',status:'completed',created_at:'2026-01-01T00:00:00Z'};
 const msg=new BotsTeamMessageProjection(),path='ui#menu%25.js', send=(id,type,payload)=>msg.ingest({id,type,task_id:solo.id,run_id:'observed',created_at:solo.created_at,payload:JSON.stringify(payload)});
 send(1,'run_starting',{});send(2,'tool_execution_end',{toolName:'edit',toolCallId:'edit',changedPaths:[path]});send(3,'task_completed',{reply:'Done'});
 const entries=msg.project([solo]), nodes=entries.map(()=>document.createElement('div')), usage=new BotsTeamTurnUsage({...o,scope:()=>project.id,api:async()=>({ok:true,json:async()=>({task_id:solo.id,project_id:project.id,ready:true,bots:[]})})});
 document.querySelector('#turn').replaceChildren(...usage.layout(msg.group(entries,[solo]),entries,nodes,g=>changes.card(g)));
 const direct=document.querySelector('#turn .turn-changes');if(!direct || direct.open || !direct.querySelector('summary').innerText.includes('1 file'))throw Error('missing direct-turn disclosure');
 direct.querySelector('summary').click();direct.querySelector('button.turn-changes-row').click();await pending;
 if(!pane().querySelector('.diff-line.del').innerText.includes('old render')||!pane().querySelector('.diff-line.add').innerText.includes('new render')||!pane().innerText.includes('Antigravity tool report')||pane().innerText.includes('unrelated worktree text'))throw Error('incorrect ACP historical diff');
 if(seen.length!==4||!seen[3].startsWith('/api/tasks/solo/changes/file?')||new URL(seen[3],location.href).searchParams.get('path')!==path)throw Error('incorrect receipt identity '+seen.join(','));
 document.querySelector('#result').textContent='PATCH_BROWSER_PASS';
}catch(error){document.querySelector('#result').textContent='FAILED '+error.message}})()</script>`)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	deadline, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(deadline, chrome, "--headless", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--no-first-run", "--no-default-browser-check", "--use-mock-keychain", "--password-store=basic", "--user-data-dir="+t.TempDir(), "--disable-extensions", "--dump-dom", "--virtual-time-budget=7000", ts.URL)
	raw, err := cmd.Output()
	if err != nil || !strings.Contains(string(raw), `<output id="result">PATCH_BROWSER_PASS</output>`) {
		t.Fatalf("isolated Chromium: %v\n%s", err, raw)
	}
}
