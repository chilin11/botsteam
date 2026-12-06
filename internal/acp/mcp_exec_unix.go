//go:build !windows

package acp

import (
	"os"
	"syscall"
)

// execReplace replaces this helper with the MCP server, keeping its stdio.
func execReplace(path string, argv []string) error {
	return syscall.Exec(path, argv, os.Environ())
}
