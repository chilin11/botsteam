//go:build linux

package process

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func proc(pid int) (state string, group int, start string, err error) {
	b, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if errors.Is(e, syscall.ESRCH) { // exited between open and read
		e = os.ErrNotExist
	}
	if e != nil {
		err = e
		return
	}
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 {
		err = ErrCleanupUnknown
		return
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 20 {
		err = ErrCleanupUnknown
		return
	}
	group, err = strconv.Atoi(f[2])
	state = f[0]
	start = f[19]
	return
}
func (n *nativeSupervisor) exited() (bool, error) {
	s, _, _, err := proc(n.pid)
	if os.IsNotExist(err) {
		return false, ErrCleanupUnknown
	}
	return s == "Z" || s == "X", err
}
func (n *nativeSupervisor) empty() (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil {
			continue
		}
		state, group, _, e := proc(pid)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return false, e
		}
		if group == n.pid && state != "Z" && state != "X" {
			return false, nil
		}
	}
	return true, nil
}
func processIdentity(pid int) (string, string) {
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	_, _, start, _ := proc(pid)
	return strings.TrimSpace(string(boot)), fmt.Sprintf("%d:%s", pid, start)
}
