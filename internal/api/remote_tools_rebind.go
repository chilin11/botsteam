package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"botsteam/internal/remotessh"
	"botsteam/internal/runlog"
)

// Automatic recovery of a RUNNING SSH Run after its connection was lost.
//
// A Run's tool session is frozen to the connection it started on. When that
// connection drops (router reboot, Wi-Fi sleep), the helper stops the session's
// processes on heartbeat loss and persists a fenced cleanup receipt. Without
// recovery every later tool call of the Run failed with "remote connection
// offline" forever, even after the host was reachable and reconnected.
//
// On the next tool call the Run now reconnects with SAVED credentials only (no
// new host key, first install or password prompt), reads the old session's
// receipt over the new connection and, only if it is confirmed, starts a NEW
// tool session (new nonce) after durably moving the execution fence to it.
// Nothing is replayed: a call interrupted by the drop still fails; only a call
// that had not yet reached the host proceeds on the new session.

// remoteToolBinding is the replaceable tool session of one local Run.
type remoteToolBinding struct {
	runID, authority string
	ref              remotessh.WorkspaceRef // AuthorityID is set per connection

	rebind sync.Mutex // serializes recovery among concurrent tool calls

	mu     sync.Mutex
	tools  *remotessh.ToolRun
	fence  string
	closed bool
	logs   map[string]runlog.Owner
}

func (b *remoteToolBinding) current() *remotessh.ToolRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tools
}

// Fence is the Run's CURRENT execution fence ("epoch:nonce").
func (b *remoteToolBinding) Fence() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fence
}

// close freezes the binding for Run cleanup; no rebind can follow.
func (b *remoteToolBinding) close() *remotessh.ToolRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	b.logs = nil
	return b.tools
}

func newRunNonce() (string, error) {
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return hex.EncodeToString(nonce), nil
}

// rebindCommitTimeout bounds the receipt read and fence update after the
// reconnect itself (which has its own budget).
const rebindCommitTimeout = 30 * time.Second

// rebindRemoteTools replaces an offline tool session. It returns nil when the
// binding is usable again (possibly rebound by a concurrent call).
func (s *Server) rebindRemoteTools(ctx context.Context, b *remoteToolBinding) error {
	b.rebind.Lock()
	defer b.rebind.Unlock()
	old := b.current()
	if old == nil {
		return errors.New("SSH tool Run is no longer bound; no replay")
	}
	if !old.Offline() {
		return nil
	}
	svc := s.services.Remote
	id, status, err := svc.ensure(WithReconnect(ctx), b.authority)
	if err != nil {
		return fmt.Errorf("automatic SSH reconnect with saved credentials failed: %w", err)
	}
	commit, cancel := context.WithTimeout(ctx, rebindCommitTimeout)
	defer cancel()
	// The new helper must observe the same canonical root and root identity
	// before a tool session may be bound to it (this also registers the root).
	ref := b.ref
	ref.AuthorityID = id
	io, err := svc.Manager.OpenWorkspace(commit, id, ref)
	if err != nil {
		return fmt.Errorf("SSH reconnected, but the project root could not be verified: %w", err)
	}
	io.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.tools != old {
		return fmt.Errorf("%w: SSH tool Run ended during reconnect; no replay", remotessh.ErrOffline)
	}
	if handle, nonce, epoch, needed := old.CleanupFence(); needed {
		receipt, err := svc.Manager.ReadReceipt(commit, id, handle, nonce, epoch)
		if err == nil {
			err = old.AdoptReceipt(receipt)
		}
		if err != nil {
			return fmt.Errorf("%w: SSH reconnected, but the interrupted remote tool session has no confirmed cleanup receipt yet; nothing was replayed, retry shortly", remotessh.ErrOffline)
		}
	}
	// No session was begun, or its cleanup is now confirmed: a local receipt.
	if _, err = old.Stop(commit); err != nil {
		return fmt.Errorf("%w: previous remote tool session cleanup unconfirmed", remotessh.ErrOffline)
	}
	runNonce, err := newRunNonce()
	if err != nil {
		return err
	}
	next, err := svc.Manager.BindTools(id, remotessh.ToolRunRequest{RunHandle: b.runID, RunNonce: runNonce, Workspace: ref})
	if err != nil {
		return err
	}
	fence := fmt.Sprintf("%d:%s", status.Epoch, runNonce)
	// Fence first: the new session starts no process before this commits.
	if err = s.store.RebindRemoteExecution(commit, b.runID, b.fence, fence); err != nil {
		_, _ = next.Stop(context.Background()) // never begun: local receipt only
		next.Forget()
		return err
	}
	old.Forget()
	b.logs = nil
	b.tools, b.fence = next, fence
	log.Printf("remote run %s: tool session moved to reconnected SSH connection (epoch %d)", b.runID, status.Epoch)
	return nil
}

// runTools returns a Run's tool session, recovering it when its connection was
// lost. The returned workspace belongs to the current session.
func (s *Server) runTools(ctx context.Context, b *remoteToolBinding) (remotessh.WorkspaceIO, error) {
	tools := b.current()
	if tools == nil {
		return nil, errors.New("SSH tool Run is no longer bound; no local fallback")
	}
	io, err := tools.Workspace(ctx) // frozen connection/epoch, never authority's newer connection
	if err == nil || !tools.Offline() {
		return io, err
	}
	if rerr := s.rebindRemoteTools(ctx, b); rerr != nil {
		return nil, rerr
	}
	return b.current().Workspace(ctx)
}
