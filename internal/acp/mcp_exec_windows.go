//go:build windows

package acp

import (
	"os"
	"os/exec"
)

// execReplace runs the MCP server with this helper's stdio (no exec on Windows).
func execReplace(path string, argv []string) error {
	cmd := exec.Command(path, argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
