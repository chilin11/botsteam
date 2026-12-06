//go:build linux || darwin

package remotessh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeSudo(t *testing.T, h *helperServer, mode string) {
	t.Helper()
	script := `#!/bin/bash
set -eu
prompt="$4"
shift 8
`
	switch mode {
	case "password":
		script += `printf '%s' "$prompt" >&2
IFS= read -r secret
if [ "$secret" != 'fixture-password' ]; then
 printf 'Sorry, try again.\n%s' "$prompt" >&2
 IFS= read -r secret
fi
[ "$secret" = 'fixture-password' ] || exit 1
unset secret
exec "$@"
`
	case "nopass":
		script += `exec "$@"` + "\n"
	case "requiretty":
		script += `echo 'sudo: sorry, you must have a tty to run sudo' >&2; exit 1` + "\n"
	}
	p := filepath.Join(h.private, "fake-sudo")
	if err := os.WriteFile(p, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	h.sudoPath = p
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nexec '" + strings.ReplaceAll(testBinary, "'", "'\\''") + "' -test.run=^TestSudoExecProcess$ -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(h.path, "botsteam-remote"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
}
func TestManagedSudoPasswordRetryAndCommandExitNotAuthenticationFailure(t *testing.T) {
	r, h, root := toolRunFixture(t)
	fakeSudo(t, h, "password")
	calls := 0
	out, err := r.Sudo(context.Background(), "sudo-build", `printf built > artifact; if IFS= read -r value; then printf 'stdin leaked'; fi; echo output; exit 7`, 10, func(ctx context.Context, rejected bool) (string, error) {
		calls++
		if calls == 1 {
			if rejected {
				t.Fatal("first marked rejected")
			}
			return "wrong-password", nil
		}
		if !rejected {
			t.Fatal("retry not marked rejected")
		}
		return "fixture-password", nil
	})
	if err != nil || !out.Authenticated || out.ExitCode != 7 || out.Cleanup != "confirmed" || calls != 2 {
		t.Fatalf("out=%+v calls=%d err=%v", out, calls, err)
	}
	if strings.Contains(out.Output, "fixture-password") || strings.Contains(out.Output, "wrong-password") || strings.Contains(out.Output, "BOTSTEAM_") || strings.Contains(out.Output, "stdin leaked") {
		t.Fatalf("unsafe output %q", out.Output)
	}
	if b, e := os.ReadFile(filepath.Join(root, "artifact")); e != nil || string(b) != "built" {
		t.Fatal(string(b), e)
	}
	if _, e := r.Sudo(context.Background(), "sudo-build", "echo replay >> artifact", 10, nil); e == nil {
		t.Fatal("command replayed")
	}
}
func TestManagedSudoNeverRequestsSecretsForNOPASSWDOrRequireTTY(t *testing.T) {
	for _, mode := range []string{"nopass", "requiretty"} {
		t.Run(mode, func(t *testing.T) {
			r, h, _ := toolRunFixture(t)
			fakeSudo(t, h, mode)
			out, err := r.Sudo(context.Background(), "call", "echo done", 10, func(context.Context, bool) (string, error) {
				t.Error("credential requested without sudo prompt")
				return "fixture-password", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "nopass" && (!out.Authenticated || out.ExitCode != 0) {
				t.Fatalf("%+v", out)
			}
			if mode == "requiretty" && (out.Authenticated || out.ExitCode == 0) {
				t.Fatalf("%+v", out)
			}
		})
	}
}
func TestManagedSudoCancelWhileWaitingForPasswordStopsWithoutMutation(t *testing.T) {
	r, h, root := toolRunFixture(t)
	fakeSudo(t, h, "password")
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := r.Sudo(ctx, "waiting", "echo bad > leaked", 10, func(ctx context.Context, _ bool) (string, error) { close(entered); <-ctx.Done(); return "", ctx.Err() })
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no input wait")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not settle")
	}
	if _, e := os.Stat(filepath.Join(root, "leaked")); !os.IsNotExist(e) {
		t.Fatal("cancelled command ran")
	}
	receipt, err := r.Stop(context.Background())
	if err != nil || receipt.Cleanup != "confirmed" {
		t.Fatal(receipt, err)
	}
}

func TestSudoExecProcess(t *testing.T) {
	for i, v := range os.Args {
		if v == "--" && i+1 < len(os.Args) && os.Args[i+1] == "sudo-exec" {
			os.Exit(RunSudoExec(os.Args[i+2:], os.Stdin, os.Stdout, os.Stderr))
		}
	}
}

func TestManagedSudoRunningCommandCancellationHasElevatedCleanupProof(t *testing.T) {
	r, h, root := toolRunFixture(t)
	fakeSudo(t, h, "nopass")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := r.Sudo(ctx, "running", "echo started > started; sleep 30; echo leaked > leaked", 10, nil)
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, e := os.Stat(filepath.Join(root, "started")); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("command not started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(7 * time.Second):
		t.Fatal("root group cleanup did not settle")
	}
	proof, err := r.Stop(context.Background())
	if err != nil || proof.Cleanup != "confirmed" {
		t.Fatal(proof, err)
	}
	if _, e := os.Stat(filepath.Join(root, "leaked")); !os.IsNotExist(e) {
		t.Fatal("cancelled command kept running")
	}
}

func TestManagedSudoMissingElevatedReceiptStaysUnknown(t *testing.T) {
	r, h, root := toolRunFixture(t)
	fakeSudo(t, h, "nopass")
	script := `#!/bin/bash
printf '__BOTSTEAM_EXEC_%s__' "$2" >&2
IFS= read -r start
/bin/bash -c "$3"
`
	if err := os.WriteFile(filepath.Join(h.path, "botsteam-remote"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := r.Sudo(context.Background(), "lost-proof", "echo once >> artifact", 10, nil)
	if !errors.Is(err, ErrCleanupUnknown) || out.Cleanup != "unknown" {
		t.Fatalf("%+v %v", out, err)
	}
	if b, e := os.ReadFile(filepath.Join(root, "artifact")); e != nil || string(b) != "once\n" {
		t.Fatal(string(b), e)
	}
	if _, err := r.Sudo(context.Background(), "new-call", "echo replay >> artifact", 10, nil); err == nil {
		t.Fatal("unknown run admitted a command")
	}
}

func TestManagedSudoLongOutputFiltersPromptsAndCredentialsAtBothEnds(t *testing.T) {
	r, h, root := toolRunFixture(t)
	fakeSudo(t, h, "password")
	const secret = "fixture-password"
	s := secret + strings.Repeat("x", 3*shellOutputLimit) + secret
	if err := os.WriteFile(filepath.Join(root, "fixture"), []byte(s), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	out, err := r.Sudo(t.Context(), "long-output", "cat fixture >&2; exit 7", 10, func(context.Context, bool) (string, error) { calls++; return secret, nil })
	if err != nil || calls != 1 || out.PasswordPrompt != 1 || !out.Authenticated || out.ExitCode != 7 || out.Cleanup != "confirmed" || !out.Truncated || out.OmittedBytes == 0 {
		t.Fatalf("sudo state: %v calls=%d exit=%d cleanup=%s omitted=%d", err, calls, out.ExitCode, out.Cleanup, out.OmittedBytes)
	}
	if strings.Contains(out.Output, secret) || strings.Contains(out.Output, "BOTSTEAM_") || !strings.HasPrefix(out.Output, "[redacted]") || !strings.HasSuffix(out.Output, "[redacted]") || len(out.Output) > shellOutputLimit {
		t.Fatal("long sudo output lost privacy or command boundaries")
	}
}
