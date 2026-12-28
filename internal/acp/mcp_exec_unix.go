//go:build !windows

package acp

import (
	"os"
	"os/exec"
	"syscall"
)

// execReplace replaces this helper with the MCP server, keeping its stdio.
func execReplace(path string, argv []string) error {
	return syscall.Exec(path, argv, os.Environ())
}

func mcpServerCommand(path string, argv []string) (*exec.Cmd, error) {
	cmd := exec.Command(path, argv[1:]...)
	cmd.Args[0] = argv[0]
	return cmd, nil
}
