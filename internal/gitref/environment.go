package gitref

import (
	"os"
	"runtime"
)

// HostGitEnvironment keeps Windows process/runtime paths without inheriting
// GIT_* configuration overrides or SSH credential variables from the host.
func HostGitEnvironment(env []string) []string {
	if runtime.GOOS == "windows" {
		for _, key := range []string{"SystemRoot", "SystemDrive", "ComSpec", "TEMP", "TMP", "PATHEXT"} {
			if v, ok := os.LookupEnv(key); ok {
				env = append(env, key+"="+v)
			}
		}
	}
	return env
}
