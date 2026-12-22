package permissions

import (
	"context"
	"time"
)

type onceKey struct{ runID, callID string }
type onceApproval struct {
	operation, resource, snapshot string
	deadline                      time.Time
	approved                      bool
}

// AskOnce asks the user about exactly this tool call (automatic runs pass):
// project, default and Run grants never apply, and the request can only be approved once.
func (b *Broker) AskOnce(ctx context.Context, run Run, callID, capability, resource, reason string) error {
	if callID == "" || len(callID) > 256 {
		return ErrDenied
	}
	return b.ask(ctx, run, capability, resource, reason, callID, "")
}

// AskFileOnce authorizes only the current invocation. It never inherits a
// project/default/Run grant, and a duplicate call ID cannot reuse consent.
func (b *Broker) AskFileOnce(ctx context.Context, run Run, callID, operation, resource string) error {
	if callID == "" || len(callID) > 128 || resource == "" || (operation != "read" && operation != "edit" && operation != "write") {
		return ErrDenied
	}
	key := onceKey{run.RunID, callID}
	approval := &onceApproval{operation: operation, resource: resource}
	b.mu.Lock()
	if !b.activeLocked(run) || len(b.oneShots) >= 4096 || b.oneShots[key] != nil {
		b.mu.Unlock()
		return ErrDenied
	}
	b.oneShots[key] = approval
	b.mu.Unlock()
	capability := "file_write"
	if operation == "read" {
		capability = "file_read"
	}
	if err := b.ask(ctx, run, capability, resource, CredentialReason, callID, operation); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.oneShots[key] != approval || !b.activeLocked(run) || ctx.Err() != nil {
		return ErrInactive
	}
	approval.approved = true
	approval.deadline = time.Now().Add(b.ttl)
	return nil
}

// BindCredentialEditSnapshot enables exactly one publish for the snapshot
// read under edit consent; it cannot upgrade plain read consent to a write.
func (b *Broker) BindCredentialEditSnapshot(run Run, callID, resource, version string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.oneShots[onceKey{run.RunID, callID}]
	if !b.activeLocked(run) || a == nil || !a.approved || a.operation != "edit" || a.resource != resource || a.snapshot != "" || version == "" || !time.Now().Before(a.deadline) {
		return ErrDenied
	}
	a.snapshot = version
	return nil
}

// AuthorizeCredentialEdit consumes consent for a matching pre-read, or asks
// once for an explicit direct edit that did not use a bridge pre-read.
func (b *Broker) AuthorizeCredentialEdit(ctx context.Context, run Run, callID, resource, version string) error {
	b.mu.Lock()
	a := b.oneShots[onceKey{run.RunID, callID}]
	if a == nil {
		b.mu.Unlock()
		return b.AskFileOnce(ctx, run, callID, "edit", resource)
	}
	defer b.mu.Unlock()
	if !b.activeLocked(run) || ctx.Err() != nil || !a.approved || a.operation != "edit" || a.resource != resource || a.snapshot == "" || a.snapshot != version || !time.Now().Before(a.deadline) {
		return ErrDenied
	}
	a.approved, a.snapshot = false, ""
	return nil
}
