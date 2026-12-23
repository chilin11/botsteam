package acp

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
)

const (
	windowsNativeProfileLayout  = "windows-native-quota-v1"
	darwinNativeProfileLayout   = "darwin-native-quota-v1"
	nativeQuotaAppDir           = "antigravity-cli"
	minDarwinNativeQuotaVersion = "1.5.27"
)

// Use the native layout for new named accounts only. Never reinterpret a
// registered legacy account, its sign-in files, or its conversation history.
// A Darwin account created before the runtime is installed still gets the
// native layout (installs fetch the current release); every launch then
// re-checks the runtime version with darwinNativeRuntimeReady.
func (m *Manager) newNativeProfileLayout() string {
	switch {
	case runtime.GOOS == "darwin" && m.host() == "darwin":
		if _, version, err := m.Executable(); err == nil && !versionAtLeast(version, minDarwinNativeQuotaVersion) {
			return ""
		}
		return darwinNativeProfileLayout
	case runtime.GOOS == "windows" && m.host() == "windows" && windowsNativeQuotaPreview == "1":
		return windowsNativeProfileLayout
	default:
		return ""
	}
}

func (m *Manager) NativeQuotaForNewAccounts() bool {
	return m.newNativeProfileLayout() != ""
}

// windowsNativeQuotaPreview gates the Windows native-quota preview. Only a
// preview build sets it (-ldflags "-X botsteam/internal/acp.windowsNativeQuotaPreview=1");
// ordinary builds keep the legacy new-account layout and the rolling manifest.
// Accounts already enrolled by a preview build keep working in either build.
var windowsNativeQuotaPreview = ""

// The Windows-x64 preview package uses the exact official executable already
// approved by the isolation gate. This is not a change to the user's
// globally installed CLI, nor an unattended replacement of the managed one.
func (m *Manager) CompatibleWindowsRuntimeVersion() string {
	if windowsNativeQuotaPreview == "1" && runtime.GOOS == "windows" && runtime.GOARCH == "amd64" && m.host() == "windows" {
		return windowsCompatibleRelease.Version
	}
	return ""
}

var errDarwinNativeRuntimeTooOld = errors.New("this Antigravity account needs Antigravity " + minDarwinNativeQuotaVersion + " or newer; update it in Settings → Providers → Antigravity")

// darwinNativeRuntimeReady fails closed: an older or unverifiable agy may not
// honor file token storage and must never launch on a native-layout account.
func (m *Manager) darwinNativeRuntimeReady() error {
	if _, version, err := m.Executable(); err != nil {
		return err
	} else if !versionAtLeast(version, minDarwinNativeQuotaVersion) {
		return errDarwinNativeRuntimeTooOld
	}
	return nil
}

func (m *Manager) darwinNativeProfile() bool {
	return m.managed() && m.host() == "darwin" && m.profileLayout == darwinNativeProfileLayout
}

func (m *Manager) windowsNativeProfile() bool {
	return m.managed() && m.host() == "windows" && m.profileLayout == windowsNativeProfileLayout
}

// ManagedNativeQuota is safe to combine with a status snapshot's local
// consent bit without reading consent a second time.
func (m *Manager) ManagedNativeQuota() bool {
	return m.windowsNativeProfile() || m.darwinNativeProfile()
}

// darwinLinkedQuota: a macOS account in the older profile layout, whose
// sign-in is linked into a temporary home for the official usage command.
func (m *Manager) darwinLinkedQuota() bool {
	return m.managed() && m.host() == "darwin" && m.profileLayout != darwinNativeProfileLayout
}

// ManagedQuota reports whether this isolated account's quota can be checked.
func (m *Manager) ManagedQuota() bool {
	return m.ManagedNativeQuota() || m.darwinLinkedQuota()
}

var configureDarwinNativeUsage = func(*exec.Cmd, string, string) error { return errQuotaIsolation }
var protectDarwinNativeAccount = func(*exec.Cmd, string) error { return errQuotaIsolation }

func accountProfilePaths(home string, native bool) (string, string) {
	if native {
		return filepath.Join(home, ".gemini"), nativeQuotaAppDir
	}
	return filepath.Join(home, "profile"), acpAppDataDir
}

// Non-Windows builds cannot use the Windows native managed usage path.
var configureWindowsNativeUsage = func(*exec.Cmd, string, string) error { return errQuotaIsolation }
