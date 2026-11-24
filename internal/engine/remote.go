package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Remote work uses the same scheduler, Client and event pump as local work.
// Hosts provide transport only; there is no second remote task queue.
type RemoteWorkspaceOpener func(context.Context, *core.WorkspaceRef) (remotessh.WorkspaceIO, error)

func remoteProject(p *core.Project) bool { return p != nil && p.Workspace.IsRemote() }

// RemoteOfflineSummaryPrefix starts every task summary for work that could not
// reach its SSH host; the UI keys its "Reconnect" action on it.
const RemoteOfflineSummaryPrefix = "SSH not connected"

func remoteOfflineSummary(reason string) string {
	return store.BoundText(RemoteOfflineSummaryPrefix+": "+reason+". Reconnect the SSH host, then continue; this request did not finish.", 2048)
}

// offlineOr names an unreachable SSH host as the cause instead of fallback.
func offlineOr(result error, reason, fallback string) string {
	if errors.Is(result, remotessh.ErrOffline) {
		return remoteOfflineSummary(reason)
	}
	return fallback
}

func (e *Engine) remoteWorkspace(ctx context.Context, p *core.Project) (remotessh.WorkspaceIO, error) {
	if !remoteProject(p) || e.opts.RemoteWorkspace == nil {
		return nil, errors.New("remote workspace service unavailable; no local fallback")
	}
	if err := p.Workspace.Validate(); err != nil {
		return nil, err
	}
	io, err := e.opts.RemoteWorkspace(ctx, p.Workspace)
	if err != nil {
		return nil, err
	}
	actual := io.Ref()
	if actual.AuthorityID != p.Workspace.AuthorityID || actual.RootIdentity != p.Workspace.RootIdentity || actual.CanonicalRoot != p.Workspace.CanonicalRoot {
		io.Close()
		return nil, errors.New("remote workspace identity changed")
	}
	return io, nil
}

func (e *Engine) remoteInstructions(ctx context.Context, p *core.Project) ([]instructionSnapshot, error) {
	io, err := e.remoteWorkspace(ctx, p)
	if err != nil {
		return nil, err
	}
	defer io.Close()
	rules, err := io.Rules(ctx)
	if err != nil {
		return nil, err
	}
	out := []instructionSnapshot{}
	for _, rule := range rules {
		out = append(out, instructionSnapshot{Path: rule.Path, SHA256: rule.SHA256, Content: rule.Content})
	}
	return out, nil
}

// Quarantine retains the in-memory scheduler reservation. Persistent records are
// restored separately at startup, so restarting is not a way to free unknown work.
func (e *Engine) markRemoteUnknown(taskID, authority string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.remoteUnknownAuthority == nil {
		e.remoteUnknownAuthority = make(map[string]string)
	}
	e.remoteUnknownAuthority[taskID] = authority
	e.signalLocked()
}

func (e *Engine) remoteAuthorityQuarantined(authority string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, unknown := range e.remoteUnknownAuthority {
		if unknown == authority {
			return true
		}
	}
	return false
}

func (e *Engine) retainRemoteReservation(taskID string, release func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.remoteReservations[taskID] = release
	e.signalLocked()
}
func (e *Engine) restoreRemoteReservations(ctx context.Context) error {
	rows, err := e.store.ListRemoteExecutions(ctx, "")
	if err != nil {
		return err
	}
	for _, x := range rows {
		if x.State != "unknown" {
			continue
		}
		var release func()
		select {
		case e.sem <- struct{}{}:
			release = func() { <-e.sem }
		default:
		}
		e.remoteReservations[x.TaskID] = release
		if e.remoteUnknownAuthority == nil {
			e.remoteUnknownAuthority = make(map[string]string)
		}
		e.remoteUnknownAuthority[x.TaskID] = x.AuthorityID
	}
	return nil
}
func (e *Engine) releaseRemoteReservation(taskID string) {
	e.mu.Lock()
	release, exists := e.remoteReservations[taskID]
	delete(e.remoteReservations, taskID)
	delete(e.remoteUnknownAuthority, taskID)
	if exists && release != nil {
		// Transfer the slot to an excess restored quarantine before making it free.
		transferred := false
		for id, other := range e.remoteReservations {
			if other == nil {
				e.remoteReservations[id] = release
				transferred = true
				break
			}
		}
		if transferred {
			release = nil
		}
	}
	e.signalLocked()
	e.mu.Unlock()
	if release != nil {
		release()
	}
}

// AcknowledgeRemoteCleanup is an authenticated USER operation, never a runtime
// tool. The statement records external verification, not an engine-observed kill.
func (e *Engine) AcknowledgeRemoteCleanup(ctx context.Context, runID, epoch string, verified bool) error {
	if !verified {
		return errors.New("explicit external process-tree verification required")
	}
	receipt, _ := json.Marshal(map[string]any{"cleanup": "externally_acknowledged", "run_id": runID, "epoch": epoch, "engine_verified": false})
	return e.clearRemoteUnknown(ctx, runID, epoch, receipt, "remote_cleanup_external", "[WIP] Remote cleanup was unconfirmed. The user acknowledged external process cleanup; no verified final result. File and shell side effects were not rolled back.", "remote cleanup externally acknowledged")
}

// ResolveRemoteCleanup clears quarantine with a fenced helper receipt that the
// host already validated for this Run/nonce/epoch (engine-verified evidence).
func (e *Engine) ResolveRemoteCleanup(ctx context.Context, runID, epoch string, receipt json.RawMessage) error {
	var proof struct {
		Cleanup string `json:"cleanup"`
		Run     string `json:"run_handle"`
		Nonce   string `json:"run_nonce"`
		Epoch   uint64 `json:"epoch"`
	}
	epochText, nonce, ok := strings.Cut(epoch, ":")
	n, err := strconv.ParseUint(epochText, 10, 64)
	if !ok || err != nil || len(nonce) < 32 || json.Unmarshal(receipt, &proof) != nil || proof.Cleanup != "confirmed" || proof.Run != runID || proof.Epoch != n || proof.Nonce != nonce {
		return errors.New("cleanup receipt does not confirm this Run")
	}
	return e.clearRemoteUnknown(ctx, runID, epoch, receipt, "remote_cleanup_confirmed", "[WIP] The remote connection was lost during this Run. The remote helper later confirmed process cleanup; no verified final result was received. File and shell side effects were not rolled back.", "remote run lost; cleanup confirmed by helper receipt")
}

func (e *Engine) clearRemoteUnknown(ctx context.Context, runID, epoch string, receipt json.RawMessage, event, summary, reason string) error {
	rows, err := e.store.ListRemoteExecutions(ctx, "")
	if err != nil {
		return err
	}
	var selected *store.RemoteExecution
	for i := range rows {
		if rows[i].RunID == runID && rows[i].Epoch == epoch && (rows[i].State == "unknown" || (event == "remote_cleanup_confirmed" && rows[i].State == "cleaned" && rows[i].LocalUnsettled)) {
			selected = &rows[i]
			break
		}
	}
	if selected == nil {
		return errors.New("unknown remote execution fence no longer matches")
	}
	e.mu.Lock()
	_, live := e.jobs[selected.TaskID]
	e.mu.Unlock()
	if live {
		return errors.New("wait for local run cleanup before clearing quarantine")
	}
	h := BuildHandoff(selected.TaskID, "", "", summary, "", nil, "", "Inspect the remote workspace before continuing.", 1)
	if task, e2 := e.store.GetTask(ctx, selected.TaskID); e2 != nil {
		return e2
	} else if task != nil {
		h.SourceEmployeeID = task.AssignedEmployeeID
	}
	// Keep the durable quarantine until BOTH task and Run have settled. A crash
	// or storage failure before clearing the fence is safely retryable, never a
	// cleaned execution whose unfinished Run permanently blocks later messages.
	if err = e.finalizeQuarantined(ctx, selected.TaskID, runID, epoch, summary, reason, h); err != nil {
		return err
	}
	if selected.State != "cleaned" {
		if err = e.store.SetRemoteExecutionState(ctx, runID, epoch, "cleaned", receipt); err != nil {
			return err
		}
	}
	// Durable cleanup has committed. Audit failure must not leak a scheduler slot.
	e.releaseRemoteReservation(selected.TaskID)
	if err = e.emit(ctx, selected.TaskID, runID, event, string(receipt)); err != nil {
		return err
	}
	return nil
}

func (e *Engine) persistRemoteUnknown(ctx context.Context, t *core.Task, runID, epoch string, settled json.RawMessage) error {
	if epoch == "" {
		return errors.New("missing remote epoch for unknown execution")
	}
	err := e.store.SetRemoteExecutionState(ctx, runID, epoch, "unknown", nil)
	if err == nil && settled != nil {
		err = e.store.SaveRemoteSettled(ctx, runID, epoch, settled) // lost only means a WIP result later
	}
	raw, _ := json.Marshal(map[string]string{"state": "unknown", "cleanup": "unconfirmed", "message": "Connection lost or cleanup receipt unavailable. Reconnect does not replay this Run; authority remains quarantined."})
	err = errors.Join(err, e.emit(ctx, t.ID, runID, "remote_execution", string(raw)))
	return errors.Join(errRemoteQuarantined, piruntime.ErrCleanupUnknown, err)
}

// errRemoteQuarantined marks an attempt whose remote cleanup is unconfirmed: the
// task keeps no terminal state and its lane/slot stay reserved.
var errRemoteQuarantined = errors.New("remote execution quarantined: cleanup unconfirmed")

func (e *Engine) checkRemoteTaskTarget(ctx context.Context, t *core.Task, p *core.Project) error {
	frozen, err := e.store.TaskWorkspace(ctx, t.ID)
	if err != nil {
		return err
	}
	if frozen != nil && !frozen.SameTarget(p.Workspace) {
		return fmt.Errorf("task execution target changed; open the intended workspace in a new task")
	}
	if remoteProject(p) {
		if e.remoteAuthorityQuarantined(p.Workspace.AuthorityID) {
			return store.ErrRemoteQuarantined
		}
		return e.store.CheckRemoteAvailable(ctx, p.Workspace.AuthorityID)
	}
	return nil
}
