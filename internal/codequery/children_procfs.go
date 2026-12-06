//go:build unix && !darwin

package codequery

import (
	"os"
	"strconv"
	"strings"
)

// procfs is an enhancement for descendants that create an independent process
// group on Linux. Where /proc is unavailable, process-group cleanup still runs.
func childPIDs() map[int][]int {
	entries, _ := os.ReadDir("/proc")
	children := make(map[int][]int)
	for _, entry := range entries {
		pid, e := strconv.Atoi(entry.Name())
		if e != nil || pid <= 1 {
			continue
		}
		data, e := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if e != nil {
			continue
		}
		s := string(data)
		last := strings.LastIndexByte(s, ')')
		if last < 0 {
			continue
		}
		fields := strings.Fields(s[last+1:])
		if len(fields) < 2 {
			continue
		}
		parent, e := strconv.Atoi(fields[1])
		if e == nil && parent > 0 && parent != pid {
			children[parent] = append(children[parent], pid)
		}
	}
	return children
}
