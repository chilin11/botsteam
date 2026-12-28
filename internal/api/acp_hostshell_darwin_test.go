package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/permissions"
	"botsteam/internal/sshmcp"
)

func TestHostShellApprovalAndProcess(t *testing.T) {
	t.Setenv("BOTSTEAM_HOST_TEST", "should-not-inherit")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "work")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".git", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	pending := make(chan permissions.Request, 4)
	b := permissions.New(10*time.Second, func(r permissions.Request) {
		if r.Status == "pending" {
			pending <- r
		}
	})
	run := permissions.Run{Root: root, ProjectID: "p", TaskID: "t", RunID: "r", ToolCapabilities: []string{"shell"}}
	token, closeShell := b.Register(t.Context(), run)
	defer closeShell()
	run.AutoApprove = true
	_, closeBrowser := b.Register(t.Context(), run)
	defer closeBrowser()
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	shell := hostShell{broker: b, token: token, root: info, active: func(task, run string) bool { return task == "t" && run == "r" }}
	for _, cwd := range []string{"..", t.TempDir(), "escape", "alias", ".git", "missing"} {
		if _, _, _, err := shell.resolve(cwd); !errors.Is(err, errHostShellDir) {
			t.Fatalf("cwd %q: %v", cwd, err)
		}
	}
	type outcome struct {
		result sshmcp.HostShellResult
		err    error
	}
	call := func(ctx context.Context, command string, seconds int, approve bool, change func()) outcome {
		t.Helper()
		done := make(chan outcome, 1)
		go func() {
			result, err := shell.call(ctx, sshmcp.HostShellInput{CWD: "work", Command: command, TimeoutSeconds: seconds})
			done <- outcome{result, err}
		}()
		select {
		case req := <-pending:
			if req.Resource != command || !strings.Contains(req.Reason, dir) || req.Capability != "shell" || req.AllowedScopes[0] != "" || !req.RunAllowed {
				t.Fatalf("approval: %+v", req)
			}
			if change != nil {
				change()
			}
			if err := b.Resolve(req.ID, approve); err != nil {
				t.Fatal(err)
			}
		case got := <-done:
			t.Fatalf("missing approval: %v", got.err)
		case <-time.After(4 * time.Second):
			t.Fatal("approval not shown")
		}
		select {
		case got := <-done:
			return got
		case <-time.After(10 * time.Second):
			t.Fatal("command did not finish")
			return outcome{}
		}
	}
	cmd := `printf '%s:%s' "$PWD" "${BOTSTEAM_HOST_TEST-unset}"`
	if got := call(t.Context(), cmd, 5, false, nil); !errors.Is(got.err, permissions.ErrDenied) {
		t.Fatal(got)
	}
	if got := call(t.Context(), cmd, 5, true, nil); got.err != nil || !strings.HasSuffix(got.result.Output, dir+":unset") || got.result.ExitCode != 0 {
		t.Fatal(got)
	}
	if got := call(t.Context(), `/usr/bin/head -c 200000 /dev/zero; exit 7`, 5, true, nil); got.err != nil || !got.result.Truncated || len(got.result.Output) != hostShellOutputLimit || got.result.ExitCode != 7 {
		t.Fatalf("output: %v %d %d", got.err, len(got.result.Output), got.result.ExitCode)
	}
	if got := call(t.Context(), `(sleep 2; touch leaked) & wait`, 1, true, nil); got.err != nil || !got.result.TimedOut {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if got := call(ctx, `touch started; (sleep 2; touch leaked) & wait`, 6, true, nil); got.err != nil || got.result.ExitCode == 0 || got.result.TimedOut {
		t.Fatal(got)
	}
	time.Sleep(2200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "leaked")); !os.IsNotExist(err) {
		t.Fatal("child survived process cleanup")
	}
	if got := call(t.Context(), cmd, 5, true, func() {
		if err := os.Rename(dir, dir+"-old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), dir); err != nil {
			t.Fatal(err)
		}
	}); !errors.Is(got.err, errHostShellDir) {
		t.Fatal(got)
	}
}

func TestHostShellPermissionPolicy(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, mode string
		project    []string
		auto       bool
		prompts    int
	}{
		{name: "trusted", mode: "trusted"},
		{name: "ask", mode: "ask", prompts: 1},
		{name: "files", mode: "files", prompts: 1},
		{name: "project grant", mode: "ask", project: []string{"shell"}},
		{name: "project overrides trusted", mode: "trusted", project: []string{}, prompts: 1},
		{name: "automatic run", mode: "ask", auto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b *permissions.Broker
			prompts := 0
			var status string
			b = permissions.New(time.Second, func(req permissions.Request) {
				status = req.Status
				if status == "pending" {
					prompts++
					if err := b.ResolveScope(req.ID, true, "run"); err != nil {
						t.Fatal(err)
					}
				}
			})
			if err := b.SetDefaultMode(tc.mode); err != nil {
				t.Fatal(err)
			}
			if tc.project != nil {
				if err := b.SetPolicy(permissions.Policy{ProjectID: "p", Root: root, Capabilities: tc.project}); err != nil {
					t.Fatal(err)
				}
			}
			run := permissions.Run{Root: root, ProjectID: "p", TaskID: "t", RunID: "r", ToolCapabilities: []string{"shell"}, AutoApprove: tc.auto}
			token, cleanup := b.Register(t.Context(), run)
			defer cleanup()
			shell := hostShell{broker: b, token: token, root: info, active: func(string, string) bool { return true }}
			for _, command := range []string{"printf first", "printf second"} {
				got, err := shell.call(t.Context(), sshmcp.HostShellInput{Command: command, TimeoutSeconds: 5})
				if err != nil || got.ExitCode != 0 || !strings.HasSuffix(got.Output, strings.TrimPrefix(command, "printf ")) {
					t.Fatalf("%s: %+v, %v", command, got, err)
				}
			}
			want := "allowed_policy"
			if tc.prompts > 0 {
				want = "allowed_run"
			}
			if prompts != tc.prompts || status != want {
				t.Fatalf("prompts=%d final=%s, want %d and %s", prompts, status, tc.prompts, want)
			}
		})
	}
}
