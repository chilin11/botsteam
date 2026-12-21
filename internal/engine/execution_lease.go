package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

const executionTTL = 45 * time.Second

type executionLeases struct {
	recoveryErr error
	mu          sync.Mutex
	owner       string
	held        map[string]core.ExecutionBinding
	pins        map[string]int
	done        chan struct{}
}

func (e *Engine) ensureExecution(ctx context.Context, target *core.ExecutionTarget) error {
	m := &e.execution
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := e.store.ExecutionBinding(ctx, target.Ref.BindingID)
	if err != nil {
		return err
	}
	if b.Generation != target.Ref.Generation || b.WorktreeIdentity != target.WorktreeIdentity || b.CanonicalRoot != target.Root || b.ProjectBindingRevision != target.Ref.ProjectBindingRevision {
		return store.ErrExecutionChanged
	}
	if b.State == core.BindingLeased {
		if b.LeaseOwner != m.owner || b.LeasePurpose != "execute" || b.LeaseEpoch != m.held[b.ID].LeaseEpoch {
			return store.ErrExecutionLease
		}
		err = e.store.ValidateExecutionLease(ctx, b)
	} else {
		b, err = e.store.AcquireExecutionLease(ctx, b, m.owner, "execute", executionTTL)
	}
	if err != nil {
		return err
	}
	m.held[b.ID] = b
	target.LeaseEpoch = b.LeaseEpoch
	return nil
}
func (e *Engine) createBoundRun(ctx context.Context, run *core.Run, target *core.ExecutionTarget) error {
	if target == nil {
		return e.store.CreateRun(ctx, run)
	}
	m := &e.execution
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.held[target.Ref.BindingID]
	if !ok || b.LeaseEpoch != target.LeaseEpoch {
		return store.ErrExecutionLease
	}
	return e.store.CreateExecutionRun(ctx, run, b)
}
func (e *Engine) finishBoundRun(ctx context.Context, run string, target core.ExecutionTarget, clean bool) error {
	m := &e.execution
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.held[target.Ref.BindingID]
	if !ok || b.LeaseEpoch != target.LeaseEpoch {
		return store.ErrExecutionLease
	}
	if !clean {
		delete(m.held, b.ID)
		return e.store.TransitionExecutionBinding(ctx, b, core.BindingQuarantined, "process_cleanup_unknown")
	}
	return e.store.ReleaseExecutionRun(ctx, run, b)
}
func (e *Engine) releaseIdleExecution(ctx context.Context, id string) {
	m := &e.execution
	m.mu.Lock()
	b, ok := m.held[id]
	m.mu.Unlock()
	if !ok {
		return
	}
	busy, err := e.store.ExecutionBusy(ctx, id)
	if err != nil || busy || e.opts.PreviewActive != nil && e.opts.PreviewActive(id, b.Generation) {
		return
	}
	info, err := e.verifyBinding(ctx, b)
	if ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.held[id].Revision != b.Revision || m.pins[id] > 0 || e.opts.PreviewActive != nil && e.opts.PreviewActive(id, b.Generation) {
		return
	}
	if err != nil {
		if e.store.TransitionExecutionBinding(ctx, b, core.BindingQuarantined, "workspace_binding_changed") == nil {
			delete(m.held, id)
		}
		return
	}
	if e.store.ReleaseExecutionLease(ctx, b, info.HeadSHA) == nil {
		delete(m.held, id)
	}
}
func (e *Engine) executionHeartbeat() {
	m := &e.execution
	defer close(m.done)
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-e.loopStop:
			return
		case <-tick.C:
		}
		m.mu.Lock()
		var ids, failed []string
		for id, b := range m.held {
			ctx, stop := e.cleanupContext()
			next, err := e.store.RenewExecutionLease(ctx, b, executionTTL)
			if err != nil {
				_ = e.store.TransitionExecutionBinding(ctx, b, core.BindingQuarantined, "lease_renewal_failed")
			}
			stop()
			if err != nil {
				delete(m.held, id)
				failed = append(failed, id)
				continue
			}
			m.held[id] = next
			ids = append(ids, id)
		}
		m.mu.Unlock()
		for _, id := range failed {
			e.mu.Lock()
			for _, j := range e.jobs {
				if j.executionID == id {
					j.cancel()
				}
			}
			e.mu.Unlock()
		}
		for _, id := range ids {
			ctx, stop := e.cleanupContext()
			e.releaseIdleExecution(ctx, id)
			stop()
		}
	}
}
func (e *Engine) executionAdmission(ctx context.Context, p *core.Project, req SubmitTaskRequest, id, channel string) error {
	if req.WorkspaceExpectation != nil && req.WorkspaceExpectation.Mode == "managed_worktree" {
		if remoteProject(p) {
			return store.ErrIsolationRemote
		}
		if channel != core.ChannelProject || req.ConversationID == "" || core.IsDirectorylessProject(p) {
			return store.ErrExecutionSelection
		}
	}
	if channel != core.ChannelProject || req.ConversationID == "" {
		return nil
	}
	x, err := e.store.ConversationExecution(ctx, p.ID, req.ConversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if x.Mode == "closed" {
		return store.ErrExecutionClosed
	}
	if x.Mode != "managed_worktree" {
		return nil
	}
	if remoteProject(p) {
		return store.ErrIsolationRemote
	}
	emp, err := e.store.GetEmployee(ctx, id)
	if err != nil {
		return err
	}
	if emp == nil {
		return errors.New("Bot not found")
	}
	c, err := e.store.GetConversation(ctx, req.ConversationID)
	if err != nil || c == nil {
		return store.ErrExecutionChanged
	}
	if override, ok := c.ModelOverrides[id]; ok {
		emp = employeeWithModel(emp, override)
	}
	if emp.IsACPEmployee() || core.IsACPProvider(emp.FallbackProviderID) {
		return store.ErrIsolationACP
	}
	if !e.ManagedExecutionAvailable() {
		return store.ErrExecutionBroker
	}
	return nil
}

// PinExecution bridges the interval between checking a view and registering a
// local service. After start the live preview supervisor retains the lease.
func (e *Engine) PinExecution(ctx context.Context, target core.ExecutionTarget) (func(), error) {
	if !e.ManagedExecutionAvailable() || e.opts.PreviewActive == nil {
		return nil, store.ErrExecutionBroker
	}
	m := &e.execution
	id := target.Ref.BindingID
	m.mu.Lock()
	if m.pins == nil {
		m.pins = map[string]int{}
	}
	m.pins[id]++
	m.mu.Unlock()
	release := sync.OnceFunc(func() {
		m.mu.Lock()
		m.pins[id]--
		if m.pins[id] == 0 {
			delete(m.pins, id)
		}
		m.mu.Unlock()
		cleanup, stop := e.cleanupContext()
		defer stop()
		e.releaseIdleExecution(cleanup, id)
	})
	if err := e.ensureExecution(ctx, &target); err != nil {
		release()
		return nil, err
	}
	if err := e.ValidateTarget(ctx, target); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Run before looking up any native history, including a previous shared turn.
func (e *Engine) checkCompactionWorkspace(ctx context.Context, p *core.Project, t *core.Task, emp *core.Employee) error {
	if t.ConversationID == "" || t.Channel != core.ChannelProject {
		return nil
	}
	selected, err := e.store.ConversationExecution(ctx, p.ID, t.ConversationID)
	if err != nil {
		return err
	}
	switch selected.Mode {
	case "closed":
		return store.ErrExecutionClosed
	case "managed_worktree":
		if remoteProject(p) {
			return store.ErrIsolationRemote
		}
		if emp.IsACPEmployee() || core.IsACPProvider(emp.FallbackProviderID) {
			return store.ErrIsolationACP
		}
		if !e.ManagedExecutionAvailable() {
			return store.ErrExecutionBroker
		}
	}
	return nil
}
