package acp

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"botsteam/internal/safefile"
	"golang.org/x/sys/windows"
)

// Neither usage nor SSH needs the local developer toolchain or agent sockets.
func (m *Manager) scopeServiceEnvironment(cmd *exec.Cmd) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	root, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	cmd.Env = append(windowsServiceBase(cmd.Env, !m.managed()), "SystemRoot="+root, "windir="+root, "ComSpec="+filepath.Join(system, "cmd.exe"), "PATH="+system+";"+root+";"+filepath.Join(system, "WindowsPowerShell", "v1.0"), "PATHEXT=.COM;.EXE;.BAT;.CMD", "NoDefaultCurrentDirectoryInExePath=1")
	return nil
}

func (m *Manager) scopeSSHEnvironment(cmd *exec.Cmd, tmp string) error {
	if len(cmd.Args) < 3 || cmd.Args[1] != "--settings" || cmd.Args[2] != filepath.Join(tmp, "ssh-settings.json") {
		return errors.New("SSH settings must belong to the current Run")
	}
	if err := m.scopeServiceEnvironment(cmd); err != nil {
		return err
	}
	if !m.managed() {
		return nil
	}
	home := m.privateRoot()
	if !strings.EqualFold(filepath.Dir(tmp), m.tempRoot()) || !strings.HasPrefix(filepath.Base(tmp), "run-") {
		return errors.New("SSH temporary directory does not belong to this account")
	}
	lease, err := windowsAccountHome(home)
	if err != nil {
		return err
	}
	if lease.native {
		return nil
	} // protect installs this account's native home.
	// Legacy login remains at --gemini-dir. Avoid touching the original Windows
	// user profile or creating another permanent account layout for native tools.
	for _, dir := range []string{"AppData", `AppData\Roaming`, `AppData\Local`} {
		if err = safefile.EnsurePrivateDir(filepath.Join(tmp, dir)); err != nil {
			return err
		}
	}
	volume := filepath.VolumeName(tmp)
	cmd.Env = append(cmd.Env, "HOME="+tmp, "USERPROFILE="+tmp, "HOMEDRIVE="+volume, "HOMEPATH="+strings.TrimPrefix(tmp, volume), "APPDATA="+filepath.Join(tmp, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(tmp, "AppData", "Local"))
	return nil
}

// Hold read-only sharing on both policy files through Job teardown. Rebuild
// the expected bytes from trusted Run inputs, not from the files being locked.
func pinSSHPolicy(cwd, tmp string, coordinator, delivery bool) (func(), error) {
	hook, settings, err := sshPolicyContents(coordinator, delivery)
	if err != nil {
		return nil, err
	}
	var pins []*os.File
	release := func() { windowsCloseFiles(pins) }
	for _, file := range []struct {
		path string
		want []byte
	}{
		{filepath.Join(cwd, ".agents", "hooks.json"), hook},
		{filepath.Join(tmp, "ssh-settings.json"), settings},
	} {
		dir := filepath.Dir(file.path)
		dirs, err := windowsPinDirs(dir, windowsVaultShare)
		if err != nil {
			release()
			return nil, err
		}
		pins = append(pins, dirs...)
		f, _, err := windowsOpenPath(file.path, false, windows.GENERIC_READ, windows.FILE_SHARE_READ)
		if err != nil {
			release()
			return nil, err
		}
		pins = append(pins, f)
		st, err := f.Stat()
		if err != nil || !privateDir(cwd) || !privateDir(dir) || !safefile.PrivateRegular(file.path, st) {
			release()
			return nil, errors.New("SSH ACP policy is not private")
		}
		raw, err := io.ReadAll(io.LimitReader(f, int64(len(file.want))+1))
		if err != nil || !bytes.Equal(raw, file.want) {
			release()
			return nil, errors.New("SSH ACP policy changed before launch")
		}
	}
	return release, nil
}
