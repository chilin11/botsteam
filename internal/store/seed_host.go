package store

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"time"

	"botsteam/internal/core"
)

const legacyMacSeedID = "mem_global_env"
const legacyMacSeedTitle = "用户软硬件环境与最佳实践"
const legacyMacSeedText = "用户环境：macOS Apple Silicon (arm64), zsh, Homebrew。此事实不规定其他项目的技术架构。"

func (s *Store) retireMacHostSeed() error {
	if runtime.GOOS == "darwin" {
		return nil
	}
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	m, err := scanMemory(tx.QueryRow(`SELECT `+memoryColumns+` FROM memories WHERE id=? AND title=? AND content=? AND source='seed' AND revision=1 AND scope='global' AND project_id='' AND employee_id='' AND kind='env_profile' AND verification='validated'`, legacyMacSeedID, legacyMacSeedTitle, legacyMacSeedText))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Databases created by earlier releases already hold this revision's
	// snapshot (snapshotLegacyMemories ran on every previous start). Keep that
	// original record; a duplicate insert would abort startup on upgrade.
	var baseline bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_revisions WHERE memory_id=? AND revision=?)`, m.ID, m.Revision).Scan(&baseline); err != nil {
		return err
	}
	if !baseline {
		if err = snapshotMemoryTx(ctx, tx, m); err != nil {
			return err
		}
	}
	m.Verification = core.VerificationStale
	m.Revision++
	m.UpdatedAt = time.Now().UTC()
	if _, err = tx.Exec(`UPDATE memories SET verification=?,revision=?,updated_at=? WHERE id=?`, m.Verification, m.Revision, m.UpdatedAt, m.ID); err != nil {
		return err
	}
	if err = snapshotMemoryTx(ctx, tx, m); err != nil {
		return err
	}
	return tx.Commit()
}
