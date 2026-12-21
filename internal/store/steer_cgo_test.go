//go:build cgo

package store

import (
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"github.com/mattn/go-sqlite3"
)

func TestSteerEmptyClaimReadOnly(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	task := &core.Task{ID: "steer-empty", ProjectID: "proj_botsteam", Title: "empty", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueSteer(ctx, "bound", task.ID, "run-a", "only A"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE steer_messages SET run_id='run-a' WHERE id='bound'`); err != nil {
		t.Fatal(err)
	}
	var begins atomic.Int32
	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = conn.Raw(func(raw any) error {
		raw.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(op int, arg1, arg2, arg3 string) int {
			if op == sqlite3.SQLITE_TRANSACTION && arg1 == "BEGIN" {
				begins.Add(1)
			}
			return sqlite3.SQLITE_OK
		})
		return nil
	})
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Even a held writer mutex must not obstruct the empty read.
	done := make(chan error, 1)
	s.mu.Lock()
	go func() {
		m, err := s.ClaimSteer(ctx, task.ID, "run-b")
		if m != nil {
			err = fmt.Errorf("wrong Run claimed message")
		}
		done <- err
	}()
	select {
	case err = <-done:
		s.mu.Unlock()
	case <-time.After(time.Second):
		s.mu.Unlock()
		<-done
		t.Fatal("empty claim took the store lock")
	}
	if err != nil || begins.Load() != 0 {
		t.Fatal(err, begins.Load())
	}
	if m, err := s.ClaimSteer(ctx, task.ID, "run-a"); err != nil || m == nil || m.Status != "sent" || begins.Load() != 1 {
		t.Fatal(m, err, begins.Load())
	}
	if m, err := s.ClaimSteer(ctx, task.ID, "run-a"); err != nil || m != nil || begins.Load() != 1 {
		t.Fatal("second claim started transaction", m, err, begins.Load())
	}
}
