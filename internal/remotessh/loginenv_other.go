//go:build !linux && !darwin

package remotessh

// Windows remote workspaces are not supported; keep the isolated environment.
func probeLoginEnv() map[string]string { return map[string]string{} }
