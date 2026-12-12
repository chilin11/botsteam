package engine

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/safefile"
	"botsteam/internal/store"
)

const forkSeedName = ".fork-seed-v1"

// emitForkableAssistantEnd replaces the normal assistant-message-end emitter
// at the Pi message_end boundary. It deliberately does not inspect live files:
// Pi emits the final message before appending the SessionManager entry.
func (e *Engine) emitForkableAssistantEnd(ctx context.Context, client *piruntime.Client, taskID, runID string, index int, raw []byte) error {
	payload, _ := json.Marshal(map[string]int{"index": index})
	witness, ok := client.ForkWitness(e.opts.SessionDir, raw)
	if !ok {
		return e.emit(ctx, taskID, runID, "assistant_message_end", string(payload))
	}
	ev, err := e.store.RecordForkAssistantEnd(ctx, taskID, runID, string(payload), store.ForkAnchor{Directory: witness.Directory, SessionID: witness.SessionID, Digest: witness.Digest})
	if err != nil {
		return err
	}
	e.subMu.RLock()
	defer e.subMu.RUnlock()
	for ch := range e.subscribers {
		select {
		case ch <- *ev:
		default:
		}
	}
	return nil
}

// ForkConversation shares the existing admission/cleanup mutex with submit,
// delete, stop and compaction. The store rechecks ownership and durable state
// in the publication transaction, after the exact native seed is prepared.
func (e *Engine) ForkConversation(ctx context.Context, taskID string, eventID int64, requestID string) (*store.ForkResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.initErr != nil {
		return nil, e.initErr
	}
	c, previous, err := e.store.InspectFork(ctx, taskID, eventID, requestID)
	if err != nil || previous != nil {
		return previous, err
	}
	if e.privateMemoryEpoch(ctx, c.Task.ProjectID) != 0 {
		return nil, store.ErrForkContext
	}
	if e.fencedLocked(c.Task.ProjectID, c.Task.ConversationID) || e.chatCompactingLocked(&c.Task) {
		return nil, store.ErrForkBusy
	}
	for _, id := range c.Tasks {
		if e.jobs[id] != nil || e.activeRuns[id] != nil || e.compactions[id] != nil || e.remoteReservations[id] != nil {
			return nil, store.ErrForkBusy
		}
	}
	if e.opts.SessionDir == "" {
		return nil, store.ErrForkContext
	}
	id, sessionID := core.NewID("conv"), core.NewID("bt")
	w := c.Anchor
	if !safeSessionName(w.Directory) || !safeSessionName(w.SessionID) {
		return nil, store.ErrForkContext
	}
	seed, err := piruntime.BuildForkSeed(ctx, e.opts.SessionDir, piruntime.ForkWitness{Directory: w.Directory, SessionID: w.SessionID, Digest: w.Digest, EntryID: w.EntryID}, sessionID)
	if err != nil {
		if errors.Is(err, piruntime.ErrForkHistory) {
			return nil, store.ErrForkContext
		}
		return nil, err
	}
	project, err := e.store.GetProject(ctx, c.Task.ProjectID)
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, store.ErrForkNotFound
	}
	key := forkThreadKey(id, c.Task.AssignedEmployeeID, remoteProject(project))
	dir := filepath.Join(e.opts.SessionDir, key)
	digest, err := prepareForkFiles(dir, sessionID, id, seed.JSONL)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(dir)
		}
	}()
	out, err := e.store.CommitFork(ctx, store.ForkCommit{SourceTaskID: taskID, RequestID: requestID, ConversationID: id, EventID: eventID, SourceAnchor: w, EntryID: seed.EntryID, SeedDirectory: key, SeedSessionID: sessionID, SeedSHA256: digest, Body: seed.Body, Model: &seed.Model})
	if err != nil {
		return nil, err
	}
	if out.ConversationID == id {
		committed = true
		e.signalLocked()
	}
	return out, nil
}

func prepareForkFiles(dir, sessionID, conversationID string, seed []byte) (string, error) {
	if err := safefile.CreatePrivateNamedDir(dir); err != nil {
		return "", err
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(dir)
		}
	}()
	if err := writeForkFile(filepath.Join(dir, forkSeedName), seed, 0400); err != nil {
		return "", err
	}
	if err := writeForkFile(filepath.Join(dir, "history_"+sessionID+".jsonl"), seed, 0600); err != nil {
		return "", err
	}
	// An independent empty checkpoint forces a normal new turn with current
	// rules and model settings, not a continuation of the old source task.
	if err := (sessionPlan{dir: dir, id: sessionID}).writeMarker(sessionMarker{TaskID: "forkseed-" + conversationID}); err != nil {
		return "", err
	}
	sum := sha256.Sum256(seed)
	success = true
	return hex.EncodeToString(sum[:]), nil
}

func writeForkFile(name string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	return err
}

// isForkTask is also used by admission for directoryless projects. A branch
// uses the normal conversation-scoped project channel internally even if its
// owning project is directoryless. The owner and direct mode remain required.
func (e *Engine) isForkTask(ctx context.Context, t *core.Task) (bool, error) {
	ref, err := e.store.ForkSeed(ctx, t.ProjectID, t.ConversationID)
	if ref == nil || err != nil {
		return false, err
	}
	if t.ParentID != "" || t.Kind != "" || t.Mode != core.ModeDirect || t.Channel != core.ChannelProject || t.AssignedEmployeeID != ref.EmployeeID || t.Loop != nil || t.ReadOnly {
		return false, store.ErrForkNotSingle
	}
	return true, nil
}

// validateForkPlan is the lifecycle backstop before prompt construction. Never
// silently replace a missing native branch with a fresh session or ACP recap.
func (e *Engine) validateForkPlan(ctx context.Context, t *core.Task, emp *core.Employee, p sessionPlan) error {
	fork, err := e.isForkTask(ctx, t)
	if err != nil || !fork {
		return err
	}
	ref, err := e.store.ForkSeed(ctx, t.ProjectID, t.ConversationID)
	if err != nil {
		return err
	}
	if ref == nil || emp == nil || emp.IsACPEmployee() || p.taskScope || p.kind != sessionNewTurn && p.kind != sessionDelegated || p.file == "" || p.id != ref.SessionID || filepath.Base(p.dir) != ref.Directory || filepath.Dir(p.file) != p.dir {
		return store.ErrForkContext
	}
	if strings.HasPrefix(p.marker.TaskID, "forkseed-") {
		// The first use must be the exact immutable seed. If Pi already modified
		// the copy without a settled checkpoint (e.g. crash), do not replay it.
		seedFile := filepath.Join(p.dir, forkSeedName)
		digest, err := forkFileDigest(seedFile, false)
		if err != nil || digest != ref.SHA256 {
			return store.ErrForkContext
		}
		// A previous attempt can legitimately have rebound only the working
		// copy's cwd before it ever reached a provider.
		seedDigest, err := forkFileDigest(seedFile, true)
		if err != nil {
			return store.ErrForkContext
		}
		digest, err = forkFileDigest(p.file, true)
		if err != nil || digest != seedDigest {
			return store.ErrForkContext
		}
	}
	return nil
}

func forkFileDigest(name string, omitCWD bool) (string, error) {
	before, err := os.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() > 64<<20 {
		return "", store.ErrForkContext
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !os.SameFile(before, stat) {
		return "", store.ErrForkContext
	}
	h := sha256.New()
	var source io.Reader = f
	var headerBytes int64
	if omitCWD {
		r := bufio.NewReaderSize(f, 64<<10)
		line, err := r.ReadSlice('\n')
		var header map[string]json.RawMessage
		if err != nil || json.Unmarshal(line, &header) != nil || header == nil {
			return "", store.ErrForkContext
		}
		delete(header, "cwd")
		encoded, _ := json.Marshal(header)
		h.Write(append(encoded, '\n'))
		source, headerBytes = r, int64(len(line))
	}
	n, err := io.Copy(h, io.LimitReader(source, 64<<20+1))
	if err != nil || n+headerBytes != stat.Size() {
		return "", store.ErrForkContext
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// configureForkSession selects the exact, branch-owned file rather than Pi's
// CWD-scoped ID lookup. Rebind only this copy's header to the actual CWD; the
// source session and the immutable branch seed are not opened for writing.
func (e *Engine) configureForkSession(ctx context.Context, t *core.Task, p sessionPlan, c *piruntime.Config) error {
	fork, err := e.isForkTask(ctx, t)
	if err != nil || !fork {
		return err
	}
	if p.file == "" || c.WorkDir == "" {
		return store.ErrForkContext
	}
	c.SessionFile = p.file
	return rebaseDirectorylessSession(p.file, c.WorkDir)
}

func (e *Engine) admitDirectoryless(ctx context.Context, p *core.Project, channel string, mode core.ExecutionMode, owner, conversation string) bool {
	if mode == core.ModeLeader || owner != p.DefaultEmployeeID {
		return false
	}
	if channel == core.ChannelDirect {
		return conversation == ""
	}
	ok, err := e.isForkTask(ctx, &core.Task{ProjectID: p.ID, ConversationID: conversation, AssignedEmployeeID: owner, Mode: core.ModeDirect, Channel: channel})
	return err == nil && ok
}
