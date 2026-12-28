//go:build !darwin && !linux

package api

import (
	"botsteam/internal/store"
	"os"
)

const restoreSupported = false

func checkRestoreFile(string, restoreFile) string                 { return "unsupported_workspace" }
func publishRestore(string, restoreFile, *os.File, string) string { return "unsupported_workspace" }

func (s *Server) publishNativeTracked(dir, tmp, name string, mode os.FileMode, before, after string, exists bool, vault *os.File, object string) (bool, bool, error) {
	return false, false, nil
}

func (s *Server) publishNativeDeleteTracked(dir, name string, mode os.FileMode, before string, vault *os.File, object string) (bool, bool, error) {
	return false, false, nil
}

func openRecoveryVault(dir string) (*os.File, error)    { return nil, os.ErrPermission }
func sameRestoreVolume(vault *os.File, dir string) bool { return false }

func compareRestore(string, *os.File, string, restoreFile) (store.RestoreComparison, error) {
	return store.RestoreComparison{}, os.ErrPermission
}
