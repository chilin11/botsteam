package acp

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/safefile"
)

const (
	quotaFileTokenEnv = "AGY_CLI_FORCE_FILE_TOKEN_STORAGE"
	quotaStderrMax    = 16 << 10
)

var errQuotaIsolation = errors.New("Antigravity quota requires a private, leased account home and temporary directory")

func quotaInvocation(cmd *exec.Cmd) bool {
	return cmd != nil && filepath.IsAbs(cmd.Path) && len(cmd.Args) == 3 && cmd.Args[1] == "usage" && cmd.Args[2] == "--json"
}

func quotaTempPath(home, usageHome string) (string, error) {
	tmpRoot := filepath.Join(home, "tmp")
	tmp := filepath.Join(usageHome, "tmp")
	if !filepath.IsAbs(home) || filepath.Clean(usageHome) != usageHome || filepath.Dir(usageHome) != tmpRoot ||
		!strings.HasPrefix(filepath.Base(usageHome), "usage-") || !privateDir(tmpRoot) || !privateDir(usageHome) || !privateDir(tmp) {
		return "", errQuotaIsolation
	}
	return tmp, nil
}

func quotaEnv(base []string, tmp string, isolated bool) []string {
	// Filter before setting values, including lower-case Windows variants.
	var env []string
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "AGY_") || strings.HasPrefix(key, "XDG_") {
			continue
		}
		switch key {
		case "TMPDIR", "TMP", "TEMP", "NO_COLOR", "SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY":
			continue
		case "HOME", "USERPROFILE", "CFFIXED_USER_HOME", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA":
			if isolated {
				continue
			}
		}
		env = append(env, entry)
	}
	return append(env, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp, "NO_COLOR=1")
}

type quotaOutput struct {
	data  bytes.Buffer
	limit int
	full  bool
}

func (o *quotaOutput) Write(p []byte) (int, error) {
	n := min(o.limit-o.data.Len(), len(p))
	if n != len(p) {
		o.full = true
	}
	_, _ = o.data.Write(p[:n])
	return len(p), nil // drain but discard oversized output
}

type quotaProcess interface {
	Done() <-chan struct{}
	Stop(context.Context) error
	CleanupError() error
	Wait() error
}

func (h *Manager) startQuotaProcess(cmd *exec.Cmd) (quotaProcess, error) {
	if fixture := h.root().testQuotaProcess; fixture != nil {
		return fixture(cmd)
	}
	return h.startAccountProcess(cmd)
}

// No output from the CLI is returned on error. The only persisted data is the
// schema-projected usage response (or a fixed error code/message).
func (h *Manager) probeQuota(ctx context.Context, path string) (groups []QuotaGroup, failure *QuotaError, retErr error) {
	home := h.privateRoot()
	if h.managed() && !privateDir(home) {
		return nil, &quotaFailed, nil
	}
	if err := safefile.EnsurePrivateDir(h.tempRoot()); err != nil {
		return nil, &quotaFailed, nil
	}
	usageHome, err := safefile.CreatePrivateDir(h.tempRoot(), "usage-")
	if err != nil {
		return nil, &quotaFailed, nil
	}
	defer func() {
		if usageHome != "" && os.RemoveAll(usageHome) != nil && retErr == nil {
			groups, failure = nil, &quotaFailed
		}
	}()
	tmp := filepath.Join(usageHome, "tmp")
	if err = safefile.CreatePrivateNamedDir(tmp); err != nil {
		return nil, &quotaFailed, nil
	}
	cmd := exec.Command(path, "usage", "--json")
	if test := h.root().testCommand; test != nil {
		cmd = test("usage", "--json")
	}
	cmd.Dir = usageHome
	cmd.Env = quotaEnv(h.environment(cmd.Env, tmp), tmp, h.managed())
	if err := h.scopeServiceEnvironment(cmd); err != nil {
		return nil, &quotaFailed, nil
	}
	if h.darwinNativeProfile() {
		if err := configureDarwinNativeUsage(cmd, home, usageHome); err != nil {
			return nil, &quotaFailed, nil
		}
	} else if h.windowsNativeProfile() {
		if err := configureWindowsNativeUsage(cmd, home, usageHome); err != nil {
			return nil, &quotaFailed, nil
		}
	} else if h.managed() {
		// Only fixture processes can emulate a native profile on another OS.
		// Never stage a legacy login or fall back to the user's default profile.
		fixture := h.root().pool.isolateUsage
		if fixture == nil || (h.root().testCommand == nil && h.root().testQuotaProcess == nil) || fixture(cmd, home, usageHome) != nil {
			return nil, &quotaNativeProfileRequired, nil
		}
	}
	suspend := h.suspendSignal()
	if h.suspension() != nil {
		return nil, nil, ErrSuspended
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	stdout, stderr := &quotaOutput{limit: quotaStdoutMax}, &quotaOutput{limit: quotaStderrMax}
	cmd.Stdout, cmd.Stderr, cmd.Stdin = stdout, stderr, nil
	cmd.WaitDelay = time.Second
	sup, err := h.startQuotaProcess(cmd)
	if err != nil {
		if errors.Is(err, ErrIsolationUnverified) || errors.Is(err, ErrBusy) || errors.Is(err, ErrNotInstalled) {
			return nil, nil, err
		}
		return nil, &quotaFailed, nil
	}
	var cleanupErr error
	select {
	case <-sup.Done():
		cleanupErr = sup.CleanupError()
	case <-ctx.Done():
		err = ctx.Err()
	case <-suspend:
		err = ErrSuspended
	}
	if err != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		cleanupErr = sup.Stop(stopCtx)
		cancel()
	}
	if cleanupErr != nil {
		h.cleanupAfterProcess(usageHome, sup.Done(), sup.CleanupError, cleanupErr)
		usageHome = "" // cleanup is quarantined until the process tree is confirmed gone
		return nil, nil, errors.Join(cleanupErr, err)
	}
	if err != nil {
		return nil, nil, err
	}
	if sup.Wait() != nil {
		diagnostic := strings.ToLower(stderr.data.String())
		switch {
		case strings.Contains(diagnostic, "please sign in"):
			return nil, &quotaSignedOut, nil
		case strings.Contains(diagnostic, `unexpected argument "usage"`), strings.Contains(diagnostic, "unexpected argument 'usage'"):
			return nil, &quotaOldRuntime, nil
		default:
			return nil, &quotaFailed, nil
		}
	}
	if !stdout.full {
		if groups, ok := parseQuotaUsage(stdout.data.Bytes()); ok {
			return groups, nil, nil
		}
	}
	return nil, &quotaFailed, nil
}
