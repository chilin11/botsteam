//go:build darwin || linux

package codequerydeps

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCancellationTerminatesInstallerChild(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := t.TempDir()
	// Fixed test program only: the recorded PID is the worker, not its parent.
	cmd := exec.Command("/bin/sh", "-c", "sleep 30 & echo $! > child; wait")
	cmd.Dir = d
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + d}
	done := make(chan error, 1)
	go func() { done <- runTree(ctx, cmd) }()
	deadline := time.Now().Add(3 * time.Second)
	pid := 0
	for pid == 0 && time.Now().Before(deadline) {
		b, _ := os.ReadFile(filepath.Join(d, "child"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		time.Sleep(10 * time.Millisecond)
	}
	if pid <= 0 {
		t.Fatal("worker did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("installer did not stop")
	}
	// A reparented zombie can persist briefly until the host's init reaps it.
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		if runtimeZombie(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("installer worker survived cancellation")
}
func runtimeZombie(pid int) bool {
	data, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	_, post, _ := strings.Cut(string(data), ") ")
	return strings.HasPrefix(post, "Z ")
}
