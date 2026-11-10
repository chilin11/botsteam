package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"botsteam/internal/core"
)

func checkReplacementRevisionTx(ctx context.Context, tx *sql.Tx, proposal, target *core.MemoryEntry) error {
	// Pin the target revision, not wall-clock ordering: Windows can record
	// several writes in one clock tick, and clocks can move back.
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT snapshot_json FROM memory_revisions WHERE memory_id=? AND revision=1`, proposal.ID).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var pin struct {
		ReplacesID       string `json:"replaces_id"`
		ReplacesRevision int    `json:"replaces_revision"`
	}
	if err == nil {
		if err = json.Unmarshal([]byte(raw), &pin); err != nil {
			return err
		}
	}
	if pin.ReplacesRevision > 0 {
		if pin.ReplacesID != target.ID || pin.ReplacesRevision != target.Revision {
			return ErrMemoryConflict
		}
	} else if !target.UpdatedAt.Before(proposal.CreatedAt) {
		// Legacy proposals lack a revision pin. Ambiguous equal times must
		// fail closed rather than clobber a possibly newer fact.
		return ErrMemoryConflict
	}
	return nil
}

func snapshotMemoryTx(ctx context.Context, tx *sql.Tx, m *core.MemoryEntry) error {
	// Snapshot-only metadata avoids a schema change and keeps the target pin
	// immutable even when the proposal is edited or reviewed later.
	snapshot := struct {
		*core.MemoryEntry
		ReplacesRevision int `json:"replaces_revision,omitempty"`
	}{MemoryEntry: m}
	if m.ReplacesID != "" {
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM memories WHERE id=?`, m.ReplacesID).Scan(&snapshot.ReplacesRevision); err != nil {
			return err
		}
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memory_revisions(memory_id,revision,snapshot_json) VALUES(?,?,?)`, m.ID, m.Revision, string(data))
	return err
}
