//go:build linux || darwin

package remotessh

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// probeLoginEnv runs the user's own shell once, as an SSH login would
// (interactive+login so ~/.profile and ~/.bashrc, e.g. nvm, apply). Bounded
// time/output; the whole process group is killed on timeout.
func probeLoginEnv() map[string]string {
	shell := os.Getenv("SHELL")
	if !filepath.IsAbs(shell) {
		shell = "/bin/sh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.Command(shell, "-ilc", loginEnvScript())
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		cmd.Dir = home
	}
	cmd.Env = append(os.Environ(), "BOTSTEAM_SHELL_PATH_PROBE=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out limitBuffer
	cmd.Stdout = &out
	if cmd.Start() != nil {
		return map[string]string{}
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		case <-done:
		}
	}()
	_ = cmd.Wait()
	close(done)
	if out.overflow {
		return map[string]string{}
	}
	return parseLoginEnv(string(out.b))
}
