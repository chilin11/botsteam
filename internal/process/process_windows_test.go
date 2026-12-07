//go:build windows

package process

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsJobHelper(t *testing.T) {
	args := os.Args
	if len(args) < 4 || args[len(args)-3] != "job-helper" {
		return
	}
	mode, marker := args[len(args)-2], args[len(args)-1]
	if mode == "leaf" {
		for {
			time.Sleep(time.Hour)
		}
	}
	child := exec.Command(args[0], "-test.run=^TestWindowsJobHelper$", "--", "job-helper", "leaf", marker)
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
	if os.WriteFile(marker, []byte(strconv.Itoa(child.Process.Pid)), 0600) != nil {
		os.Exit(3)
	}
	for {
		if mode == "leader-exit" {
			if _, err := os.Stat(marker + ".release"); err == nil {
				os.Exit(0)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func windowsJobCommand(t *testing.T, mode string) (*exec.Cmd, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "child.pid")
	return exec.Command(self, "-test.run=^TestWindowsJobHelper$", "--", "job-helper", mode, marker), marker
}

func windowsChildHandle(t *testing.T, marker string) windows.Handle {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(marker)
		if err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err == nil {
				handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = windows.CloseHandle(handle) })
				return handle
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("owned helper did not start its child")
	return 0
}

func assertWindowsChildExited(t *testing.T, handle windows.Handle) {
	t.Helper()
	state, err := windows.WaitForSingleObject(handle, 5000)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatal(fmt.Sprintf("Job child survived cleanup: state=%v error=%v", state, err))
	}
}

func TestWindowsJobDrainsProcessTree(t *testing.T) {
	for _, mode := range []string{"stop", "leader-exit"} {
		t.Run(mode, func(t *testing.T) {
			cmd, marker := windowsJobCommand(t, mode)
			supervisor, err := Start(cmd)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = supervisor.Stop(ctx)
			})
			handle := windowsChildHandle(t, marker)
			if mode == "leader-exit" {
				if err := os.WriteFile(marker+".release", nil, 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := supervisor.Stop(ctx); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-supervisor.Done():
			case <-time.After(10 * time.Second):
				t.Fatal("Job supervisor did not finish")
			}
			if err := supervisor.CleanupError(); err != nil {
				t.Fatal(err)
			}
			assertWindowsChildExited(t, handle)
		})
	}
}

func TestWindowsJobKillOnClose(t *testing.T) {
	cmd, marker := windowsJobCommand(t, "close")
	native := nativeSupervisor{}
	var startedAt time.Time
	if err := native.start(cmd, &startedAt); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(native.close)
	if startedAt.IsZero() {
		t.Fatal("Job launch timestamp was not recorded")
	}
	handle := windowsChildHandle(t, marker)
	native.close() // simulates losing the owner's Job handle, not a PID kill
	_ = cmd.Wait()
	assertWindowsChildExited(t, handle)
}
