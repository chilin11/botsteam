package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestPullRequestOfAChat(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-in for gh")
	}
	srv, db, newReq := setupTestServer(t)
	defer db.Close()
	ctx := t.Context()
	root, bin := evalSymlinks(t, t.TempDir()), t.TempDir()
	p, _ := db.GetProject(ctx, "proj_botsteam")
	p.RootPath = root
	if err := db.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	// Only pull request 7 exists; the checked-out branch has none.
	script := `#!/bin/sh
echo "$*" >>'` + bin + `/calls'
case "$*" in
"pr view"*pull/7) echo '{"number":7,"title":"Fix","url":"https://github.com/o/r/pull/7","state":"OPEN","headRefName":"fix"}';;
"pr checks"*pull/7) echo '[{"name":"unit","bucket":"fail","link":"https://github.com/o/r/actions/runs/5/job/91"}]';;
"run view"*) printf 'unit\tTest\t2026-12-22T01:02:03Z password=hunter2hunter2\nunit\tTest\t2026-12-22T01:02:03Z expected 1, got 2\n';;
*) echo 'no pull requests found' >&2; exit 1;;
esac`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	conv, err := db.CreateConversation(ctx, p.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	type reply struct {
		Found  bool   `json:"found"`
		Reason string `json:"reason"`
		PR     struct {
			Number int `json:"number"`
			Checks []struct{ Name, Bucket, Log string }
		} `json:"pull_request"`
	}
	get := func(query string) (int, reply) {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, newReq("GET", "/api/pull-request?project_id="+p.ID+query, nil))
		var out reply
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	chat := "&conversation_id=" + conv.ID
	if code, out := get(chat); code != 200 || out.Found || out.Reason != "not_git_repository" {
		t.Fatal(code, out)
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	if code, out := get(chat); code != 200 || out.Found || out.Reason != "no_pull_request" {
		t.Fatal(code, out)
	}
	if code, out := get(""); code != 200 || out.Reason != "no_pull_request" {
		t.Fatal("a chat not started yet:", code, out)
	}
	if code, _ := get(chat + "&employee_id=bot_frontend"); code != 400 {
		t.Fatal("two chats at once:", code)
	}
	task := &core.Task{ID: "pr-task", ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "x"}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	record := func(id, command, result string, failed bool) {
		t.Helper()
		for kind, payload := range map[string]map[string]any{
			"tool_execution_start": {"toolCallId": id, "toolName": "bash", "args": map[string]any{"command": command}},
		} {
			raw, _ := json.Marshal(payload)
			if _, err := db.RecordEvent(ctx, task.ID, "", kind, string(raw)); err != nil {
				t.Fatal(err)
			}
		}
		raw, _ := json.Marshal(map[string]any{"toolCallId": id, "toolName": "bash", "isError": failed, "result": result})
		if _, err := db.RecordEvent(ctx, task.ID, "", "tool_execution_end", string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	record("a", "gh pr create --fill", "Creating pull request\nhttps://github.com/o/r/pull/7\n", false)
	record("b", "gh pr create --fill", "already exists: https://github.com/o/r/pull/8", true)
	record("c", "gh pr view 9", "https://github.com/o/r/pull/9", false) // only read about
	code, out := get(chat)
	if code != 200 || !out.Found || out.PR.Number != 7 || len(out.PR.Checks) != 1 || out.PR.Checks[0].Log != "" {
		t.Fatal(code, out)
	}
	if _, out = get(chat + "&logs=1"); len(out.PR.Checks) != 1 || !strings.Contains(out.PR.Checks[0].Log, "expected 1, got 2") || strings.Contains(out.PR.Checks[0].Log, "hunter2") {
		t.Fatalf("logs: %+v", out)
	}
	// Another chat of the same folder does not inherit this one's pull request.
	other, _ := db.CreateConversation(ctx, p.ID, "")
	if _, out = get("&conversation_id=" + other.ID); out.Found {
		t.Fatalf("other chat: %+v", out)
	}
	if _, out = get("&employee_id=bot_frontend"); out.Found {
		t.Fatalf("direct chat: %+v", out)
	}
	remote := *p
	remote.ID, remote.RootPath, remote.Workspace = "proj_ssh_pr", "", &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "a", CanonicalRoot: "/srv/x", RootIdentity: "1:2", OS: "linux", Arch: "amd64", PathFlavor: "posix"}
	if err := db.UpsertProject(ctx, &remote); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, newReq("GET", "/api/pull-request?project_id=proj_ssh_pr", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"remote_project"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	calls, _ := os.ReadFile(filepath.Join(bin, "calls"))
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if !strings.HasPrefix(line, "pr view ") && !strings.HasPrefix(line, "pr checks ") && !strings.HasPrefix(line, "run view ") {
			t.Fatal("not a read:", line)
		}
	}
}
