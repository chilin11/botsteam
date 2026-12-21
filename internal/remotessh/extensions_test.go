//go:build linux || darwin

package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/runlog"
)

func enableSSHFeatures(r *ToolRun) {
	r.conn.peer.capabilities = negotiate([]string{runFile, readLines, shellWait, shellLog})
}
func TestSSHHelloOptionalCapabilities(t *testing.T) {
	var old struct {
		Protocol int `json:"protocol"`
	}
	b, _ := json.Marshal(hello{Protocol: ProtocolMajor, Capabilities: []string{readLines}})
	if json.Unmarshal(b, &old) != nil || old.Protocol != 2 {
		t.Fatal("old client failed")
	}
	var observed hello
	if json.Unmarshal([]byte(`{"protocol":2}`), &observed) != nil || negotiate(observed.Capabilities) != (capabilities{}) {
		t.Fatal("old helper gained capabilities")
	}
}
func TestReadLinesNewAndLegacy(t *testing.T) {
	for _, modern := range []bool{false, true} {
		r, _, root := toolRunFixture(t)
		if modern {
			enableSSHFeatures(r)
		}
		w, err := r.Workspace(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var prev string
		for _, text := range []string{"", "你好\r\n😀\n", "你好\r\n😀\nchanged", "\n\n\n"} {
			if err = os.WriteFile(filepath.Join(root, "text"), []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(text, "\n")
			for _, off := range []int{1, 2, 3, 10, 1<<31 - 1} {
				page, err := ReadLines(t.Context(), w, "text", off, 2)
				if err != nil {
					t.Fatal(err)
				}
				part := lines[min(off-1, len(lines)):min(off+1, len(lines))]
				if page.TotalLines != len(lines) || page.Version != digest([]byte(text)) || page.Version == prev || page.Content != strings.Join(part, "\n") || page.ReturnedLines != len(part) || page.EndLine != off-1+len(part) || page.Truncated != (off+1 < len(lines)) {
					t.Fatalf("bad page %+v", page)
				}
			}
			prev = digest([]byte(text))
		}
		for _, args := range [][2]int{{0, 1}, {1, 0}, {-1, 2}, {1, 2001}} {
			if _, err = ReadLines(t.Context(), w, "text", args[0], args[1]); err == nil {
				t.Fatal("accepted invalid range")
			}
		}
		if err = os.Rename(root, root+".old"); err != nil {
			t.Fatal(err)
		}
		if err = os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		if !modern {
			_, err = r.Workspace(t.Context())
		} else {
			_, err = ReadLines(t.Context(), w, "text", 1, 1)
		}
		if !errors.Is(err, ErrEscape) {
			t.Fatalf("replacement accepted: %v", err)
		}
	}
}
func TestReadLinesNoFallbackAndCredentialChange(t *testing.T) {
	r, _, root := toolRunFixtureRejecting(t, readLines)
	enableSSHFeatures(r)
	w, err := r.Workspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, ".pypirc")
	if err = os.WriteFile(file, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = w.(CredentialPathChecker).CheckCredentialPath(t.Context(), ".pypirc", false); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadLines(t.Context(), w, ".pypirc", 1, 10); err == nil {
		t.Fatal("silent fallback")
	}
	if err = os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = w.Read(t.Context(), ".pypirc"); !errors.Is(err, ErrConflict) {
		t.Fatalf("credential changed: %v", err)
	}
}
func TestShellWaitCancelAndSudo(t *testing.T) {
	r, h, root := toolRunFixture(t)
	enableSSHFeatures(r)
	fakeSudo(t, h, "password")
	if err := cancelStartedShell(t, r, root, "long"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	calls := 0
	out, err := r.Sudo(t.Context(), "elevated", "echo done", 10, func(ctx context.Context, rejected bool) (string, error) {
		calls++
		if !rejected {
			return "wrong-password", nil
		}
		return "fixture-password", nil
	})
	if err != nil || !out.Authenticated || out.Cleanup != "confirmed" || calls != 2 || strings.Contains(out.Summary.Output, "fixture-password") {
		t.Fatalf("sudo failed: %v, prompts %d", err, calls)
	}
}
func TestShellLogMiddleErrorAndRevoke(t *testing.T) {
	r, h, root := toolRunFixture(t)
	enableSSHFeatures(r)
	log := strings.Repeat(strings.Repeat("a", 99)+"\n", 3000) + "AssertionError: middle failure\npassword=unpublished\n" + strings.Repeat(strings.Repeat("z", 99)+"\n", 2100)
	if err := os.WriteFile(filepath.Join(root, "build"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := r.Shell(t.Context(), "build", "cat build; exit 9", 20)
	if err != nil || out.ExitCode != 9 || !out.Summary.Complete || !out.Summary.Redacted || !strings.Contains(out.Summary.Output, "middle failure") || strings.Contains(out.Summary.Output, "unpublished") || !out.Truncated {
		t.Fatalf("invalid report: %v, lines %d", err, out.Summary.TotalLines)
	}
	ref := out.Summary.LogRef
	page, err := r.ShellLog(t.Context(), "read", ref, runlog.Query{Offset: 3001, Limit: 2})
	if err != nil || len(page.Lines) != 2 || !strings.Contains(page.Lines[0].Text, "middle failure") || strings.Contains(page.Lines[1].Text, "unpublished") {
		t.Fatalf("read failed: %v", err)
	}
	page, err = r.ShellLog(t.Context(), "grep", ref, runlog.Query{Pattern: "AssertionError"})
	if err != nil || len(page.Lines) != 1 || page.Lines[0].Line != 3001 {
		t.Fatal("grep failed", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err = r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = r.ShellLog(ctx, "read", ref, runlog.Query{}); err == nil {
		t.Fatal("retained after stop")
	}
	if files, _ := filepath.Glob(filepath.Join(h.path, "run-log-*")); len(files) > 0 {
		t.Fatal("log retained")
	}
}

func TestSSHShellWaitLostStartAckNoReplay(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	r, _, root := toolRunFixtureHook(t, "", func(kind string) {
		if kind == "shell_start" {
			close(started)
			<-release
		}
	})
	defer close(release)
	enableSSHFeatures(r)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := r.Shell(ctx, "lost", "echo once >> marker", 10); done <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("command never started")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if b, _ := os.ReadFile(filepath.Join(root, "marker")); string(b) == "once\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no single execution")
		}
		time.Sleep(time.Millisecond * 10)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !r.confirmed() {
		t.Fatal("unknown start did not stop whole session")
	}
	if _, err := r.Shell(t.Context(), "another", "echo twice >> marker", 10); !errors.Is(err, ErrToolSessionClosed) {
		t.Fatal("session reused after lost ack")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "marker")); string(b) != "once\n" {
		t.Fatal("replayed")
	}
}

func TestShellWaitWorkerReserve(t *testing.T) {
	r, h, _ := toolRunFixture(t)
	enableSSHFeatures(r)
	if err := r.Begin(t.Context()); err != nil {
		t.Fatal(err)
	}
	req := ShellRequest{Nonce: r.request.RunNonce, CallID: "long", Command: "sleep 30", Timeout: 30}
	if err := r.conn.peer.call(t.Context(), r.request.RunHandle, "shell_start", req, nil); err != nil {
		t.Fatal(err)
	}
	if cap(h.waits) > cap(h.peer.workers)/2 {
		t.Fatal("workers not reserved")
	}
	for range cap(h.waits) {
		h.waits <- struct{}{}
	}
	var status ShellResult
	if err := r.conn.peer.call(t.Context(), r.request.RunHandle, shellWait, req, &status); err != nil || !status.Busy {
		t.Fatalf("wait saturation: %v", err)
	}
	if !r.cancelShell(req.CallID) {
		t.Fatal("cancel starved")
	}
	for range cap(h.waits) {
		<-h.waits
	}
	req.WaitMS = 2001
	if err := r.conn.peer.call(t.Context(), r.request.RunHandle, shellWait, req, &status); err == nil {
		t.Fatal("wait exceeded hard cap")
	}
}
