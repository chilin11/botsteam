package api

import (
	"botsteam/internal/safefile"
	"context"
	"os"
	"path/filepath"
)

const vaultName = "recovery-objects"

func (s *Server) recoveryVault(ctx context.Context, root string) (*os.File, error) {
	data := s.services.DataDir
	if data == "" {
		var err error
		data, err = s.store.RecoveryDataDir(ctx)
		if err != nil {
			return nil, err
		}
	}
	data, err := filepath.EvalSymlinks(data)
	if err != nil || !filepath.IsAbs(data) {
		return nil, os.ErrPermission
	}
	dir := filepath.Join(data, vaultName)
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if rel, err := filepath.Rel(real, dir); err == nil && filepath.IsLocal(rel) {
		return nil, os.ErrPermission
	}
	if err := safefile.EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	vault, err := openRecoveryVault(dir)
	if err != nil {
		return nil, err
	}
	if !sameRestoreVolume(vault, root) || vault.Sync() != nil {
		vault.Close()
		return nil, os.ErrPermission
	}
	return vault, nil
}
