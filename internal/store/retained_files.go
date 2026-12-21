package store

import (
	"context"
	"errors"
	"path/filepath"
	"time"
)

// The live inode cannot be copied into SQLite. Reserve its private name before
// publication so interrupted operations remain traceable even after restart.
func (s *Store) ReserveRetainedFile(ctx context.Context, object, operation, path string, seq int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO retained_files(object_id,operation_id,native_seq,path,created_at) VALUES(?,?,?,?,?)`, object, operation, seq, path, time.Now().UTC())
	return err
}

func (s *Store) ReleaseNativeReservation(ctx context.Context, object string, seq int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM retained_files WHERE object_id=? AND native_seq=? AND operation_id='' AND native_seq>0`, object, seq)
	return err
}

func (s *Store) RecoveryDataDir(ctx context.Context) (string, error) {
	var dir string
	err := s.db.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&dir)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("private recovery storage unavailable")
	}
	return filepath.Dir(dir), nil
}
