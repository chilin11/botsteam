package process

import (
	"os/exec"
	"sync"
	"testing"
	"time"
)

// Any process on the machine can exit between opening and reading its stat file
// (ESRCH). That says nothing about our own group and must not make it unknown.
func TestGroupCheckIgnoresUnrelatedProcessesExiting(t *testing.T) {
	stop, wg := make(chan struct{}), sync.WaitGroup{}
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = exec.Command("true").Run()
				}
			}
		})
	}
	defer wg.Wait()
	defer close(stop)
	n := nativeSupervisor{pid: 1 << 30} // a group nobody has
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		if empty, err := n.empty(); err != nil || !empty {
			t.Fatalf("empty=%v err=%v", empty, err)
		}
	}
}
