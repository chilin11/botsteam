//go:build darwin || linux

package piruntime

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

const ptySupported = true

// startInPTY starts cmd as the leader of a new session whose controlling
// terminal is a fresh pseudo-terminal, so a CLI that requires an interactive
// terminal (`pi auth login`) runs headless. The caller owns the returned
// master and must Wait for cmd. The parent's copy of the slave is closed, so
// reads from master end once the child and its descendants release it.
func startInPTY(cmd *exec.Cmd) (*os.File, error) {
	master, slave, err := openPTY()
	if err != nil {
		return nil, err
	}
	// Wide enough that Pi's long sign-in URLs never wrap on the terminal side.
	_ = unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 50, Col: 4000})
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	err = cmd.Start()
	_ = slave.Close()
	if err != nil {
		_ = master.Close()
		return nil, err
	}
	return master, nil
}
