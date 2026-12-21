package store

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

type eventWake struct {
	mu        sync.Mutex
	listeners map[string]map[chan struct{}]struct{}
}

// SubscribeEventWake provides coalesced hints only. Subscribers replay from SQLite.
func (s *Store) SubscribeEventWake(projectID string) (<-chan struct{}, func()) {
	w := &s.wake
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	if w.listeners == nil {
		w.listeners = make(map[string]map[chan struct{}]struct{})
	}
	if w.listeners[projectID] == nil {
		w.listeners[projectID] = make(map[chan struct{}]struct{})
	}
	w.listeners[projectID][ch] = struct{}{}
	w.mu.Unlock()
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.listeners[projectID], ch)
		if len(w.listeners[projectID]) == 0 {
			delete(w.listeners, projectID)
		}
	}
}

func (w *eventWake) notify(project string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for ch := range w.listeners[project] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func eventProject(ctx context.Context, q rowQuerier, taskID string) (string, error) {
	var project string
	err := q.QueryRowContext(ctx, `SELECT project_id FROM tasks WHERE id=?`, taskID).Scan(&project)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return project, err
}

func (s *Store) commitEvents(ctx context.Context, tx *sql.Tx, taskIDs ...string) error {
	projects := map[string]bool{}
	seen := map[string]bool{}
	for _, id := range taskIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		project, err := eventProject(ctx, tx, id)
		if err != nil {
			return err
		}
		if project != "" {
			projects[project] = true
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for project := range projects {
		s.wake.notify(project)
	}
	return nil
}
