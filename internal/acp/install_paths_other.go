//go:build !windows

package acp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"botsteam/internal/process"
)

func (m *Manager) pinInstallPaths(create bool) (func(), error) {
	if create {
		return func() {}, os.MkdirAll(filepath.Join(m.dir, "versions"), 0700)
	}
	return func() {}, nil
}

func (m *Manager) lockRuntimeMaintenance() (func(), error) { return func() {}, nil }

func (m *Manager) startPlatformAccountProcess(cmd *exec.Cmd, isolated bool) (*process.Supervisor, error) {
	if isolated {
		return m.startWindowsApproved(cmd)
	}
	return process.Start(cmd)
}

func (m *Manager) preflightRuntime(manifest) error { return nil }

func (m *Manager) publishRuntime(staging string, rec installRecord) error {
	versions := filepath.Join(m.dir, "versions")
	final := filepath.Join(versions, rec.Version)
	if err := os.RemoveAll(final); err != nil {
		return err
	}
	if err := os.Rename(staging, final); err != nil {
		return err
	}
	if err := m.writeActiveInstall(rec); err != nil {
		return err
	}
	entries, err := os.ReadDir(versions)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() != rec.Version && !strings.HasPrefix(e.Name(), ".") {
			if err := os.RemoveAll(filepath.Join(versions, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) uninstallRuntime() error {
	if err := os.Remove(filepath.Join(m.dir, "active.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.RemoveAll(filepath.Join(m.dir, "versions"))
}
