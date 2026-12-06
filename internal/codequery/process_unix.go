//go:build unix

package codequery

import (
	"os/exec"
	"syscall"
)

func configureProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func ownProcess(cmd *exec.Cmd) (func(), error) {
	pid := cmd.Process.Pid
	return func() {
		// Serena starts LSPs in independent process groups. Capture them before
		// killing/reaping the parent, in addition to the usual process-group kill.
		_ = syscall.Kill(-pid, syscall.SIGSTOP)
		children := childPIDs()
		queue := []int{pid}
		for i := 0; i < len(queue); i++ {
			queue = append(queue, children[queue[i]]...)
			delete(children, queue[i])
		}
		for i := len(queue) - 1; i > 0; i-- {
			_ = syscall.Kill(queue[i], syscall.SIGKILL)
		}
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = cmd.Process.Kill()
	}, nil
}
