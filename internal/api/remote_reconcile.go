package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

// Automatic reconciliation of quarantined remote Runs.
//
// A Run becomes "unknown" when the SSH link drops before its tool session's
// cleanup receipt is read (router reboot, Wi-Fi sleep, VPN flap). The helper
// still stops that Run's processes on heartbeat loss and persists a fenced
// receipt, so the backend keeps reconnecting in the background with saved
// credentials only (no new host key, first install or password prompt) and
// reads that receipt. Only a confirmed receipt clears quarantine; old commands
// are never replayed. Hosts that need a human decision keep the manual
// controls and are retried at the slowest pace.

var (
	remoteReconcileIdle   = 15 * time.Second // scan interval while nothing is quarantined
	remoteReconcileDelays = []time.Duration{3 * time.Second, 10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
)

var (
	errNoCleanupReceipt    = errors.New("no confirmed cleanup receipt; execution remains quarantined")
	errFenceUnreconcilable = errors.New("execution fence is not reconcilable")
)

func pendingReconcile(row store.RemoteExecution) bool {
	return row.State == "unknown" || (row.State == "cleaned" && row.LocalUnsettled)
}

// reconcileExecution reads the fenced receipt from the CURRENT helper of the
// same verified authority and, if confirmed, lets the engine settle the task.
func (s *Server) reconcileExecution(ctx context.Context, row store.RemoteExecution) (remotessh.CleanupReceipt, error) {
	id, _, err := s.services.Remote.Connection(row.AuthorityID)
	if err != nil {
		return remotessh.CleanupReceipt{}, err
	}
	epoch, nonce, ok := splitRemoteEpoch(row.Epoch)
	if !ok {
		return remotessh.CleanupReceipt{}, errFenceUnreconcilable
	}
	receipt, err := s.services.Remote.Manager.ReadReceipt(ctx, id, row.RunID, nonce, epoch)
	if err != nil {
		return receipt, errNoCleanupReceipt
	}
	raw, _ := json.Marshal(receipt)
	if err = s.engine.ResolveRemoteCleanup(ctx, row.RunID, row.Epoch, raw); err != nil {
		return receipt, err
	}
	return receipt, nil
}

type remoteReconciler struct {
	next     map[string]time.Time // authority -> earliest next attempt
	failures map[string]int
}

// StartRemoteReconciler runs until ctx ends. Call once, after ConfigureServices.
func (s *Server) StartRemoteReconciler(ctx context.Context) {
	if s.services.Remote == nil || s.services.Remote.Manager == nil || s.engine == nil {
		return
	}
	go func() {
		r := &remoteReconciler{next: map[string]time.Time{}, failures: map[string]int{}}
		timer := time.NewTimer(remoteReconcileDelays[0])
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			timer.Reset(s.reconcilePass(ctx, r, time.Now()))
		}
	}()
}

// reconcilePass tries every due authority once and returns the next wait.
func (s *Server) reconcilePass(ctx context.Context, r *remoteReconciler, now time.Time) time.Duration {
	rows, err := s.store.ListRemoteExecutions(ctx, "")
	if err != nil {
		return remoteReconcileIdle
	}
	pending := map[string][]store.RemoteExecution{}
	for _, row := range rows {
		if pendingReconcile(row) {
			pending[row.AuthorityID] = append(pending[row.AuthorityID], row)
		}
	}
	for authority := range r.next {
		if pending[authority] == nil {
			delete(r.next, authority)
			delete(r.failures, authority)
		}
	}
	wait := remoteReconcileIdle
	for authority, list := range pending {
		if at, ok := r.next[authority]; ok && now.Before(at) {
			wait = min(wait, at.Sub(now))
			continue
		}
		if reconcileAuthorityStep(s, ctx, authority, list) {
			delete(r.next, authority)
			delete(r.failures, authority)
			continue
		}
		n := r.failures[authority]
		delay := remoteReconcileDelays[min(n, len(remoteReconcileDelays)-1)]
		r.failures[authority], r.next[authority] = n+1, now.Add(delay)
		wait = min(wait, delay)
	}
	return wait
}

// reconcileAuthorityStep is replaced only by scheduling tests.
var reconcileAuthorityStep = (*Server).reconcileAuthority

// reconcileAuthority reconnects without new decisions or secrets, then reads
// each pending receipt. It reports whether every execution was settled.
func (s *Server) reconcileAuthority(ctx context.Context, authority string, rows []store.RemoteExecution) bool {
	attempt, cancel := context.WithTimeout(ctx, reconnectAttemptTimeout+30*time.Second)
	defer cancel()
	if err := s.reconnectAuthority(attempt, authority, true); err != nil {
		return false
	}
	settled := true
	for _, row := range rows {
		if _, err := s.reconcileExecution(attempt, row); err != nil {
			settled = false
			continue
		}
		log.Printf("remote run %s: cleanup receipt confirmed after reconnect", row.RunID)
	}
	return settled
}
