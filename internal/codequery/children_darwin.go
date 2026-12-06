package codequery

import "golang.org/x/sys/unix"

func childPIDs() map[int][]int {
	procs, _ := unix.SysctlKinfoProcSlice("kern.proc.all")
	children := make(map[int][]int)
	for _, p := range procs {
		parent := int(p.Eproc.Ppid)
		pid := int(p.Proc.P_pid)
		if parent > 0 && pid > 1 && parent != pid {
			children[parent] = append(children[parent], pid)
		}
	}
	return children
}
