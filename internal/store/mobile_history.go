package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"botsteam/internal/core"
)

type taskReader struct{ db relinkQueryer }

type MobileHistory struct {
	ServerInstanceID string `json:"server_instance_id"`
	HistoryEpoch     string `json:"history_epoch"`
}

func (s *Store) initMobileHistory() error {
	s.historyBoot = core.NewID("hist")
	_, err := s.db.Exec(`INSERT OR IGNORE INTO app_settings(key,value) VALUES('mobile.instance',?),('mobile.history','0')`, core.NewID("ins"))
	return err
}

// The epoch is global. Wake even unrelated project streams, but only once
// the destructive mutation and its invalidation are both durable.
func (s *Store) commitMobileHistory(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO app_settings(key,value) VALUES('mobile.history','1') ON CONFLICT(key) DO UPDATE SET value=value+1`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.wake.mu.Lock()
	defer s.wake.mu.Unlock()
	for _, listeners := range s.wake.listeners {
		for ch := range listeners {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	return nil
}

func (s *Store) MobileHistory(ctx context.Context) (MobileHistory, error) {
	return s.mobileHistory(ctx, s.db)
}
func (s *Store) mobileHistory(ctx context.Context, q relinkQueryer) (MobileHistory, error) {
	var h MobileHistory
	err := q.QueryRowContext(ctx, `SELECT a.value,?||'_'||b.value FROM app_settings a,app_settings b WHERE a.key='mobile.instance' AND b.key='mobile.history'`, s.historyBoot).Scan(&h.ServerInstanceID, &h.HistoryEpoch)
	return h, err
}

type MobileScope struct {
	ProjectID        string `json:"project_id"`
	Channel          string `json:"channel"`
	ConversationID   string `json:"conversation_id"`
	DirectEmployeeID string `json:"direct_employee_id"`
}

func (m MobileScope) Valid() bool {
	return strings.TrimSpace(m.ProjectID) != "" && (m.Channel == core.ChannelProject && strings.TrimSpace(m.ConversationID) != "" && m.DirectEmployeeID == "" || m.Channel == core.ChannelDirect && m.ConversationID == "" && strings.TrimSpace(m.DirectEmployeeID) != "")
}
func (m MobileScope) args() []any {
	return []any{m.ProjectID, m.ConversationID, m.Channel, m.DirectEmployeeID}
}

var ErrMobileEpoch = errors.New("history epoch changed")
var ErrMobileScope = errors.New("mobile chat not found")
var ErrMobileCursor = errors.New("cursor exceeds project history")

func (s *Store) mobileRead(ctx context.Context, m MobileScope, epoch string, read func(*sql.Tx, MobileHistory) error) error {
	if !m.Valid() {
		return ErrMobileScope
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	h, err := s.mobileHistory(ctx, tx)
	if err != nil {
		return err
	}
	if epoch != "" && h.HistoryEpoch != epoch {
		return ErrMobileEpoch
	}
	var exists bool
	if m.Channel == core.ChannelProject {
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE project_id=? AND id=?)`, m.ProjectID, m.ConversationID).Scan(&exists)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects p JOIN employees e ON e.id=? WHERE p.id=? AND (p.id NOT GLOB 'direct_*' OR p.default_employee_id=e.id))`, m.DirectEmployeeID, m.ProjectID).Scan(&exists)
	}
	if err != nil {
		return err
	}
	if !exists {
		return ErrMobileScope
	}
	if err = read(tx, h); err != nil {
		return err
	}
	return tx.Commit()
}
func mobileHigh(ctx context.Context, tx *sql.Tx, project string) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT coalesce(max(e.id),0) FROM events e JOIN tasks t ON t.id=e.task_id WHERE t.project_id=?`, project).Scan(&n)
	return n, err
}
