package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/gitref"
	"botsteam/internal/store"
)

func turnFixture(t *testing.T) (*store.Store, func(string, int) map[string]any, func(string, string, string, string)) {
	t.Helper()
	srv, db, request := setupTestServer(t)
	t.Cleanup(func() { db.Close() })
	get := func(path string, status int) map[string]any {
		t.Helper()
		r := request("GET", "/api/tasks/"+path, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		var v map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	create := func(id, parent, employee, kind string) {
		t.Helper()
		if err := db.CreateTask(context.Background(), &core.Task{ID: id, ParentID: parent, ProjectID: "proj_botsteam", Title: id, Mode: core.ModeDirect, AssignedEmployeeID: employee, Kind: kind, ReadOnly: kind == core.TaskKindReview}); err != nil {
			t.Fatal(err)
		}
	}
	return db, get, create
}

func TestHistoricalTurnReview(t *testing.T) {
	db, get, create := turnFixture(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	repo := t.TempDir()
	root := filepath.Join(repo, "nested")
	must(os.Mkdir(root, 0700))
	must(exec.Command("git", "init", "-q", repo).Run())
	p, err := db.GetProject(ctx, "proj_botsteam")
	must(err)
	p.RootPath = root
	must(db.UpsertProject(ctx, p))
	create("old", "", "bot_leader", "")
	create("member", "old", "bot_frontend", "")
	create("other", "old", "bot_backend_senior", "")
	create("next", "", "bot_leader", "")
	put := func(path, text string) { t.Helper(); must(os.WriteFile(filepath.Join(root, path), []byte(text), 0600)) }
	capture := func(id, stage string) { t.Helper(); _, err := gitref.CaptureTurnRef(ctx, root, id, stage); must(err) }
	path := "界面 a.txt"
	put(path, "before\n")
	put("deleted", "gone\n")
	capture("old", "before")
	put(path, "historical\n")
	must(os.Remove(filepath.Join(root, "deleted")))
	put("large", strings.Repeat("x", 513<<10))
	put("binary", "\x00data")
	put("many", strings.Repeat("line\n", 2001))
	capture("old", "after")
	capture("next", "before")
	put(path, "current\n")
	put("later", "other turn\n")
	capture("next", "after")
	must(db.UpdateTaskStatus(ctx, "old", core.TaskCompleted))
	must(db.UpdateTaskStatus(ctx, "other", core.TaskRunning))
	must(db.SaveHandoff(ctx, engine.BuildHandoff("member", "bot_frontend", "", "", "", []string{path}, "", "", 1)))
	_, err = db.RecordEvent(ctx, "other", "", "tool_execution_end", `{"toolName":"edit","args":{"path":"界面 a.txt"},"isError":false,"changes":{"added":10,"removed":8}}`)
	must(err)
	v := get("member/review?project_id=proj_botsteam", 200)
	if v["task_id"] != "old" || v["baseline"] != "turn_snapshot" || v["running"] != true {
		t.Fatal(v)
	}
	files := map[string]map[string]any{}
	for _, item := range v["files"].([]any) {
		f := item.(map[string]any)
		files[f["path"].(string)] = f
	}
	f := files[path]
	if len(files) != 5 || f["multiple_authors"] != true || f["has_running"] != true || f["has_unfinished"] != true || len(f["authors"].([]any)) != 2 || f["additions"] != float64(1) || f["deletions"] != float64(1) || files["deleted"]["status"] != "deleted" || files["binary"]["binary"] != true || files["many"]["truncated"] != true {
		t.Fatal(files)
	}
	version, _ := f["review_version"].(string)
	if len(version) != 64 || files["deleted"]["review_version"] == nil {
		t.Fatal("missing historical versions", files)
	}
	for _, name := range []string{"binary", "large", "many"} {
		if _, ok := files[name]["review_version"]; ok {
			t.Fatalf("incomplete detail has a version: %s", name)
		}
	}
	detail := get("old/review/file?path="+url.QueryEscape(path), 200)
	if detail["drifted"] != true || !strings.Contains(detail["diff"].(string), "+historical") || strings.Contains(detail["diff"].(string), "current") {
		t.Fatal(detail)
	}
	if d := get("old/review/file?path=deleted", 200); d["drifted"] != false || d["status"] != "deleted" {
		t.Fatal(d)
	}
	if d := get("old/review/file?path=large", 200); d["truncated"] != true || d["drifted"] != nil {
		t.Fatal(d)
	}
	get("old/review/file?path=../outside", 400)
	get("old/review?project_id=wrong", 404)
	get("missing/evidence", 404)
	versions := func() map[string]any {
		t.Helper()
		out := map[string]any{}
		for _, item := range get("old/review", 200)["files"].([]any) {
			file := item.(map[string]any)
			out[file["path"].(string)] = file["review_version"]
		}
		return out
	}
	put(path, "replacement\n")
	if versions()[path] != version {
		t.Fatal("live workspace changed the sealed version")
	}
	capture("old", "after")
	updated := versions()
	if updated[path] == nil || updated[path] == version || updated["deleted"] != files["deleted"]["review_version"] {
		t.Fatal("same counts must not conceal changed content or invalidate other paths", updated)
	}
	create("missingafter", "", "bot_leader", "")
	capture("missingafter", "before")
	put(path, "newest\n")
	must(db.UpdateTaskStatus(ctx, "missingafter", core.TaskCompleted))
	if d := get("missingafter/review/file?path="+url.QueryEscape(path), 200); d["baseline"] != "write_patch" || d["diff"] != "" || d["reason"] != "snapshot_unavailable" {
		t.Fatal(d)
	}
}

func TestTurnReviewFallback(t *testing.T) {
	db, get, create := turnFixture(t)
	ctx := context.Background()
	p, err := db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	p.RootPath = t.TempDir()
	if err = db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	create("local", "", "bot_frontend", "")
	for _, raw := range []string{`{"toolName":"write","toolCallId":"a","args":{"path":"file"}}`, `{"toolName":"write","toolCallId":"a","changes":{"added":2,"removed":1}}`, `{"toolName":"write","isError":true,"args":{"path":"failed"}}`} {
		kind := "tool_execution_end"
		if strings.Contains(raw, `"file"`) {
			kind = "tool_execution_start"
		}
		if _, err = db.RecordEvent(ctx, "local", "", kind, raw); err != nil {
			t.Fatal(err)
		}
	}
	v := get("local/review", 200)
	if v["reason"] != "not_git_repository" || len(v["files"].([]any)) != 1 || v["files"].([]any)[0].(map[string]any)["additions"] != float64(2) {
		t.Fatal(v)
	}
	if _, ok := v["files"].([]any)[0].(map[string]any)["review_version"]; ok {
		t.Fatal("legacy events without run or receipt must omit review_version")
	}
	remote := &core.Project{ID: "remote-review", Name: "Remote", Mode: core.ModeDirect, DefaultEmployeeID: "bot_frontend", LeaderEmployeeID: "bot_leader", SettingsJSON: "{}", Workspace: &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/srv/fixture", RootIdentity: "device:inode", OS: "linux", Arch: "amd64", PathFlavor: "posix"}}
	if err = db.UpsertProject(ctx, remote); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateTask(ctx, &core.Task{ID: "sshturn", Title: "remote", ProjectID: remote.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect}); err != nil {
		t.Fatal(err)
	}
	if v := get("sshturn/review", 200); v["reason"] != "ssh" || v["baseline"] != "write_patch" {
		t.Fatal(v)
	}
}

func TestTurnEvidenceRechecksOnlyTheReviewedBatch(t *testing.T) {
	db, get, create := turnFixture(t)
	ctx := context.Background()
	create("turn", "", "bot_leader", "")
	settle := func(id, kind, result string, deps ...string) {
		t.Helper()
		row := &core.Task{ID: id, ParentID: "turn", ProjectID: "proj_botsteam", Title: id, Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend", Kind: kind, DependencyTaskIDs: deps}
		if err := db.CreateTask(ctx, row); err != nil {
			t.Fatal(err)
		}
		if err := db.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, result, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a", "b"} {
		settle(name, "", "done")
		settle("reject-"+name, core.TaskKindReview, "CHANGES_REQUESTED", name)
		settle("fix-"+name, "", "fixed", name, "reject-"+name)
	}
	settle("approve-b", core.TaskKindReview, "APPROVE", "fix-b")
	v := get("fix-a/evidence", 200)
	pending := map[string]bool{}
	for _, item := range v["review_gates"].([]any) {
		g := item.(map[string]any)
		pending[g["task_id"].(string)] = g["needs_reverify"].(bool)
	}
	if v["needs_reverify"] != true || len(pending) != 3 || !pending["reject-a"] || pending["reject-b"] {
		t.Fatal(v)
	}
	settle("approve-a", core.TaskKindReview, "APPROVE", "fix-a")
	if v = get("turn/evidence", 200); v["needs_reverify"] != false {
		t.Fatal(v)
	}
}

func TestTurnEvidenceSourcesAndRefresh(t *testing.T) {
	db, get, create := turnFixture(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	create("turn", "", "bot_leader", "")
	create("work", "turn", "bot_frontend", "")
	create("outside", "", "bot_frontend", "")
	empty := get("turn/evidence", 200)
	for _, key := range []string{"observed_commands", "browser_checks", "review_gates", "self_reported"} {
		if len(empty[key].([]any)) != 0 {
			t.Fatal(empty)
		}
	}
	must(db.CreateRun(ctx, &core.Run{ID: "run", TaskID: "work", EmployeeID: "bot_frontend", Status: core.RunRunning}))
	event := func(kind, raw string) { _, err := db.RecordEvent(ctx, "work", "run", kind, raw); must(err) }
	event("tool_execution_start", `{"toolName":"bash","toolCallId":"c","args":{"command":"go test ./..."}}`)
	event("tool_execution_end", `{"toolName":"bash","toolCallId":"c"}`)
	event("tool_execution_end", `{"toolName":"bash","toolCallId":"unknown","args":{"command":"echo private-value"}}`)
	event("tool_execution_end", `{"toolName":"powershell","toolCallId":"ok","exitCode":0}`)
	event("tool_execution_start", `{"toolName":"Browser","toolCallId":"b","args":{"action":"navigate","url":"https://user:password@example.org/page?private=1#secret"}}`)
	event("browser_action", `{"action":"navigate","status":"completed"}`)
	event("tool_execution_end", `{"toolName":"Browser","toolCallId":"b"}`)
	must(db.ReserveCommandJob(ctx, store.CommandJob{ID: "job", TaskID: "work", RunID: "run", ToolCallID: "c", Owner: store.CommandJobOwner{ProjectID: "proj_botsteam", EmployeeID: "bot_frontend", SessionKey: "session"}}))
	must(db.StartCommandJob(ctx, "job", time.Now().UTC()))
	_, err := db.DetachCommandJob(ctx, "job")
	must(err)
	must(db.SaveHandoff(ctx, engine.BuildHandoff("work", "bot_frontend", "", "", "", nil, "I ran tests", "", 1)))
	must(db.SaveHandoff(ctx, engine.BuildHandoff("outside", "bot_frontend", "", "", "", nil, "unrelated", "", 1)))
	gate := func(id, summary string) {
		create(id, "turn", "bot_backend_senior", core.TaskKindReview)
		must(db.FinalizeTask(ctx, id, "", core.TaskCompleted, core.RunSettled, summary, "", nil))
	}
	gate("gate", "CHANGES_REQUESTED\nMissing coverage")
	v := get("turn/evidence", 200)
	cmds := v["observed_commands"].([]any)
	first := cmds[0].(map[string]any)
	if len(cmds) != 3 || first["command"] != "go test ./..." || first["status"] != "running" || first["job_id"] != "job" || cmds[1].(map[string]any)["status"] != "unknown" || cmds[2].(map[string]any)["status"] != "completed" {
		t.Fatal(v)
	}
	checks := v["browser_checks"].([]any)
	if len(checks) != 1 || checks[0].(map[string]any)["url"] != "https://example.org/page" || checks[0].(map[string]any)["screenshot_retained"] != false || v["needs_reverify"] != true || v["review_gates"].([]any)[0].(map[string]any)["reason"] != "Missing coverage" || len(v["self_reported"].([]any)) != 1 {
		t.Fatal(v)
	}
	create("approved", "turn", "bot_reviewer", core.TaskKindReview)
	must(db.UpdateTaskStatus(ctx, "turn", core.TaskCompleted))
	code := 2
	_, err = db.FinishCommandJob(ctx, "job", "failed", "", &code, store.CommandJobTail{Output: "private-tail"}, true)
	must(err)
	v = get("work/evidence", 200)
	first = v["observed_commands"].([]any)[0].(map[string]any)
	if first["status"] != "failed" || first["exit_code"] != float64(2) || v["needs_reverify"] != true {
		t.Fatal(v)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "unrelated") {
		t.Fatal(string(raw))
	}
	must(db.FinalizeTask(ctx, "approved", "", core.TaskCompleted, core.RunSettled, "APPROVE\nLooks correct", "", nil))
	if v = get("turn/evidence", 200); v["needs_reverify"] != false {
		t.Fatal(v)
	}
}
