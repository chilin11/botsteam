//go:build linux || darwin

package process

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// Natural exit and explicit stop must both be POSITIVELY confirmed, including
// descendants in the pinned group; a confirmed result is never assumed.
func TestSupervisorConfirmsNaturalExitAndGroupStop(t *testing.T) {
	natural, err := Start(exec.Command("/bin/sh", "-c", "exit 0"))
	if err != nil {
		t.Fatal(err)
	}
	if err = natural.Wait(); err != nil || natural.CleanupError() != nil {
		t.Fatalf("natural exit not confirmed: wait=%v cleanup=%v", err, natural.CleanupError())
	}
	tree, err := Start(exec.Command("/bin/sh", "-c", "sleep 30 & sleep 30"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = tree.Stop(ctx); err != nil {
		t.Fatalf("group stop not confirmed: %v", err)
	}
}
