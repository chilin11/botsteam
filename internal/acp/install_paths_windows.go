package acp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"botsteam/internal/process"
	"golang.org/x/sys/windows"
)

func (m *Manager) pinInstallPaths(create bool) (func(), error) {
	pins, err := windowsPinDirChain(filepath.Join(m.dir, "versions"), windows.FILE_SHARE_READ, create)
	if !create && errors.Is(err, os.ErrNotExist) {
		pins, err = windowsPinDirs(m.dir, windows.FILE_SHARE_READ)
	}
	return func() { windowsCloseFiles(pins) }, err
}

func (m *Manager) lockRuntimeMaintenance() (func(), error) { return m.windowsRuntimeLock(true) }

func (m *Manager) windowsRuntimeLock(exclusive bool) (func(), error) {
	pins, err := windowsPinDirs(m.dir, windows.FILE_SHARE_READ)
	if err != nil {
		return nil, err
	}
	f, err := windowsPrivateLock(filepath.Join(m.dir, ".runtime.lock"), exclusive)
	if err != nil {
		windowsCloseFiles(pins)
		if errors.Is(err, errWindowsVaultInUse) {
			return nil, fmt.Errorf("%w: the Antigravity runtime is in use by another BotsTeam process", ErrBusy)
		}
		return nil, err
	}
	return func() { _ = f.Close(); windowsCloseFiles(pins) }, nil
}

func (m *Manager) startPlatformAccountProcess(cmd *exec.Cmd, isolated bool) (*process.Supervisor, error) {
	if m.testCommand != nil && (!isolated || m.testIsolation != nil) {
		return process.Start(cmd)
	}
	release, err := m.windowsRuntimeLock(false)
	if err != nil {
		return nil, err
	}
	var sup *process.Supervisor
	if isolated {
		sup, err = m.startWindowsApproved(cmd)
	} else if path, _, readErr := m.Executable(); readErr != nil {
		err = readErr
	} else if !strings.EqualFold(cmd.Path, path) {
		err = ErrNotInstalled
	} else {
		sup, err = process.Start(cmd)
	}
	if err != nil {
		release()
		return nil, err
	}
	go func() {
		if sup.CleanupError() == nil {
			release()
		} else {
			// Keep the OS lock live, including after a GC, until app shutdown.
			m.mu.Lock()
			m.runtimeQuarantine = append(m.runtimeQuarantine, release)
			m.mu.Unlock()
		}
	}()
	return sup, nil
}

var errUnownedWindowsVersion = errors.New("Antigravity will not remove an unrecognized managed version directory")

// Only the directory named by the previous active record is eligible for
// retirement. The installer creates exactly one regular executable there;
// never recurse into directories, junctions, or unrecognized sibling entries.
func (m *Manager) windowsVersionPath(rec installRecord) (string, error) {
	if !versionPattern.MatchString(rec.Version) || rec.Path != m.executableName {
		return "", errUnownedWindowsVersion
	}
	dir := filepath.Join(m.dir, "versions", rec.Version)
	p, _, err := windowsOpenPath(dir, true, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ)
	if err != nil {
		return "", err
	}
	defer p.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(entries) != 1 || entries[0].Name() != rec.Path {
		return "", errUnownedWindowsVersion
	}
	f, _, err := windowsOpenPath(filepath.Join(dir, rec.Path), false, windows.GENERIC_READ, windows.FILE_SHARE_READ)
	if err != nil {
		return "", err
	}
	_ = f.Close()
	return dir, nil
}

func (m *Manager) windowsRetireVersion(rec installRecord) (string, string, error) {
	dir, err := m.windowsVersionPath(rec)
	if err != nil {
		return "", "", err
	}
	retired, err := os.MkdirTemp(filepath.Dir(dir), ".retired-")
	if err != nil {
		return "", "", err
	}
	if err = os.Remove(retired); err != nil {
		return "", "", err
	}
	if err = os.Rename(dir, retired); err != nil {
		return "", "", err
	}
	return dir, retired, nil
}

func (m *Manager) removeWindowsRetired(dir string) error {
	if dir == "" {
		return nil
	}
	p, _, err := windowsOpenPath(dir, true, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ)
	if err != nil {
		return err
	}
	// Never RemoveAll: even after a successful move the only child we own is
	// the fixed executable name. Removing a reparse leaf cannot follow it.
	err = os.Remove(filepath.Join(dir, m.executableName))
	_ = p.Close()
	if err != nil {
		return err
	}
	return os.Remove(dir)
}

func (m *Manager) windowsPreviousInstall() (installRecord, error) {
	prev, f, err := readWindowsInstall(m.dir)
	if f != nil {
		_ = f.Close()
	}
	return prev.record, err
}

func (m *Manager) preflightRuntime(mf manifest) error {
	current, err := m.readWindowsGeneration()
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = m.windowsUpdatePolicy(current.record, installRecord{Version: mf.Version, SHA512: mf.SHA512})
	return err
}

func (m *Manager) windowsUpdatePolicy(prev, rec installRecord) (bool, error) {
	machine := windowsMachine(runtime.GOARCH)
	approved := func(r installRecord) bool {
		return m.isApprovedWindowsPin(windowsIsolationPin{"windows", windowsIsolationPolicy, r.Version, machine, strings.ToLower(r.SHA512)})
	}
	protect := approved(prev) || m.CompatibleWindowsRuntimeVersion() != ""
	if protect && !approved(rec) {
		return false, errIsolationDowngrade
	}
	return protect, nil
}

func (m *Manager) publishRuntime(staging string, rec installRecord) error {
	prev, err := m.windowsPreviousInstall()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Reject an isolation downgrade before moving any files, including a
	// different image published under the same version. Recheck under the
	// maintenance lock even if the installation changed during download.
	protect, err := m.windowsUpdatePolicy(prev, rec)
	if err != nil {
		return err
	}
	if !versionPattern.MatchString(rec.Version) || rec.Path != m.executableName {
		return errUnownedWindowsVersion
	}
	final := filepath.Join(m.dir, "versions", rec.Version)
	var old, retired string
	if prev.Version == rec.Version {
		old, retired, err = m.windowsRetireVersion(prev)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	restore := func() error {
		if retired != "" {
			return os.Rename(retired, old)
		}
		return nil
	}
	if _, err = os.Lstat(final); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errUnownedWindowsVersion, err, restore())
	}
	if err = os.Rename(staging, final); err != nil {
		return errors.Join(err, restore())
	}
	// Check the published path before switching active.json. A failed PE,
	// digest, identity or metadata check follows the same rollback path.
	ctx, cancel := context.WithTimeout(context.Background(), windowsIsolationDeadline)
	defer cancel()
	_, proof, status := m.pinWindowsImage(ctx, rec, func() {}, protect)
	if proof == nil {
		err = errors.New(status.IsolationReason)
	} else {
		err = m.writeActiveInstall(rec)
		proof.close()
	}
	if err != nil {
		moveErr := os.Rename(final, staging)
		return errors.Join(err, moveErr, restore())
	}
	// Different versions coexist until the atomic active-record swap succeeds.
	if prev.Version != "" && prev.Version != rec.Version {
		_, retired, err = m.windowsRetireVersion(prev)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("Antigravity updated, but the previous version could not be retired: %w", err)
		}
	}
	return m.removeWindowsRetired(retired)
}

func (m *Manager) uninstallRuntime() error {
	prev, err := m.windowsPreviousInstall()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	old, retired, err := m.windowsRetireVersion(prev)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err // keep active untouched if any file can't be moved safely
	}
	if err := os.Remove(filepath.Join(m.dir, "active.json")); err != nil {
		if retired != "" {
			return errors.Join(err, os.Rename(retired, old))
		}
		return err
	}
	return m.removeWindowsRetired(retired)
}
