package engine

import (
	"context"
	"testing"

	"botsteam/internal/piruntime"
)

// Runs without a local supervised process (not yet started or remote) are
// skipped and no ps is spawned.
func TestRunResourcesSkipsRunsWithoutLocalProcess(t *testing.T) {
	e := &Engine{activeRuns: map[string]*piruntime.Client{"task_a": {}}, jobs: map[string]*job{}}
	runs, err := e.RunResources(context.Background())
	if err != nil || runs == nil || len(runs) != 0 {
		t.Fatalf("runs=%v err=%v", runs, err)
	}
}
