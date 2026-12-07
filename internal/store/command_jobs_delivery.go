package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"botsteam/internal/core"
)

// CommandContinuation is the single logical Run reservation for an exit. ID
// must be used as the new Run identity, including after a pre-send crash.
type CommandContinuation struct {
	JobID        string
	ExitRevision int64
	ID           string
	State        string
}

func scanCommandContinuation(row interface{ Scan(...any) error }) (CommandContinuation, error) {
	var c CommandContinuation
	err := row.Scan(&c.JobID, &c.ExitRevision, &c.ID, &c.State)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrCommandJobConflict
	}
	return c, err
}

// RecoverCommandJobs runs once on app startup, before dispatch. No PID is
// persisted or used to reattach or signal a process. A send fence might have
// crossed the network, so recovery never replays it.
func (s *Store) RecoverCommandJobs(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE command_jobs SET state='unknown',reason='supervisor_lost',ended_at=?,revision=revision+1,origin_revoked=1
WHERE state IN ('foreground','background')`, time.Now().UTC()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE command_job_deliveries SET state='delivery_unknown' WHERE state='sending'`); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkCommandJobOriginReady is only called after agent_settled AND Go finished
// teardown. Receipt creation before this point does not make it claimable.
func (s *Store) MarkCommandJobOriginReady(ctx context.Context, runID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE command_jobs SET origin_ready=1 WHERE run_id=? AND `+commandJobOriginValid+`
AND EXISTS(SELECT 1 FROM runs r WHERE r.id=command_jobs.run_id AND r.status='settled')`, runID)
	return err
}

// RevokeCommandJobOrigin is called under the origin's stop/delete admission
// fence. A claimed but unsent receipt is still cancellable.
func (s *Store) RevokeCommandJobOrigin(ctx context.Context, runID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE command_jobs SET origin_revoked=1 WHERE run_id=?`, runID); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE command_job_deliveries SET state='cancelled'
WHERE state IN ('pending','claimed') AND job_id IN (SELECT id FROM command_jobs WHERE run_id=?)`, runID); err != nil {
		return err
	}
	return tx.Commit()
}

const commandDeliveryEligible = `EXISTS(SELECT 1 FROM command_jobs WHERE id=command_job_deliveries.job_id
AND revision=command_job_deliveries.exit_revision AND origin_ready=1 AND ` + commandJobOriginValid + `)`

// CommandContinuations returns bounded candidates, not a snapshot of session
// idleness. A caller must revalidate and reserve under the common admission gate.
func (s *Store) CommandContinuations(ctx context.Context, limit int) ([]CommandContinuation, error) {
	limit = max(1, min(limit, 64))
	rows, err := s.db.QueryContext(ctx, `SELECT job_id,exit_revision,COALESCE(continuation_id,''),state FROM command_job_deliveries
WHERE state IN ('pending','claimed') AND `+commandDeliveryEligible+` ORDER BY rowid LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommandContinuation
	for rows.Next() {
		c, err := scanCommandContinuation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ClaimCommandContinuation is used ONLY inside the real session admission
// gate (queued user input, child work, questions/permissions, compaction, stop,
// delete and rebind checked there). Claim and continuation identity commit in
// one SQLite transition. An existing unsent claim can only resume by its ID.
func (s *Store) ClaimCommandContinuation(ctx context.Context, jobID string, exitRevision int64) (CommandContinuation, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CommandContinuation{}, err
	}
	defer tx.Rollback()
	c, err := scanCommandContinuation(tx.QueryRowContext(ctx, `UPDATE command_job_deliveries
SET state='claimed',continuation_id=? WHERE job_id=? AND exit_revision=? AND state='pending'
AND `+commandDeliveryEligible+` RETURNING job_id,exit_revision,continuation_id,state`, core.NewID("run"), jobID, exitRevision))
	if err == nil {
		err = tx.Commit()
	}
	return c, err
}

// ResumeCommandContinuation revalidates a pre-send claim under that same gate;
// the admission owner must ensure the ID has no other live Run slot.
func (s *Store) ResumeCommandContinuation(ctx context.Context, c CommandContinuation) (CommandContinuation, error) {
	return scanCommandContinuation(s.db.QueryRowContext(ctx, `SELECT job_id,exit_revision,continuation_id,state FROM command_job_deliveries
WHERE job_id=? AND exit_revision=? AND continuation_id=? AND state='claimed' AND `+commandDeliveryEligible, c.JobID, c.ExitRevision, c.ID))
}

// FenceCommandContinuationSend is the last durable transaction before handing
// off a provider request. Exactly one caller can acquire it. No ordinary user
// prompt is permitted; the adapter must deliver a paired native tool result.
func (s *Store) FenceCommandContinuationSend(ctx context.Context, c CommandContinuation) error {
	return oneCommandJob(s.db.ExecContext(ctx, `UPDATE command_job_deliveries SET state='sending'
WHERE job_id=? AND exit_revision=? AND continuation_id=? AND state='claimed' AND `+commandDeliveryEligible, c.JobID, c.ExitRevision, c.ID))
}

func (s *Store) FinishCommandContinuation(ctx context.Context, c CommandContinuation, confirmed bool) error {
	state := "delivery_unknown"
	if confirmed {
		state = "delivered"
	}
	return oneCommandJob(s.db.ExecContext(ctx, `UPDATE command_job_deliveries SET state=?
WHERE job_id=? AND exit_revision=? AND continuation_id=? AND state='sending'`, state, c.JobID, c.ExitRevision, c.ID))
}
