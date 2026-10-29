//go:build darwin

package process

import (
	"fmt"
	"golang.org/x/sys/unix"
)

func (n *nativeSupervisor) exited() (bool, error) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", n.pid)
	if err != nil {
		return false, err
	}
	if p == nil {
		return false, ErrCleanupUnknown
	}
	return p.Proc.P_stat == 5, nil // SZOMB, observed without reaping/pid reuse
}
func (n *nativeSupervisor) empty() (bool, error) {
	ps, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", n.pid)
	if err != nil {
		return false, err
	}
	for _, p := range ps {
		if p.Proc.P_stat != 5 {
			return false, nil
		}
	}
	return true, nil
}
func processIdentity(pid int) (string, string) {
	boot, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return "", ""
	}
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || p == nil {
		return "", ""
	}
	return fmt.Sprintf("%d:%d", boot.Sec, boot.Usec), fmt.Sprintf("%d:%d:%d", pid, p.Proc.P_starttime.Sec, p.Proc.P_starttime.Usec)
}
