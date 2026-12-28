package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

const autoPruneThreshold = 512 << 20

var ErrStorageBusy = errors.New("storage maintenance in progress")

type StorageResult struct {
	At             time.Time `json:"at"`
	Automatic      bool      `json:"automatic"`
	PrunedCount    int       `json:"pruned_count"`
	SavedBytes     int64     `json:"saved_bytes"`
	ReclaimedBytes int64     `json:"reclaimed_bytes"`
	BatchFull      bool      `json:"batch_full"`
}

type StorageStatus struct {
	DBBytes            int64          `json:"db_bytes"`
	WALBytes           int64          `json:"wal_bytes"`
	FreePages          int64          `json:"free_pages"`
	ReclaimableBytes   int64          `json:"reclaimable_bytes"`
	AutoVacuum         string         `json:"auto_vacuum"`
	AutoPrune          bool           `json:"auto_prune"`
	AutoThresholdBytes int64          `json:"auto_threshold_bytes"`
	PrunableCount      int            `json:"prunable_count"`
	PrunableBytes      int64          `json:"prunable_bytes"`
	LastPrune          *StorageResult `json:"last_prune"`
}

type storageMaintenance struct {
	prune   sync.Mutex
	workers sync.WaitGroup
	path    string
	enabled bool
	next    time.Time
	cancel  context.CancelFunc
}

func (s *Store) initStorage() error {
	var seq int
	var name string
	if err := s.db.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &s.storage.path); err != nil {
		return err
	}
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM app_settings WHERE key='storage.auto' AND value='true')`).Scan(&s.storage.enabled); err != nil {
		return err
	}
	s.scheduleStorage()
	return nil
}

func (s *Store) SetAutoPrune(ctx context.Context, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_settings(key,value) VALUES('storage.auto',CASE WHEN ? THEN 'true' ELSE 'false' END) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, enabled)
	if err != nil {
		return err
	}
	s.storage.enabled = enabled
	if !enabled && s.storage.cancel != nil {
		s.storage.cancel()
	}
	return nil
}

// Called at open and under s.mu after task settlement, never by a polling timer.
func (s *Store) scheduleStorage() {
	m := &s.storage
	if !m.enabled || m.path == "" || time.Now().Before(m.next) {
		return
	}
	m.next = time.Now().Add(time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	m.cancel = cancel
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer cancel()
		if f, err := os.Stat(m.path); err == nil && f.Size() >= autoPruneThreshold {
			_, _ = s.pruneStorage(ctx, true)
		}
	}()
}

func (s *Store) stopStorage() {
	s.mu.Lock()
	s.storage.enabled = false
	if s.storage.cancel != nil {
		s.storage.cancel()
	}
	s.mu.Unlock()
	s.storage.workers.Wait()
}

func (s *Store) StorageStatus(ctx context.Context) (StorageStatus, error) {
	st := StorageStatus{AutoThresholdBytes: autoPruneThreshold}
	if path := s.storage.path; path != "" {
		f, err := os.Stat(path)
		if err != nil {
			return st, err
		}
		st.DBBytes = f.Size()
		if f, err = os.Stat(path + "-wal"); err == nil {
			st.WALBytes = f.Size()
		} else if !errors.Is(err, os.ErrNotExist) {
			return st, err
		}
	}
	var last sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT freelist_count,freelist_count*page_size,
 CASE auto_vacuum WHEN 2 THEN 'incremental' WHEN 1 THEN 'full' ELSE 'none' END,
 EXISTS(SELECT 1 FROM app_settings WHERE key='storage.auto' AND value='true'),
 (SELECT value FROM app_settings WHERE key='storage.last')
 FROM pragma_freelist_count,pragma_page_size,pragma_auto_vacuum`).Scan(&st.FreePages, &st.ReclaimableBytes, &st.AutoVacuum, &st.AutoPrune, &last)
	if err != nil {
		return st, err
	}
	if last.Valid {
		if err = json.Unmarshal([]byte(last.String), &st.LastPrune); err != nil {
			return st, err
		}
	}
	_, err = s.scanOutputs(ctx, time.Now().UTC(), 0, false, func(row outputChange) bool {
		st.PrunableCount++
		st.PrunableBytes += int64(len(row.before) - len(row.after))
		return true
	})
	return st, err
}

func (s *Store) PruneStorage(ctx context.Context) (StorageResult, error) {
	return s.pruneStorage(ctx, false)
}

func (s *Store) pruneStorage(ctx context.Context, automatic bool) (StorageResult, error) {
	m := &s.storage
	var result StorageResult
	if !m.prune.TryLock() {
		return result, ErrStorageBusy
	}
	defer m.prune.Unlock()
	now := time.Now().UTC()
	var start int64
	if automatic {
		if err := s.db.QueryRowContext(ctx, `SELECT coalesce((SELECT CAST(value AS INTEGER) FROM app_settings WHERE key='storage.cursor'),0)`).Scan(&start); err != nil {
			return result, err
		}
	}
	var changes []outputChange
	size := 0
	next, err := s.scanOutputs(ctx, now, start, automatic, func(row outputChange) bool {
		changes = append(changes, row)
		size += len(row.before)
		return len(changes) < 32 && size < 1<<20
	})
	if err != nil {
		return result, err
	}
	result.BatchFull = next != 0
	result.Automatic = automatic
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	// Recheck ownership, age, lifecycle and the exact payload inside the write transaction.
	if len(changes) > 0 {
		stmt, err := tx.PrepareContext(ctx, `UPDATE events SET payload=? WHERE id=? AND payload=? AND id IN (SELECT e.id `+outputScope+` AND e.id=?)`)
		if err != nil {
			return result, err
		}
		defer stmt.Close()
		for _, row := range changes {
			r, err := stmt.ExecContext(ctx, row.after, row.id, row.before, now, row.id)
			if err != nil {
				return result, err
			}
			n, err := r.RowsAffected()
			if err != nil {
				return result, err
			}
			if n == 1 {
				result.PrunedCount++
				result.SavedBytes += int64(len(row.before) - len(row.after))
			}
		}
	}
	var mode int
	var before, after, pageSize int64
	if err = tx.QueryRowContext(ctx, `SELECT auto_vacuum,page_count,page_size FROM pragma_auto_vacuum,pragma_page_count,pragma_page_size`).Scan(&mode, &before, &pageSize); err != nil {
		return result, err
	}
	if mode == 2 {
		// SQLite yields once per page. Exec only steps the first row.
		rows, err := tx.QueryContext(ctx, `PRAGMA incremental_vacuum(128)`)
		if err != nil {
			return result, err
		}
		for rows.Next() {
		}
		if err = rows.Err(); err != nil {
			return result, err
		}
		if err = tx.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&after); err != nil {
			return result, err
		}
		result.ReclaimedBytes = (before - after) * pageSize
	}
	result.At = time.Now().UTC()
	raw, err := json.Marshal(result)
	if err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO app_settings(key,value) VALUES('storage.last',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw)); err != nil {
		return result, err
	}
	if automatic {
		if _, err = tx.ExecContext(ctx, `INSERT INTO app_settings(key,value) VALUES('storage.cursor',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, next); err != nil {
			return result, err
		}
	}
	if result.PrunedCount > 0 {
		return result, s.commitMobileHistory(ctx, tx)
	}
	return result, tx.Commit()
}
