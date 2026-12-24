package ghpr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeGH puts a stand-in gh first on PATH. body sees gh's arguments as "$*".
func fakeGH(t *testing.T, body string) (dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-in")
	}
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho \"$*\" >>'"+dir+"/calls'\nenv >'"+dir+"/env'\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

const view = `{"number":7,"title":"Fix login","url":"https://github.com/o/r/pull/7","state":"OPEN","isDraft":false,"reviewDecision":"","mergeable":"MERGEABLE","headRefName":"fix","headRefOid":"abc","baseRefName":"main"}`

func TestFindAndLogs(t *testing.T) {
	t.Setenv("BOTSTEAM_RUN_TOKEN", "private")
	t.Setenv("GH_REPO", "other/repo")
	t.Setenv("GH_TOKEN", "kept")
	dir := fakeGH(t, `case "$*" in
"pr view"*) echo '`+view+`';;
"pr checks"*) echo '[{"name":"lint","bucket":"pass","link":"https://x/1"},{"name":"build","workflow":"CI","bucket":"pending"},{"name":"unit","workflow":"CI","bucket":"fail","link":"https://github.com/o/r/actions/runs/5/job/91"},{"name":"other","bucket":"fail","link":"https://ci.example/9"},{"name":"e2e","bucket":"fail","link":"https://github.com/o/r/actions/runs/5/job/92"}]';;
*"--job 91 "*) i=0; while [ $i -lt 3000 ]; do echo "unit	Run tests	2026-12-22T01:02:03.1234567Z line $i"; i=$((i+1)); done
 printf 'unit\tRun tests\t2026-12-22T01:02:04.1Z \033[31m--- FAIL: TestLogin\033[0m\nunit\tRun tests\t2026-12-22T01:02:05.1Z ##[error]Process completed with exit code 1.\n';;
*) echo 'job 92 is still in progress; logs will be available when it is complete' >&2; exit 1;;
esac`)
	pr, err := Find(t.Context(), dir, "https://github.com/o/r/pull/7")
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, c := range pr.Checks {
		order = append(order, c.Name)
	}
	if pr.Number != 7 || strings.Join(order, " ") != "unit other e2e build lint" {
		t.Fatalf("pr=%+v order=%v", pr, order)
	}
	Logs(t.Context(), dir, pr)
	log := pr.Checks[0].Log
	if !strings.HasSuffix(log, "line 2999\n--- FAIL: TestLogin\n##[error]Process completed with exit code 1.") || len(log) > logBytes || strings.Count(log, "\n") >= logLines || strings.Contains(log, "2026-") {
		t.Fatalf("log (%d bytes): %q", len(log), log)
	}
	if pr.Checks[1].Log != "" || pr.Checks[2].Log != "" {
		t.Fatalf("unreadable logs must stay empty: %+v", pr.Checks)
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if !strings.Contains(string(calls), "-- https://github.com/o/r/pull/7") || !strings.Contains(string(calls), "run view --log-failed --job 91 -R github.com/o/r") || strings.Count(string(calls), "\n") != 4 {
		t.Fatalf("calls:\n%s", calls)
	}
	env, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil {
		t.Fatal(err)
	}
	vars := make(map[string]string)
	for line := range strings.SplitSeq(string(env), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			vars[key] = value
		}
	}
	for _, key := range []string{"BOTSTEAM_RUN_TOKEN", "GH_REPO"} {
		if _, ok := vars[key]; ok {
			t.Errorf("gh inherited %s", key)
		}
	}
	if vars["GH_TOKEN"] != "kept" || vars["GH_PROMPT_DISABLED"] != "1" {
		t.Fatal("gh did not receive the expected token and prompt settings")
	}
}

func TestFindErrors(t *testing.T) {
	for _, c := range []struct {
		body string
		want error
	}{
		{`echo 'no pull requests found for branch "x"' >&2; exit 1`, ErrNone},
		{`echo 'could not determine current branch: failed to run git: not on any branch' >&2; exit 1`, ErrNone},
		{`echo 'To get started with GitHub CLI, please run:  gh auth login' >&2; exit 4`, ErrNoLogin},
		{`echo 'HTTP 401: Bad credentials (https://api.github.com/graphql)' >&2; exit 1`, ErrNoLogin},
		{`echo 'no git remotes found' >&2; exit 1`, ErrNoRemote},
		{`echo 'none of the git remotes configured for this repository point to a known GitHub host. To tell gh about a new GitHub host, please use gh auth login' >&2; exit 1`, ErrNoRemote},
		{`echo 'error connecting to api.github.com' >&2; exit 1`, ErrFailed},
		{`echo 'not json'`, ErrFailed},
		{`echo '{"url":"javascript:alert(1)"}'`, ErrFailed},
	} {
		dir := fakeGH(t, c.body)
		if pr, err := Find(t.Context(), dir, ""); !errors.Is(err, c.want) || pr != nil {
			t.Errorf("%s: %v", c.body, err)
		}
	}
	// A pull request without any check is not an error.
	dir := fakeGH(t, `case "$*" in "pr view"*) echo '`+view+`';; *) echo "no checks reported on the 'fix' branch" >&2; exit 1;; esac`)
	if pr, err := Find(t.Context(), dir, ""); err != nil || pr.Checks == nil || len(pr.Checks) != 0 {
		t.Errorf("no checks: %+v %v", pr, err)
	}
	dir = fakeGH(t, `sleep 30`)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Find(ctx, dir, ""); !errors.Is(err, ErrFailed) || time.Since(start) > 5*time.Second {
		t.Errorf("hung gh: %v after %v", err, time.Since(start))
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := Find(t.Context(), dir, ""); !errors.Is(err, ErrNoCLI) {
		t.Errorf("missing gh: %v", err)
	}
}

func TestParseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/o/r.js/pull/12":   "github.com/o/r.js",
		"https://git.corp.example/o/r/pull/1": "git.corp.example/o/r",
		"http://github.com/o/r/pull/1":        "",
		"https://u:p@github.com/o/r/pull/1":   "",
		"https://github.com/o/r/pull/1?x=1":   "",
		"https://github.com/o/r/pull/0":       "",
		"https://github.com/o/r/issues/1":     "",
		"--repo":                              "",
	} {
		if repo, ok := ParseURL(raw); repo != want || ok != (want != "") {
			t.Errorf("%s: %q %v", raw, repo, ok)
		}
	}
}
