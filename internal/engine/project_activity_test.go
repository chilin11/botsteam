package engine

import (
	"context"
	"reflect"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func TestLiveProjectActivityUsesOnlyCurrentJobs(t *testing.T) {
	e := &Engine{jobs: map[string]*job{}, activeRuns: map[string]*piruntime.Client{}, remoteReservations: map[string]func(){"fence-only": nil}}
	add := func(task, project, id, name, phase string, hasClient bool) *job {
		j := &job{ctx: context.Background(), taskID: task, projectID: project, runID: "r-" + task, phase: phase, admitted: &core.Employee{ID: id, Name: name}}
		e.jobs[task] = j
		if hasClient {
			e.activeRuns[task] = &piruntime.Client{}
		}
		return j
	}
	add("root", "a", "leader", "Coordinator", "waiting_children", false)
	add("child-1", "a", "x", "A worker", "running", true)
	add("child-2", "a", "x", "A worker", "running", true)
	add("child-3", "a", "y", "Peer", "running", true)
	add("decision", "b", "y", "Peer", "waiting_input", true)
	add("permission", "b", "z", "Builder", "running", true)
	add("next", "b", "x", "A worker", "run_slot_queue", false)
	add("ended", "c", "x", "A worker", "running", false)
	add("teardown", "c", "x", "A worker", "running", true).questionsClosed = true
	e.compactions = map[string]*chatCompaction{"idle-chat": {task: &core.Task{ProjectID: "d", AssignedEmployeeID: "not-a-runner"}}}
	ids, got := e.LiveProjectActivity(map[string]bool{"r-permission": true, "prior-attempt": true})
	want := map[string][]ProjectActivity{
		"a": {{"running", "x", "A worker"}, {"running", "y", "Peer"}, {"waiting", "leader", "Coordinator"}},
		"b": {{"queued", "x", "A worker"}, {"waiting_approval", "z", "Builder"}, {"waiting_input", "y", "Peer"}},
		"c": {{"unknown", "x", "A worker"}},
		"d": {{State: "compacting"}},
	}
	if !reflect.DeepEqual(ids, []string{"a", "b", "c", "d"}) || !reflect.DeepEqual(got, want) {
		t.Fatalf("ids %v: got %+v, want %+v", ids, got, want)
	}
	clear(e.jobs)
	clear(e.compactions)
	ids, got = e.LiveProjectActivity(nil)
	if ids == nil || got == nil || len(ids) != 0 || len(got) != 0 {
		t.Fatalf("stale snapshot: %v %+v", ids, got)
	}
}
