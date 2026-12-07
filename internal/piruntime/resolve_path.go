package piruntime

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ResolvePiPath only resolves executables; it never reads provider configuration.
func ResolvePiPath() string {
	name := "pi"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if p := os.Getenv("BOTSTEAM_PI_PATH"); p != "" {
		if resolved, err := exec.LookPath(p); err == nil && (runtime.GOOS != "windows" || strings.EqualFold(filepath.Ext(resolved), ".exe")) {
			return resolved
		}
	}
	if p, err := os.Executable(); err == nil {
		d := filepath.Dir(p)
		for _, p := range []string{filepath.Join(d, "pi-engine", name), filepath.Join(d, "resources", "pi-engine", name), filepath.Join(d, "..", "Resources", "pi-engine", name), filepath.Join(d, name)} {
			if resolved, err := exec.LookPath(p); err == nil {
				return resolved
			}
		}
	}
	bundled := "." + string(filepath.Separator) + filepath.Join("resources", "pi-engine", name)
	for _, p := range []string{bundled, name} {
		if resolved, err := exec.LookPath(p); err == nil {
			return resolved
		}
	}
	if runtime.GOOS == "darwin" {
		if p, err := exec.LookPath("/opt/homebrew/bin/pi"); err == nil {
			return p
		}
	}
	return name
}
