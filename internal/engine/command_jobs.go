package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/process"
	"botsteam/internal/runlog"
	"botsteam/internal/store"
	"botsteam/internal/verification"
)

const (
	commandBackgroundAfter = 10 * time.Second
	commandJobLimit        = 32
	CommandMaxWait         = 30 * time.Second
	CommandMaxTimeout      = 6 * time.Hour
	commandJobCleanup      = 8 * time.Second
)

var (
	ErrCommandJobUnsupported = errors.New("local Pi Bash command jobs are unavailable")
	ErrCommandJobCapacity    = errors.New("local command capacity is unavailable")
	ErrCommandNotifyDisabled = errors.New("notifyOnExit unavailable: no verified provider tool-result adapter")
)

// CommandJobResult is a tool/API receipt, not a command verdict. Running
// receipts never include an exit code; Background records whether the tool
// returned before the OS process completed.
type CommandJobResult struct {
	ModelReport  *runlog.Report `json:"-"`
	JobID        string         `json:"job_id"`
	State        string         `json:"state"`
	Background   bool           `json:"background"`
	NotifyOnExit bool           `json:"notifyOnExit"`
	Revision     int64          `json:"revision"`
	ExitCode     *int           `json:"exit_code,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	Output       string         `json:"output,omitempty"`
	Truncated    bool           `json:"truncated,omitempty"`
}

func commandJobResult(j store.CommandJob) CommandJobResult {
	state := j.State
	if state == "foreground" || state == "background" {
		state = "running"
	}
	return CommandJobResult{JobID: j.ID, State: state, Background: j.Background, NotifyOnExit: j.NotifyOnExit,
		Revision: j.Revision, ExitCode: j.ExitCode, Reason: j.Reason, Output: j.Tail.Output, Truncated: j.Tail.Truncated}
}

// CommandBash is built by the trusted Go bridge after authorization. An
// isolated launcher may be supplied ONLY when the host executor can guarantee
// this exact process tree cannot write the shared project or affect other Runs.
// argv inspection, a private cwd and an idle workspace are not proofs. The
// bundled Pi currently supplies no such launcher; its Bash stays foreground.
type CommandBash struct {
	LogRun          *runlog.Run
	Owner           store.CommandJobOwner
	TaskID          string
	RunID           string
	ToolCallID      string
	BindingRevision int64
	Root            string
	Command         string
	Timeout         time.Duration
	IsolatedCommand *exec.Cmd
}

type managedCommand struct {
	report       *runlog.Report
	logRun       *runlog.Run
	mu           sync.Mutex // serializes cancellation, detach, and finalization
	id           string
	unwatch      func() bool
	supervisor   *process.Supervisor
	background   bool
	terminal     bool
	stopReason   string
	done         chan struct{}
	result       store.CommandJob
	err          error
	verifyBefore verification.Snapshot
	verifyEv     *verification.Evidence
}

// CommandJobs owns supervisors independently of their original Run tokens.
type CommandJobs struct {
	logs            *runlog.Manager
	store           *store.Store
	hub             *CommandOutputHub
	backgroundAfter time.Duration
	mu              sync.Mutex
	live            map[string]*managedCommand
	closed          bool
}

func newCommandJobs(db *store.Store, hub *CommandOutputHub) *CommandJobs {
	return &CommandJobs{store: db, hub: hub, backgroundAfter: commandBackgroundAfter, live: make(map[string]*managedCommand)}
}

func (e *Engine) CommandJobs() *CommandJobs {
	if e == nil || e.commandHub == nil {
		return nil
	}
	h := e.commandHub
	h.jobsOnce.Do(func() { h.jobs = newCommandJobs(e.store, h) })
	return h.jobs
}

func LocalBashCommandJobsAvailable() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }

// CommandJobSessionKey follows the native root session identity. A delegate's
// access is deliberately limited to its own task, not the parent thread.
func CommandJobSessionKey(task *core.Task, project *core.Project, employeeID string) string {
	if task.ParentID != "" {
		return "member:" + task.ID
	}
	return rootSessionKey(task, project, employeeID)
}

func commandLaunchEnv() []string {
	// Do not copy runtime credentials, provider keys, opt-in startup scripts or
	// the Pi Run's environment. This is not an OS filesystem sandbox.
	keys := []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR", "TZ"}
	env := make([]string, 0, len(keys)+2)
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return append(env, "TERM=dumb", "NO_COLOR=1")
}

func (m *CommandJobs) RunBash(ctx context.Context, b CommandBash) (CommandJobResult, error) {
	if !LocalBashCommandJobsAvailable() {
		return CommandJobResult{}, ErrCommandJobUnsupported
	}
	if strings.TrimSpace(b.Command) == "" || strings.ContainsRune(b.Command, 0) || b.Root == "" || b.Timeout < 0 || b.Timeout > CommandMaxTimeout {
		return CommandJobResult{}, store.ErrCommandJobConflict
	}
	cmd := b.IsolatedCommand
	if cmd == nil {
		cmd = exec.Command("/bin/bash", "--noprofile", "--norc", "-c", b.Command)
		cmd.Dir = b.Root
	}
	state := &managedCommand{logRun: b.LogRun, id: core.NewID("cmd"), done: make(chan struct{})}
	w := &commandOutputWriter{hub: m.hub, taskID: b.TaskID, callID: b.ToolCallID}
	w.Capture = runlog.NewCommandCapture(b.Command, w.publish)
	cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = commandLaunchEnv(), nil, w, w
	if b.Owner.ProjectID != "" && b.TaskID != "" && b.RunID != "" && b.Root != "" && verification.Classify(b.Command) == "" {
		// Neither launcher pins external dependencies or tracks concurrent mutations.
		state.verifyBefore = verification.ProcessSnapshot(b.Root, "local:"+b.Owner.ProjectID+":"+b.Root, b.Command)
		state.verifyEv = &verification.Evidence{
			ID: core.NewID("ver"), ProjectID: b.Owner.ProjectID, TaskID: b.TaskID,
			// Provider call IDs can contain separators forbidden in private receipts.
			RunID: b.RunID, CommandJobID: state.id,
		}
	}

	// Register and start under the manager gate so Close cannot miss a child.
	m.mu.Lock()
	if m.closed || len(m.live) >= commandJobLimit {
		m.mu.Unlock()
		return CommandJobResult{}, ErrCommandJobCapacity
	}
	job := store.CommandJob{ID: state.id, Owner: b.Owner, TaskID: b.TaskID, RunID: b.RunID,
		ToolCallID: b.ToolCallID, BindingRevision: b.BindingRevision}
	if err := m.store.ReserveCommandJob(ctx, job); err != nil {
		m.mu.Unlock()
		return CommandJobResult{}, err
	}
	if !m.hub.beginSupervised(b.TaskID, b.ToolCallID) {
		m.mu.Unlock()
		return m.failStart(job, "output_stream_conflict")
	}
	if ctx.Err() != nil {
		m.hub.finishSupervised(b.TaskID, b.ToolCallID)
		m.mu.Unlock()
		return m.failStart(job, "cancelled_before_start")
	}
	sup, err := process.Start(cmd)
	if err != nil {
		m.hub.finishSupervised(b.TaskID, b.ToolCallID)
		m.mu.Unlock()
		return m.failStart(job, "start_failed")
	}
	state.supervisor = sup
	state.mu.Lock()
	state.unwatch = context.AfterFunc(ctx, func() { state.stop("foreground_cancelled", true) })
	state.mu.Unlock()
	// Time is absolute relative to actual launch, including any SQLite latency.
	var timeout *time.Timer
	if b.Timeout > 0 {
		timeout = time.AfterFunc(time.Until(sup.StartedAt().Add(b.Timeout)), func() { state.stop("execution_timeout", false) })
	}
	m.live[state.id] = state
	m.mu.Unlock()

	limit, cancel := context.WithTimeout(context.Background(), commandJobCleanup)
	err = m.store.StartCommandJob(limit, state.id, sup.StartedAt())
	cancel()
	if err != nil {
		state.stop("start_record_failed", false)
	}
	go m.finish(state, w, timeout, b.IsolatedCommand == nil)

	var detach <-chan time.Time
	if b.IsolatedCommand != nil && (b.Timeout == 0 || b.Timeout > m.backgroundAfter) && err == nil {
		timer := time.NewTimer(time.Until(sup.StartedAt().Add(m.backgroundAfter)))
		defer timer.Stop()
		detach = timer.C
	}
	select {
	case <-state.done:
	case <-detach:
		if receipt, ok := m.detach(state, ctx, b.Timeout); ok {
			return receipt, nil
		}
		<-state.done
	}
	result := commandJobResult(state.result)
	result.ModelReport = state.report
	return result, errors.Join(err, state.err)
}

func (m *CommandJobs) failStart(job store.CommandJob, reason string) (CommandJobResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandJobCleanup)
	defer cancel()
	result, err := m.store.FinishCommandJob(ctx, job.ID, "failed", reason, nil, store.CommandJobTail{}, false)
	return commandJobResult(result), err
}

func (m *CommandJobs) detach(s *managedCommand, ctx context.Context, timeout time.Duration) (CommandJobResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal || s.stopReason != "" || ctx.Err() != nil || (timeout > 0 && time.Since(s.supervisor.StartedAt()) >= timeout) || !s.supervisor.StillRunning() {
		return CommandJobResult{}, false
	}
	limit, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	j, err := m.store.DetachCommandJob(limit, s.id)
	if err != nil {
		return CommandJobResult{}, false
	}
	s.background = true
	s.clearForeground()
	return commandJobResult(j), true
}

// clearForeground runs with s.mu held. The background job no longer retains
// the originating request/permission context or its cancellation callback.
func (s *managedCommand) clearForeground() {
	if s.unwatch != nil {
		s.unwatch()
	}
	s.unwatch = nil
}

func (s *managedCommand) stop(reason string, foregroundOnly bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminal || s.stopReason != "" || (foregroundOnly && s.background) {
		return
	}
	// A known natural exit wins over a late stop/timeout (cleanup may still
	// be draining ordinary descendants). The durable origin fence separately
	// prevents any notification on a user interruption.
	if !s.supervisor.StillRunning() {
		return
	}
	s.stopReason = reason
	s.supervisor.RequestStop()
}

func (m *CommandJobs) finish(s *managedCommand, w *commandOutputWriter, timeout *time.Timer, notIsolated bool) {
	// Fixed-size checkpoints preserve recent redacted output across a crash;
	// idle streams do not rewrite the row and no stdout event log is created.
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	last := store.CommandJobTail{}
loop:
	for {
		select {
		case <-s.supervisor.Done():
			break loop
		case <-tick.C:
			tail := m.hub.supervisedTail(w.taskID, w.callID)
			if tail == last {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			if m.store.CheckpointCommandJob(ctx, s.id, tail) == nil {
				last = tail
			}
			cancel()
		}
	}
	if timeout != nil {
		timeout.Stop()
	}
	log := w.Finish()
	wait := s.supervisor.Wait()
	if s.supervisor.CleanupError() != nil || errors.Is(wait, exec.ErrWaitDelay) {
		log.Complete = false
	}
	if log.Truncated {
		report := s.logRun.Save(s.id, log)
		s.report = &report
	}
	tail := m.hub.supervisedTail(w.taskID, w.callID)
	s.mu.Lock()
	s.terminal = true
	s.clearForeground()
	state, why, code, natural := "failed", "exit_unconfirmed", (*int)(nil), false
	var exit *exec.ExitError
	switch {
	case s.supervisor.CleanupError() != nil || errors.Is(wait, exec.ErrWaitDelay):
		state, why = "unknown", "cleanup_unconfirmed"
	case s.stopReason == "execution_timeout" || s.stopReason == "start_record_failed":
		why = s.stopReason
	case s.stopReason != "":
		state, why = "stopped", s.stopReason
	case wait == nil:
		n := 0
		state, why, code, natural = "exited", "", &n, true
	case errors.As(wait, &exit) && exit.ExitCode() >= 0:
		n := exit.ExitCode()
		why, code, natural = "nonzero_exit", &n, true
	}
	if notIsolated && s.supervisor.ExecutionEndedAt().Sub(s.supervisor.StartedAt()) >= m.backgroundAfter && (why == "" || why == "nonzero_exit") {
		why = "write_isolation_unverified"
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandJobCleanup)
	defer cancel()
	s.result, s.err = m.store.FinishCommandJob(ctx, s.id, state, why, code, tail, natural)
	if s.verifyEv != nil {
		ev := *s.verifyEv
		ev.StartedAt = s.supervisor.StartedAt().UTC()
		ev.FinishedAt = s.supervisor.ExecutionEndedAt().UTC()
		if ev.FinishedAt.Before(ev.StartedAt) {
			ev.FinishedAt = time.Now().UTC()
		}
		ev.ExitCode = code
		ev.CleanupConfirmed = s.supervisor.CleanupError() == nil && !errors.Is(wait, exec.ErrWaitDelay) && natural
		ev = verification.Finalize(ev, s.verifyBefore, verification.Snapshot{})
		_ = m.store.SaveVerificationEvidence(ctx, ev)
	}
	m.hub.finishSupervised(w.taskID, w.callID)
	close(s.done)
	s.mu.Unlock()
	m.mu.Lock()
	delete(m.live, s.id)
	m.mu.Unlock()
}

func (m *CommandJobs) liveCommand(id string) *managedCommand {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live[id]
}

func (m *CommandJobs) Wait(ctx context.Context, id string, owner store.CommandJobOwner, timeout time.Duration) (CommandJobResult, error) {
	if timeout < 0 || timeout > CommandMaxWait {
		return CommandJobResult{}, store.ErrCommandJobConflict
	}
	j, err := m.store.CommandJob(ctx, id, owner)
	if err != nil {
		return CommandJobResult{}, err
	}
	if s := m.liveCommand(id); s != nil && timeout > 0 && (j.State == "foreground" || j.State == "background") {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return CommandJobResult{}, ctx.Err()
		case <-s.done:
			return commandJobResult(s.result), s.err
		case <-timer.C:
		}
		j, err = m.store.CommandJob(ctx, id, owner)
	}
	if (j.State == "foreground" || j.State == "background") && err == nil {
		if snap, ok := m.hub.Snapshot(j.TaskID, j.ToolCallID); ok && !snap.Done {
			j.Tail = m.hub.supervisedTail(j.TaskID, j.ToolCallID)
		}
	}
	return commandJobResult(j), err
}

func (m *CommandJobs) Stop(ctx context.Context, id string, owner store.CommandJobOwner) (CommandJobResult, error) {
	j, err := m.store.CommandJob(ctx, id, owner)
	if err != nil || (j.State != "foreground" && j.State != "background") {
		return commandJobResult(j), err
	}
	s := m.liveCommand(id)
	if s == nil {
		return m.Wait(ctx, id, owner, 0) // concurrent completion or startup recovery
	}
	s.stop("user_stop", false)
	observe, cancel := context.WithTimeout(ctx, commandJobCleanup)
	defer cancel()
	select {
	case <-s.done:
		return commandJobResult(s.result), s.err
	case <-observe.Done():
		return CommandJobResult{}, errors.Join(process.ErrCleanupUnknown, observe.Err())
	}
}

func (m *CommandJobs) SetNotifyOnExit(ctx context.Context, id string, owner store.CommandJobOwner, revision int64, enabled bool) (CommandJobResult, error) {
	if enabled {
		if _, err := m.store.CommandJob(ctx, id, owner); err != nil {
			return CommandJobResult{}, err
		}
		return CommandJobResult{}, ErrCommandNotifyDisabled
	}
	j, err := m.store.CompareSetCommandJobNotify(ctx, id, owner, revision, false)
	return commandJobResult(j), err
}

// Close is a host shutdown hook. It never leaves an admitted supervisor
// unaccounted for or restarts a recovered job.
func (m *CommandJobs) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	logs := m.logs
	all := make([]*managedCommand, 0, len(m.live))
	for _, s := range m.live {
		all = append(all, s)
	}
	m.mu.Unlock()
	for _, s := range all {
		s.stop("host_shutdown", false)
	}
	var err error
	for _, s := range all {
		select {
		case <-ctx.Done():
			return errors.Join(err, process.ErrCleanupUnknown, ctx.Err())
		case <-s.done:
			err = errors.Join(err, s.err)
			if s.result.State == "unknown" {
				err = errors.Join(err, process.ErrCleanupUnknown)
			}
		}
	}
	if logs != nil {
		err = errors.Join(err, logs.Close())
	}
	return err
}
