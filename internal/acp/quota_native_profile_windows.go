package acp

import (
	"os/exec"
	"path/filepath"
	"strings"
)

func init() { configureWindowsNativeUsage = windowsNativeUsage }

func windowsNativeUsage(cmd *exec.Cmd, home, usageHome string) error {
	if !quotaInvocation(cmd) || cmd.Dir != usageHome {
		return errQuotaIsolation
	}
	lease, err := windowsAccountHome(home)
	if err != nil || !lease.native {
		return errQuotaIsolation
	}
	tmp, err := quotaTempPath(home, usageHome)
	if err != nil {
		return err
	}
	profile, appDir := accountProfilePaths(home, true)
	for _, dir := range []string{profile, filepath.Join(profile, appDir),
		filepath.Join(home, "AppData"), filepath.Join(home, "AppData", "Roaming"), filepath.Join(home, "AppData", "Local")} {
		if !privateDir(dir) {
			return errQuotaIsolation
		}
	}
	// usage receives no ACP flags and no credential bytes. Both it and ACP
	// use the same official CLI storage paths on the same account lease.
	cmd.Env = windowsNativeEnvironment(quotaEnv(cmd.Env, tmp, true), home, profile)
	return nil
}

func windowsNativeEnvironment(base []string, home, profile string) []string {
	var env []string
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "AGY_") || strings.HasPrefix(key, "XDG_") ||
			strings.HasPrefix(key, "GOOGLE_") || strings.HasPrefix(key, "GEMINI_") {
			continue
		}
		switch key {
		case "HOME", "USERPROFILE", "CFFIXED_USER_HOME", "HOMEDRIVE", "HOMEPATH",
			"APPDATA", "LOCALAPPDATA", "ALLUSERSPROFILE", "PROGRAMDATA", "BASH_ENV", "ENV", "NODE_OPTIONS":
			continue
		}
		env = append(env, entry)
	}
	volume := filepath.VolumeName(home)
	return append(env, "HOME="+home, "USERPROFILE="+home, "HOMEDRIVE="+volume, "HOMEPATH="+strings.TrimPrefix(home, volume),
		"APPDATA="+filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"),
		"GEMINI_HOME="+profile, forceFileTokenEnv+"=1", "AGY_CLI_DISABLE_AUTO_UPDATE=true")
}
