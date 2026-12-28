package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

// ReviewProbe runs visit synchronously under the host workspace publication fence.
// A missing or unavailable fence cannot authorize skipping a review.
type ReviewProbe func(ctx context.Context, task *core.Task, root string, visit func() error) error

type Options struct {
	SideChat          *SideChatHost
	OnRunCleanup      func(runID string)
	ReviewProbe       ReviewProbe
	ReviewChecks      bool // opt-in trusted, built-in read-only checks
	Worktrees         *worktree.Manager
	PrepareManagedRun ManagedRunSetup
	PreviewActive     func(string, int64) bool
	MaxConcurrentRuns int
	LoopResetLimit    time.Duration // zero defaults to 6h; negative disables automatic reset waits
	PiPath            string
	AgentDir          string // read-only template; each Pi client owns a private snapshot
	PrepareRun        func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error)
	ACPTransport      func(rewrite func(string) string) piruntime.TransportFactory // Antigravity Bots over ACP (acp.go); nil disables
	// ACPRotateAccount switches, if the user enabled it, from the Antigravity
	// account the stopped session (Pi SessionDir/SessionID) used to the next
	// signed-in one this task has not tried.
	ACPRotateAccount  func(sessionDir, sessionID string, tried []string) (fromID, from, to string, err error)
	ACPBrowserMode    func() string // panel, headless, or none
	ACPLocalAdmission func() error  // host account policy; does not start or probe the CLI
	SSHMCPAvailable   func() bool   // Probe the current managed ACP runtime at admission and execution.
	CleanupTimeout    time.Duration // starts on cleanup, never at prompt submission
	// SessionDir (private, 0700) persists Leader team-turn sessions across yields so
	// the resumed Leader keeps its history and cached prefix. Empty = ephemeral.
	SessionDir      string
	RemoteWorkspace RemoteWorkspaceOpener
	MemorySemantic  *MemorySemantic // nil: no encoder or embedding network traffic
}

var ErrProjectStopping = errors.New("project dispatch is fenced while stopping")
var ErrClosed = errors.New("engine is closing")
var errYield = errors.New("coordinator yielded execution to delegated members")

type job struct {
	submittedAt                     time.Time
	parentID                        string
	steerWake                       chan struct{}
	persist                         persistState
	planning                        int
	revisionInput                   string
	approved                        bool
	barrier                         *planBarrier
	timings                         *phaseClock
	executionID                     string
	target                          *core.ExecutionTarget
	taskID, projectID               string
	admitted                        *core.Employee // model snapshot at dispatch, retained across waits/yields
	ctx                             context.Context
	cancel                          context.CancelFunc
	done                            chan struct{}
	yield                           chan struct{}
	err                             error
	runID, phase                    string
	runProvider                     string // effective provider (chat override/fallback); guarded by Engine.mu
	loopReset                       *loopResetWait
	loopSubmitted                   int            // ordinary Loop prompts sent across attempts; owned by execute
	checklistRechecked              bool           // once per job, including delegation yields and model switches
	questionsClosed                 bool           // guarded by Engine.mu; closed before attempt teardown
	loopAdmission                   *loopAdmission // interval's non-blocking first execution reservation
	stuck                           *StuckDetector // active Pi attempt; guarded by Engine.mu
	steerMu                         sync.Mutex     // fences RPC sends against attempt teardown
	steerWorker                     bool           // guarded by Engine.mu
	steerBlocked                    bool           // guarded by Engine.mu
	steerBlockedID, steerBlockedRun string         // uncertain RPC; guarded by Engine.mu
	memory                          *memoryState   // reference checkpoints; guarded by Engine.mu
	missingRoot                     string         // unavailable local project folder for the current attempt
	childrenSettled                 bool           // waitChildren saw every child settled; guarded by Engine.mu
	fallback                        *modelFallback // this execution's one switch to the Bot's fallback model
	acpRotation                     *acpRotation   // latest automatic Antigravity account switch
	acpTried                        []string       // Antigravity accounts this task already left
}
type Engine struct {
	thresholdTimeout       time.Duration // zero uses the production compaction RPC deadline
	performance            performanceWindow
	runFences              sync.Map                              // run ID -> *runEventFence
	taskWaiters            map[string]map[chan struct{}]struct{} // guarded by mu
	execution              executionLeases
	store                  *store.Store
	opts                   Options
	sem                    chan struct{}
	slots                  *slotScheduler
	mu                     sync.Mutex
	jobs                   map[string]*job // registered before dispatch, including queued tasks
	activeRuns             map[string]*piruntime.Client
	compactions            map[string]*chatCompaction // chat-scoped maintenance, guarded by mu
	sideChats              map[string]*sideChatEntry  // live requests and short-lived receipts, guarded by mu
	stopping               map[string]bool
	roots                  map[string]*rootLease
	remoteReservations     map[string]func() // unknown executions retain slots until verified cleanup
	remoteUnknownAuthority map[string]string // task -> fenced authority, including failed persistence
	changed                chan struct{}
	closed                 bool
	closeDone              chan struct{}
	closeErr               error
	initErr                error
	subMu                  sync.RWMutex
	subscribers            map[chan core.Event]struct{}
	baselines              sync.Map // runID -> piruntime.TokenCounts of a continued session at run start
	usageUncertain         sync.Map // continued runs whose usage baseline could not be read

	workerSessions sync.Map                    // shared member-session directory -> exclusive task ID
	cacheWindows   *cacheWindows               // learned per-model window in which a continued session stays cached
	idleCompact    *idleCompactionState        // opt-in idle compaction before prompt cache expiry
	commandHub     *CommandOutputHub           // bounded live stdout/stderr buffer bypassing SQLite
	prefixStagger  *prefixStagger              // cold-start single-flight coordination for concurrent sibling shards
	questions      map[string]*pendingQuestion // live Run-bound user decisions; guarded by mu
	loopStop       chan struct{}
	loopDone       chan struct{}
}

func NewEngine(s *store.Store, opts Options) *Engine {
	if opts.MaxConcurrentRuns <= 0 {
		opts.MaxConcurrentRuns = 2
	}
	if opts.PiPath == "" {
		opts.PiPath = piruntime.ResolvePiPath()
	}
	if opts.CleanupTimeout <= 0 {
		opts.CleanupTimeout = 10 * time.Second
	}
	e := &Engine{store: s, opts: opts, sem: make(chan struct{}, opts.MaxConcurrentRuns), slots: newSlotScheduler(opts.MaxConcurrentRuns), jobs: map[string]*job{}, activeRuns: map[string]*piruntime.Client{}, stopping: map[string]bool{}, roots: map[string]*rootLease{}, changed: make(chan struct{}), subscribers: map[chan core.Event]struct{}{}}
	e.remoteReservations = map[string]func(){}
	e.cacheWindows = newCacheWindows(opts.SessionDir)
	e.idleCompact = newIdleCompactionState(opts.SessionDir)
	e.commandHub = newCommandOutputHub()
	e.prefixStagger = newPrefixStagger()
	e.loopStop, e.loopDone = make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), opts.CleanupTimeout)
	defer cancel()
	e.initErr = s.RecoverInterruptedRuns(ctx)
	if e.initErr == nil {
		e.initErr = s.FailRecoveredSteers(ctx)
	}
	if e.initErr == nil {
		e.initErr = e.restoreRemoteReservations(ctx)
	}
	if e.initErr == nil {
		e.pruneSessions(ctx)
	}
	if e.initErr == nil {
		e.initErr = errors.Join(s.RecoverCommandJobs(ctx), s.RebaseLoopSchedules(ctx, time.Now().UTC()))
	}
	if opts.Worktrees != nil && e.initErr == nil {
		e.execution.owner = core.NewID("engine")
		e.execution.held = map[string]core.ExecutionBinding{}
		if err := e.reconcileExecutions(context.Background()); err != nil {
			e.execution.recoveryErr = err
		}
		e.execution.done = make(chan struct{})
		go e.executionHeartbeat()
	}
	go e.loopScheduler()
	return e
}
func (e *Engine) signalLocked() { close(e.changed); e.changed = make(chan struct{}) }
func (e *Engine) newJobLocked(parent context.Context, t *core.Task) *job {
	ctx, cancel := context.WithCancel(parent)
	j := &job{submittedAt: time.Now(), parentID: t.ParentID, steerWake: make(chan struct{}, 1), taskID: t.ID, projectID: t.ProjectID, ctx: ctx, cancel: cancel, done: make(chan struct{}), yield: make(chan struct{}, 1)}
	if t.Persist {
		j.persist.wake = make(chan struct{}, 1)
	}
	e.jobs[t.ID] = j
	e.notifyTaskLocked(t.ID, t.ParentID)
	return j
}
func (e *Engine) run(j *job) {
	err := e.execute(j)
	cleanup, stop := e.cleanupContext()
	if j.timings != nil {
		sample := j.timings.snapshot(time.Now())
		sample.Complete = j.ctx.Err() == nil && len(sample.Prompts) > 0 && !errors.Is(err, errRemoteQuarantined)
		_ = e.store.SavePhases(cleanup, j.taskID, sample)
	}
	err = errors.Join(err, e.failOutstandingSteers(cleanup, j.taskID))
	if j.executionID != "" {
		e.releaseIdleExecution(cleanup, j.executionID)
	}
	stop()
	e.releaseLoopAdmission(j)
	e.mu.Lock()
	if j.planning > 0 && !errors.Is(err, errRemoteQuarantined) {
		ctx, cancel := e.cleanupContext()
		if j.ctx.Err() != nil {
			_ = e.store.FinalizeTask(ctx, j.taskID, "", core.TaskCancelled, core.RunAborted, "Planning cancelled", "cancelled", nil)
		} else {
			if err == nil {
				err = e.store.AwaitPlan(ctx, j.taskID, j.runID, j.planning)
			}
			if err == nil {
				e.publishPlanEvents(j.taskID, j.planning)
			} else {
				_ = e.store.FinalizeTask(ctx, j.taskID, "", core.TaskFailed, core.RunFailed, "Plan confirmation unavailable", err.Error(), nil)
			}
		}
		cancel()
	}
	j.err = err
	delete(e.jobs, j.taskID)
	e.notifyTaskLocked(j.taskID, j.parentID)
	delete(e.activeRuns, j.taskID)
	j.cancel()
	close(j.done)
	e.signalLocked()
	e.mu.Unlock()
}

func (e *Engine) cleanupContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), e.opts.CleanupTimeout)
}
func (e *Engine) ActiveCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := len(e.activeRuns)
	for id := range e.remoteReservations {
		if e.activeRuns[id] == nil {
			n++
		}
	}
	return n
}
func (e *Engine) schedulerLocked() *slotScheduler {
	if e.slots == nil {
		limit := cap(e.sem)
		if limit <= 0 {
			limit = 2
		}
		e.slots = newSlotScheduler(limit)
	}
	return e.slots
}

func (e *Engine) scheduler() *slotScheduler {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.schedulerLocked()
}

func (e *Engine) ConcurrencyLimit() int { return e.scheduler().stats().Limit }

func (e *Engine) SchedulerStats() SchedulerStats { return e.scheduler().stats() }

// RuntimeActivity distinguishes live local work from reserved cleanup fences.
// ActiveCount remains the scheduler reservation count for existing callers.
func (e *Engine) RuntimeActivity() (runs, jobs, cleanup int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.activeRuns), len(e.jobs) + len(e.compactions), len(e.remoteReservations)
}

func (e *Engine) AgentDir() string { return e.opts.AgentDir }

// Close fences all dispatch immediately, then drains process cleanup before closing SQLite.
// If ctx expires, cleanup continues and a later Close can await the same closeDone.
func (e *Engine) Close(ctx context.Context) error {
	e.mu.Lock()
	if e.closeDone == nil {
		e.closed = true
		close(e.loopStop)
		e.closeDone = make(chan struct{})
		jobs := make([]*job, 0, len(e.jobs))
		for _, j := range e.jobs {
			j.cancel()
			jobs = append(jobs, j)
		}
		var sideChats []*sideChatEntry
		for _, r := range e.sideChats {
			if r.done != nil {
				r.cancel()
				sideChats = append(sideChats, r)
			}
		}
		compactions := make([]*chatCompaction, 0, len(e.compactions))
		for _, c := range e.compactions {
			c.cancel()
			compactions = append(compactions, c)
		}
		go func() {
			if e.execution.done != nil {
				<-e.execution.done
			}
			<-e.loopDone // no scheduler may touch SQLite after it closes
			err := e.drain(context.Background(), jobs)
			for _, c := range compactions {
				<-c.done // includes Pi teardown and host cleanup
				if errors.Is(c.err, piruntime.ErrCleanupUnknown) {
					err = errors.Join(err, c.err)
				}
			}
			for _, r := range sideChats {
				<-r.done
				if r.receipt.State == "unknown" {
					err = errors.Join(err, piruntime.ErrCleanupUnknown)
				}
			}
			err = errors.Join(err, e.CommandJobs().Close(context.Background()), e.store.Close())
			e.mu.Lock()
			e.closeErr = err
			close(e.closeDone)
			e.mu.Unlock()
		}()
	}
	done := e.closeDone
	e.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.closeErr
	}
}

// decodeArgs disallows unknown fields so scripts/paths/owner overrides fail closed.
func decodeArgs(raw json.RawMessage, v any) error {
	if len(raw) > 32*1024 {
		return errors.New("tool arguments exceed 32KB")
	}
	return decodeToolObject(raw, v)
}
func decodeToolObject(raw json.RawMessage, v any) error {
	if !strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		return errors.New("tool arguments must be an object")
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// Subscribe before reading state. A buffered signal covers mutations during
// the read; each consumer must recheck its predicate after receiving it.
func (e *Engine) watchTasksLocked(ids ...string) (<-chan struct{}, func()) {
	if e.taskWaiters == nil {
		e.taskWaiters = make(map[string]map[chan struct{}]struct{})
	}
	ch := make(chan struct{}, 1)
	ids = slices.Clone(ids)
	for _, id := range ids {
		if id == "" {
			continue
		}
		if e.taskWaiters[id] == nil {
			e.taskWaiters[id] = make(map[chan struct{}]struct{})
		}
		e.taskWaiters[id][ch] = struct{}{}
	}
	return ch, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, id := range ids {
			delete(e.taskWaiters[id], ch)
			if len(e.taskWaiters[id]) == 0 {
				delete(e.taskWaiters, id)
			}
		}
	}
}
func (e *Engine) notifyTaskLocked(ids ...string) {
	for _, id := range ids {
		for ch := range e.taskWaiters[id] {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}
