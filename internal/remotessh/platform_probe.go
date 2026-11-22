package remotessh

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Like PI-Desktop's bootstrap, ask the POSIX host for `uname -s` / `uname -m`
// before planning the helper install. A wrong OS/architecture choice would
// otherwise upload a helper that cannot start and surface only as "EOF".
// The saved profile is never rewritten here; the UI offers the correction.

// Mismatch reasons carry this stable code; web/remote.js offers the fix.
const platformMismatchCode = "remote_platform_mismatch"

var knownOtherKernel = regexp.MustCompile(`(?i)^(freebsd|openbsd|netbsd|dragonfly|sunos|aix|haiku|cygwin|mingw|msys)`)

// parseUname maps `uname -s` and `uname -m` output to helper platform names.
// ok=false when the output is not two recognisable lines.
func parseUname(out string) (goos, goarch, raw string, ok bool) {
	lines := strings.Fields(strings.TrimSpace(out))
	if len(lines) != 2 {
		return "", "", "", false
	}
	raw = lines[0] + "/" + lines[1]
	switch strings.ToLower(lines[0]) {
	case "linux":
		goos = "linux"
	case "darwin":
		goos = "darwin"
	default:
		// Only a real kernel name is a platform answer; other two-word output
		// (a restricted account's message) means the probe could not run.
		if !knownOtherKernel.MatchString(lines[0]) {
			return "", "", "", false
		}
	}
	switch strings.ToLower(lines[1]) {
	case "x86_64", "amd64":
		goarch = "amd64"
	case "aarch64", "arm64", "aarch64_be", "armv8l", "armv8b":
		goarch = "arm64"
	}
	return goos, goarch, raw, true
}

// checkRemotePlatform returns nil when the probe agrees with the profile or
// cannot run (restricted exec keeps the previous behaviour).
func checkRemotePlatform(ctx context.Context, client *ssh.Client, p Profile) error {
	if client == nil || p.Shell != "posix" || p.OS == "windows" {
		return nil
	}
	session, err := client.NewSession()
	if err != nil {
		return nil
	}
	defer session.Close()
	var stdout bytes.Buffer
	session.Stdout = &limitedWriter{w: &stdout, n: 256}
	done := make(chan error, 1)
	go func() { done <- session.Run("uname -s; uname -m") }()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		_ = session.Signal(ssh.SIGKILL)
		return ctx.Err()
	case <-timer.C:
		_ = session.Signal(ssh.SIGKILL)
		return nil
	case err = <-done:
	}
	if err != nil {
		return nil
	}
	goos, goarch, raw, ok := parseUname(stdout.String())
	if !ok {
		return nil
	}
	if goos == "" || goarch == "" {
		return fmt.Errorf("%w: remote_platform_unsupported: host reports %s; supported remotes are Linux or macOS on x64/arm64", ErrUnsupported, raw)
	}
	if goos != p.OS || goarch != p.Arch {
		return fmt.Errorf("%s: host reports %s/%s but this host is configured as %s/%s; edit the host's remote OS and architecture, then reconnect", platformMismatchCode, goos, goarch, p.OS, p.Arch)
	}
	return nil
}

type limitedWriter struct {
	w *bytes.Buffer
	n int
}

func (l *limitedWriter) Write(b []byte) (int, error) {
	if room := l.n - l.w.Len(); room > 0 {
		if len(b) > room {
			l.w.Write(b[:room])
		} else {
			l.w.Write(b)
		}
	}
	return len(b), nil
}
