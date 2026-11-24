package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// A Run whose model turn settled cleanly can still lose its SSH link before the
// remote tool session's cleanup receipt is read. Its terminal outcome is kept
// beside the quarantined execution so a later confirmed receipt (or audited user
// acknowledgement) can finish the task with the real reply instead of a WIP stub.
// It never clears quarantine by itself.

const maxRemoteSettledBytes = 4 << 20

func addRemoteSettledColumn(tx *sql.Tx) error {
	rows, err := tx.Query(`PRAGMA table_info(remote_executions)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var n, notnull, pk int
		var name, typ string
		var value sql.NullString
		if err = rows.Scan(&n, &name, &typ, &notnull, &value, &pk); err != nil {
			rows.Close()
			return err
		}
		found = found || name == "settled_json"
	}
	err = rows.Err()
	rows.Close()
	if err != nil || found {
		return err
	}
	_, err = tx.Exec(`ALTER TABLE remote_executions ADD COLUMN settled_json TEXT NOT NULL DEFAULT ''`)
	return err
}

// SaveRemoteSettled records the settled outcome of a quarantined execution.
func (s *Store) SaveRemoteSettled(ctx context.Context, runID, epoch string, outcome json.RawMessage) error {
	if len(outcome) == 0 || len(outcome) > maxRemoteSettledBytes || !json.Valid(outcome) {
		return errors.New("bounded settled outcome required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE remote_executions SET settled_json=?,updated_at=? WHERE run_id=? AND epoch=? AND state='unknown'`, string(outcome), time.Now().UTC(), runID, epoch)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errors.New("remote execution fence no longer matches"))
	}
	return nil
}

// RemoteSettled returns the saved outcome for this exact fence, or nil.
func (s *Store) RemoteSettled(ctx context.Context, runID, epoch string) (json.RawMessage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT settled_json FROM remote_executions WHERE run_id=? AND epoch=?`, runID, epoch).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || raw == "" {
		return nil, err
	}
	return json.RawMessage(raw), nil
}
