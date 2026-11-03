package engine

import (
	"context"
	"sync"
	"time"

	"botsteam/internal/process"
)

// RunResource is a live reading of one Run's local Pi process group (Pi plus
// the Shell/MCP children it started). Remote SSH commands are not included.
type RunResource struct {
	TaskID     string   `json:"task_id"`
	RunID      string   `json:"run_id"`
	ProjectID  string   `json:"project_id"`
	EmployeeID string   `json:"employee_id"` // filled by the API from the task
	RSSBytes   int64    `json:"rss_bytes"`
	CPUPercent *float64 `json:"cpu_percent"` // nil until a second reading exists
	Processes  int      `json:"processes"`
}

type cpuReading struct {
	seconds float64
	at      time.Time
}

// Previous cumulative CPU readings keyed by process identity (PID reuse safe).
var cpuReadings = struct {
	sync.Mutex
	byGroup map[string]cpuReading
}{byGroup: map[string]cpuReading{}}

// RunResources samples every active local Run with one ps call. It does not
// touch Run state and returns nothing (no subprocess) when no Run is active.
func (e *Engine) RunResources(ctx context.Context) ([]RunResource, error) {
	type target struct {
		RunResource
		pgid int
		key  string
	}
	var targets []target
	e.mu.Lock()
	for taskID, client := range e.activeRuns {
		pgid, creation := client.ProcessGroup()
		if pgid <= 0 || creation == "" {
			continue
		}
		t := target{RunResource: RunResource{TaskID: taskID}, pgid: pgid, key: creation}
		if j := e.jobs[taskID]; j != nil {
			t.RunID, t.ProjectID = j.runID, j.projectID
		}
		targets = append(targets, t)
	}
	e.mu.Unlock()
	out := []RunResource{}
	if len(targets) == 0 {
		return out, nil
	}
	groups := make([]int, len(targets))
	for i, t := range targets {
		groups[i] = t.pgid
	}
	usage, err := process.SampleGroups(ctx, groups)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	cpuReadings.Lock()
	defer cpuReadings.Unlock()
	live := map[string]cpuReading{}
	for _, t := range targets {
		u, ok := usage[t.pgid]
		if !ok {
			continue // exited between the snapshot and ps
		}
		r := t.RunResource
		r.RSSBytes, r.Processes = u.RSSBytes, u.Processes
		reading := cpuReading{u.CPUSeconds, now}
		if prev, ok := cpuReadings.byGroup[t.key]; ok {
			if wall := now.Sub(prev.at).Seconds(); wall < 0.5 {
				reading = prev // too close (another tab polling): keep the longer window
			} else if u.CPUSeconds >= prev.seconds {
				pct := (u.CPUSeconds - prev.seconds) / wall * 100
				r.CPUPercent = &pct
			}
		}
		live[t.key] = reading
		out = append(out, r)
	}
	cpuReadings.byGroup = live
	return out, nil
}
