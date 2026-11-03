//go:build linux || darwin

package process

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// GroupID is the process group the supervisor owns (its leader's PID).
func (s *Supervisor) GroupID() int { return s.native.pid }

// SampleGroups reads all listed process groups with a single ps call. It is
// observation only: no signal is sent and nothing is reaped.
func SampleGroups(ctx context.Context, groups []int) (map[int]GroupUsage, error) {
	if len(groups) == 0 {
		return map[int]GroupUsage{}, nil
	}
	want := make(map[int]bool, len(groups))
	for _, g := range groups {
		if g > 0 {
			want[g] = true
		}
	}
	ps := "/bin/ps"
	if _, err := exec.LookPath(ps); err != nil {
		ps = "ps"
	}
	cmd := exec.Command(ps, "-A", "-o", "pgid=,rss=,time=")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-done
		return nil, ctx.Err()
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		return nil, context.DeadlineExceeded
	}
	return parsePS(out.Bytes(), want), nil
}

func parsePS(raw []byte, want map[int]bool) map[int]GroupUsage {
	usage := map[int]GroupUsage{}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 {
			continue
		}
		pgid, err := strconv.Atoi(fields[0])
		if err != nil || !want[pgid] {
			continue
		}
		rss, err1 := strconv.ParseInt(fields[1], 10, 64)
		cpu, ok := parseCPUTime(fields[2])
		if err1 != nil || !ok {
			continue
		}
		u := usage[pgid]
		u.RSSBytes += rss * 1024
		u.CPUSeconds += cpu
		u.Processes++
		usage[pgid] = u
	}
	return usage
}

// parseCPUTime accepts macOS "M:SS.ss" and Linux "[DD-]HH:MM:SS".
func parseCPUTime(s string) (float64, bool) {
	days := 0.0
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, false
		}
		days, s = float64(n), rest
	}
	total := 0.0
	for _, part := range strings.Split(s, ":") {
		v, err := strconv.ParseFloat(part, 64)
		if err != nil || v < 0 {
			return 0, false
		}
		total = total*60 + v
	}
	return days*86400 + total, true
}
