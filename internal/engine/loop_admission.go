package engine

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"botsteam/internal/core"
)

// Interval fires reserve an execution slot without queueing. Ownership moves
// from admission to execute; early validation/cancellation returns it in run().
type loopAdmission struct {
	root      string
	projectID string
}

func (e *Engine) reserveLoopLaneLocked(p *core.Project) (*loopAdmission, error) {
	lane := ""
	if remoteProject(p) {
		lane = "remote:" + p.Workspace.AuthorityID
	} else {
		root, err := filepath.Abs(p.RootPath)
		if err != nil {
			return nil, err
		}
		lane, err = filepath.EvalSymlinks(root)
		if err != nil {
			return nil, err
		}
	}
	sched := e.schedulerLocked()
	if !sched.tryAcquire(p.ID, slotLoop) {
		return nil, nil
	}
	// Never wait for a slot here: e.mu is held, and freeing one needs it.
	if e.sem != nil {
		select {
		case e.sem <- struct{}{}:
		default:
			sched.release(p.ID, slotLoop)
			return nil, nil
		}
	}
	if lease := e.roots[lane]; lease != nil {
		lease.count++
	} else {
		e.roots[lane] = &rootLease{count: 1}
	}
	return &loopAdmission{root: lane, projectID: p.ID}, nil
}

func (e *Engine) dropLoopAdmissionLocked(admission *loopAdmission) {
	if e.sem != nil {
		<-e.sem
	}
	e.schedulerLocked().release(admission.projectID, slotLoop)
	if lease := e.roots[admission.root]; lease != nil {
		if lease.count--; lease.count == 0 {
			delete(e.roots, admission.root)
		}
	}
	e.signalLocked()
}

func (e *Engine) releaseLoopAdmission(j *job) {
	if j.loopAdmission == nil {
		return
	}
	e.mu.Lock()
	e.dropLoopAdmissionLocked(j.loopAdmission)
	j.loopAdmission = nil
	e.mu.Unlock()
}

func (e *Engine) acquireTaskLane(j *job, t *core.Task, lane string, wait func()) (func(), error) {
	admission := j.loopAdmission
	if admission == nil {
		projectID := j.projectID
		if projectID == "" && t != nil {
			projectID = t.ProjectID
		}
		return e.acquireLaneClass(j.ctx, lane, projectID, taskSlotClass(t), wait)
	}
	if admission.root != lane {
		return nil, errors.New("workspace changed after scheduled execution admission")
	}
	if err := j.ctx.Err(); err != nil {
		return nil, err
	}
	j.loopAdmission = nil // execute owns normal release/quarantine from here
	return func() {
		e.mu.Lock()
		e.dropLoopAdmissionLocked(admission)
		e.mu.Unlock()
	}, nil
}

func (e *Engine) skipLoopTickLocked(ctx context.Context, job *core.LoopJob, now time.Time) error {
	interval := job.Interval()
	job.NextRunAt = now.Add(interval - now.Sub(job.NextRunAt)%interval)
	return e.store.UpdateLoopJob(ctx, job)
}

// A wall-clock gap also catches sleep with a still-live process. UTC removes
// monotonic clock readings that may exclude suspend on some platforms.
func (e *Engine) rebaseAfterSchedulerGap(ctx context.Context, previous, now time.Time) error {
	if now.Sub(previous) <= 2*time.Second {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	return e.store.RebaseLoopSchedules(ctx, now)
}
