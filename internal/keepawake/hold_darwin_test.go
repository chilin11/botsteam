package keepawake

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Runs on a real Mac: macOS itself must list, then drop, our sleep assertion.
func TestSystemHoldsAndReleasesTheMacOSAssertion(t *testing.T) {
	if _, err := os.Stat("/usr/bin/pmset"); err != nil {
		t.Skip("pmset unavailable")
	}
	listed := func() bool {
		out, err := exec.Command("/usr/bin/pmset", "-g", "assertions").Output()
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(out), "\n") {
			if strings.Contains(line, "PreventUserIdleSystemSleep") && strings.Contains(line, "caffeinate") {
				return true
			}
		}
		return strings.Contains(string(out), "on behalf of "+strconv.Itoa(os.Getpid()))
	}
	if listed() {
		t.Skip("another caffeinate is already running")
	}
	release, err := System()
	if err != nil {
		t.Fatal(err)
	}
	wait := func(want bool) bool {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if listed() == want {
				return true
			}
		}
		return false
	}
	held := wait(true)
	release()
	if !held {
		t.Fatal("macOS does not list the sleep assertion")
	}
	if !wait(false) {
		t.Fatal("the sleep assertion was left behind")
	}
}
