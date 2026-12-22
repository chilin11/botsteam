package main

import (
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/api"
	"botsteam/internal/remotessh"
)

// Remote capabilities do not depend on the client's OS. Go SSH/SFTP is shared
// by macOS, Linux and Windows clients; the remote helper verifies native OS/arch.
// Native acceptance coverage is documented separately, not inferred from this map.
var supportedSSHTargets = map[string]bool{
	"linux/amd64:posix":  true,
	"linux/arm64:posix":  true,
	"darwin/arm64:posix": true,
}

func newRemoteService(dataDir, assets string) (*api.RemoteService, error) {
	dir := filepath.Join(dataDir, "ssh")
	if err := remotessh.EnsurePrivateDirectory(dir); err != nil {
		return nil, err
	}
	if assets == "" {
		if exe, err := os.Executable(); err == nil {
			assets = filepath.Join(filepath.Dir(exe), "remote") // Contents/Resources/remote in the app
		}
		if _, err := os.Stat(filepath.Join(assets, "manifest.json")); err != nil {
			assets = filepath.Join("resources", "remote", "generated")
		}
	}
	assets, _ = filepath.Abs(assets)
	supported := map[string]bool{}
	for k, v := range supportedSSHTargets {
		supported[k] = v
	}
	// Exact-cell overrides are only for explicit acceptance runs, never needed
	// by normal Linux VPS connections and never set by the desktop app.
	targets := map[string]string{}
	for _, cell := range strings.Split(os.Getenv("BOTSTEAM_SSH_ACCEPTANCE_TARGETS"), ",") {
		if cell = strings.TrimSpace(cell); cell != "" {
			targets[cell] = "acceptance-run-unvalidated"
		}
	}
	return api.NewRemoteService(remotessh.Options{TrustFile: filepath.Join(dir, "known_hosts"), AssetsDir: assets, SupportedTargets: supported, ValidatedTargets: targets})
}
