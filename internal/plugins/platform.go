package plugins

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func commandExecutable(name string, mode os.FileMode) bool {
	if runtime.GOOS == "windows" {
		// Windows has no POSIX execute bit. Invoke native executables directly,
		// never infer a shell interpreter for .cmd/.bat/.ps1 packages.
		return strings.EqualFold(filepath.Ext(name), ".exe")
	}
	return mode&0111 != 0
}

func pluginEnvironment(home string) []string {
	env := []string{"LANG=en_US.UTF-8", "HOME=" + home, "TMPDIR=" + home}
	if runtime.GOOS != "windows" {
		return append(env, "PATH=/usr/bin:/bin")
	}
	// Keep only the OS environment needed to run native Windows tools. Do not
	// leak host credentials or caller PATH entries into the plugin environment.
	root := os.Getenv("SystemRoot")
	system := filepath.Join(root, "System32")
	return append(env, "SystemRoot="+root, "WINDIR="+root,
		"PATH="+strings.Join([]string{system, filepath.Join(system, "Wbem"), filepath.Join(system, "WindowsPowerShell", "v1.0")}, string(os.PathListSeparator)),
		"ComSpec="+filepath.Join(system, "cmd.exe"), "USERPROFILE="+home, "TEMP="+home, "TMP="+home)
}
