package api

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"strings"
	"time"
)

type restoreLeaseKey struct{}

func (s *Server) restoreBinding(ctx context.Context, t *core.Task, reconcile bool) (*core.ExecutionBinding, error) {
	held, _ := ctx.Value(restoreLeaseKey{}).(*core.ExecutionBinding)
	b, err := s.engine.TaskRestoreBinding(ctx, t, held, reconcile)
	if err != nil || b == nil {
		return nil, err
	}
	if ManagedPreviewActive(b.ID, b.Generation) {
		return nil, store.ErrExecutionBusy
	}
	return b, nil
}
func (s *Server) acquireRestoreBinding(ctx context.Context, b *core.ExecutionBinding, head string) (context.Context, func() error, error) {
	if b == nil {
		return ctx, func() error { return nil }, nil
	}
	lease, err := s.store.AcquireExecutionLease(ctx, *b, core.NewID("restore"), "restore", 3*time.Minute)
	if err != nil {
		return ctx, nil, err
	}
	released := false
	return context.WithValue(ctx, restoreLeaseKey{}, &lease), func() error {
		if released {
			return nil
		}
		released = true
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		oid, _, _ := strings.Cut(head, ":")
		if err := s.store.ReleaseExecutionLease(cleanup, lease, oid); err != nil {
			_ = s.store.TransitionExecutionBinding(cleanup, lease, core.BindingQuarantined, "restore_release_unknown")
			return err
		}
		return nil
	}, nil
}
func (s *Server) restoreLeaseValid(ctx context.Context) bool {
	held, _ := ctx.Value(restoreLeaseKey{}).(*core.ExecutionBinding)
	return held == nil || s.store.ValidateExecutionLease(ctx, *held) == nil
}
