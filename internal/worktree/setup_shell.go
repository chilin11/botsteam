package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Existing worktree approvals authorize POSIX scripts only. Windows may use
// Git for Windows' shell, but it must never hand those scripts to PowerShell.
func setupShell() (string, error) {
	name := "sh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if p, e := exec.LookPath(name); e == nil && filepath.IsAbs(p) {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		if git, e := exec.LookPath("git.exe"); e == nil && filepath.IsAbs(git) {
			base := filepath.Dir(filepath.Dir(git))
			for _, dir := range []string{"bin", "usr/bin"} {
				p := filepath.Join(base, dir, "sh.exe")
				if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() {
					return p, nil
				}
			}
		}
	}
	return "", errors.New("approved worktree setup requires a POSIX sh interpreter; install Git for Windows or put sh on the host PATH")
}
