package keepawake

import (
	"os"
	"os/exec"
	"strconv"
)

// System asks macOS not to idle to sleep. The display may still turn off, and
// closing the lid or choosing Sleep still sleeps. caffeinate also watches this
// process (-w), so a crash cannot leave the computer awake.
func System() (func(), error) {
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}, nil
}

// Supported reports whether System works on this platform.
const Supported = true
