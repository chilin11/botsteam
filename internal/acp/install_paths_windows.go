package acp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

func (m *Manager) publishRuntime(staging string, rec installRecord) error {
	prev, err := m.windowsPreviousInstall()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	final := filepath.Join(m.dir, "versions", rec.Version)
	var old, retired string
	if prev.Version != "" {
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
	if err = m.writeActiveInstall(rec); err != nil {
		moveErr := os.Rename(final, staging)
		return errors.Join(err, moveErr, restore())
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
