package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"botsteam/internal/worktree"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// ReviewProbe runs visit synchronously under the host workspace publication fence.
// A missing or unavailable fence cannot authorize skipping a review.
type ReviewProbe func(ctx context.Context, task *core.Task, root string, visit func() error) error

type Options struct {
	OnRunCleanup      func(runID string)
	ReviewProbe       ReviewProbe
	ReviewChecks      bool // opt-in trusted, built-in read-only checks
	Worktrees         *worktree.Manager
	PrepareManagedRun ManagedRunSetup
	PreviewActive     func(string, int64) bool
	MaxConcurrentRuns int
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
	runProvider                     string         // effective provider (chat override/fallback); guarded by Engine.mu
	loopSubmitted                   int            // ordinary Loop prompts sent across attempts; owned by execute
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

type SubmitTaskRequest struct {
	Persist              bool                        `json:"persist,omitempty"`
	PlanFirst            bool                        `json:"plan_first,omitempty"`
	Workflow             json.RawMessage             `json:"workflow,omitempty"`
	WorkflowID           json.RawMessage             `json:"workflow_id,omitempty"`
	WorkspaceExpectation *store.ExecutionExpectation `json:"workspace_expectation,omitempty"`
	ProjectID            string                      `json:"project_id"`
	Title                string                      `json:"title"`
	Description          string                      `json:"description"`
	Channel              string                      `json:"channel,omitempty"`
	Mode                 core.ExecutionMode          `json:"mode,omitempty"`
	AssignedEmployeeID   string                      `json:"assigned_employee_id,omitempty"`
	ParentTaskID         string                      `json:"parent_task_id,omitempty"`
	ConversationID       string                      `json:"conversation_id,omitempty"` // project chat thread; empty uses the latest
	Loop                 *core.LoopConfig            `json:"loop,omitempty"`
	AttachmentIDs        []string                    `json:"attachment_ids,omitempty"`
	ClientSubmissionID   string                      `json:"client_submission_id,omitempty"` // optional 128-bit phone receipt
}

// stopKey scopes a team-stop fence: a whole project, or one conversation in it.
func stopKey(projectID, conversationID string) string {
	if conversationID == "" {
		return projectID
	}
	return projectID + "\x00" + conversationID
}

// fencedLocked reports whether a project-wide or this conversation's stop is draining.
func (e *Engine) fencedLocked(projectID, conversationID string) bool {
	return e.stopping[projectID] || (conversationID != "" && e.stopping[stopKey(projectID, conversationID)])
}

func (e *Engine) SubmitTask(ctx context.Context, req SubmitTaskRequest) (*core.Task, error) {
	return e.submit(ctx, req, false)
}
func (e *Engine) submit(ctx context.Context, req SubmitTaskRequest, insideFence bool) (*core.Task, error) {
	submittedAt := time.Now()
	if strings.TrimSpace(req.ProjectID) == "" || strings.TrimSpace(req.Title) == "" {
		return nil, errors.New("project_id and title required")
	}
	if req.Persist && (req.Loop != nil || len(req.Workflow) != 0 || len(req.WorkflowID) != 0) {
		return nil, errors.New("Persist is only available for chat tasks, not Loops or workflows")
	}
	if req.PlanFirst {
		if req.Loop != nil || len(req.Workflow) != 0 || len(req.WorkflowID) != 0 {
			return nil, errPlanMode
		}
		if req.ParentTaskID != "" || req.Mode == core.ModeDirect || req.Channel == core.ChannelDirect {
			return nil, errPlanTeam
		}
	}
	if req.ParentTaskID != "" {
		return nil, errors.New("children must be created by the active coordinator via delegation")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.initErr != nil {
		return nil, fmt.Errorf("engine recovery: %w", e.initErr)
	}
	if e.fencedLocked(req.ProjectID, req.ConversationID) && !insideFence {
		return nil, ErrProjectStopping
	}
	p, err := e.store.GetProject(ctx, req.ProjectID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("project %s not found", req.ProjectID)
	}
	channel := req.Channel
	if channel == "" {
		channel = core.ChannelProject
	}
	if channel != core.ChannelProject && channel != core.ChannelDirect {
		return nil, errors.New("invalid conversation channel")
	}
	if req.PlanFirst && core.IsDirectorylessProject(p) {
		return nil, errPlanTeam
	}
	if core.IsDirectorylessProject(p) && !e.admitDirectoryless(ctx, p, channel, req.Mode, req.AssignedEmployeeID, req.ConversationID) {
		return nil, errors.New("directoryless chat requires its selected Bot in the direct channel and direct mode")
	}
	mode := req.Mode
	if channel == core.ChannelDirect {
		if mode == core.ModeLeader || req.AssignedEmployeeID == "" {
			return nil, errors.New("direct conversation requires a selected Bot in direct mode")
		}
		mode = core.ModeDirect
	}
	if mode == "" {
		if req.AssignedEmployeeID != "" && req.AssignedEmployeeID != p.LeaderEmployeeID {
			mode = core.ModeDirect
		} else {
			mode = p.Mode
		}
	}
	id := req.AssignedEmployeeID
	if id == "" {
		if mode == core.ModeLeader {
			id = p.LeaderEmployeeID
		} else {
			id = p.DefaultEmployeeID
		}
	}
	if req.PlanFirst {
		if mode != core.ModeLeader || id != p.LeaderEmployeeID {
			return nil, errPlanTeam
		}
		if err = e.planAdmission(ctx, p, id, req); err != nil {
			return nil, err
		}
	}
	if err = e.executionAdmission(ctx, p, req, id, channel); err != nil {
		return nil, err
	}
	emp, err := e.submitEmployee(ctx, id, mode, req.Loop != nil, remoteProject(p)) // acp.go
	if err != nil {
		return nil, err
	}
	if mode == core.ModeLeader && (emp.Role != "leader" || emp.ID != p.LeaderEmployeeID) {
		return nil, errors.New("team mode requires the project's configured coordinator")
	}
	if req.Loop, err = e.freezeLoop(ctx, req, mode, channel, emp, false); err != nil {
		return nil, err
	}
	taskID := core.NewID("task")
	if req.ClientSubmissionID != "" {
		if len(req.ClientSubmissionID) != 32 || strings.ToLower(req.ClientSubmissionID) != req.ClientSubmissionID {
			return nil, errors.New("invalid client submission ID")
		}
		if _, err := hex.DecodeString(req.ClientSubmissionID); err != nil {
			return nil, errors.New("invalid client submission ID")
		}
		// CreateDispatchTasks uses a plain INSERT in a transaction. A collision cannot
		// replace a task, bind attachments twice, or reach dispatch.
		taskID = "task_mobile_" + req.ClientSubmissionID
	}
	t := &core.Task{Persist: req.Persist, PlanFirst: req.PlanFirst, ID: taskID, ProjectID: p.ID, Title: req.Title, Description: req.Description, AssignedEmployeeID: id, Mode: mode, Channel: channel, ConversationID: req.ConversationID, Status: core.TaskPending, Loop: req.Loop}
	t.AttachmentIDs = append([]string(nil), req.AttachmentIDs...)
	if e.chatCompactingLocked(t) {
		return nil, ErrContextBusy
	}
	if err = e.store.CreateDispatchTasks(store.WithExecutionAdmission(ctx, req.WorkspaceExpectation, !e.ManagedExecutionAvailable()), []*core.Task{t}, ""); err != nil {
		return nil, err
	}
	if err = e.emit(ctx, t.ID, "", "task_created", t.Title); err != nil {
		cleanup, cancel := e.cleanupContext()
		defer cancel()
		return nil, errors.Join(err, e.store.FinalizeTask(cleanup, t.ID, "", core.TaskFailed, core.RunFailed, "Task creation audit failed", err.Error(), nil))
	}
	j := e.newJobLocked(acpRootContext(ctx, t, p), t)
	j.submittedAt = submittedAt
	if t.PlanFirst {
		j.planning = 1
	}
	j.admitted = emp
	go e.run(j)
	return t, nil
}
func (e *Engine) DelegateSubtask(ctx context.Context, parentTaskID, assignedBotID, title, description string, upstreamHandoff *core.HandoffContract, dependencyTaskIDs ...string) (*core.Task, error) {
	return e.delegateSubtask(ctx, parentTaskID, assignedBotID, title, description, upstreamHandoff, nil, dependencyTaskIDs...)
}

func (e *Engine) delegateSubtask(ctx context.Context, parentTaskID, assignedBotID, title, description string, upstreamHandoff *core.HandoffContract, assessment *WorkAssessment, dependencyTaskIDs ...string) (*core.Task, error) {
	return e.delegateSubtaskMode(ctx, parentTaskID, assignedBotID, title, description, upstreamHandoff, assessment, false, dependencyTaskIDs...)
}

func (e *Engine) delegateSubtaskMode(ctx context.Context, parentTaskID, assignedBotID, title, description string, upstreamHandoff *core.HandoffContract, assessment *WorkAssessment, readOnly bool, dependencyTaskIDs ...string) (*core.Task, error) {
	submittedAt := time.Now()
	if err := assessment.validate(); err != nil {
		return nil, err
	}
	if err := validateReadOnly(readOnly, assessment); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrClosed
	}
	if e.initErr != nil {
		return nil, e.initErr
	}
	parent, err := e.store.GetTask(ctx, parentTaskID)
	if err != nil {
		return nil, err
	}
	if parent == nil {
		return nil, fmt.Errorf("parent task %s not found", parentTaskID)
	}
	if err := e.dispatchAllowed(ctx, parent.ID, assessment); err != nil {
		return nil, err
	}
	if e.fencedLocked(parent.ProjectID, parent.ConversationID) {
		return nil, ErrProjectStopping
	}
	parentJob := e.jobs[parent.ID]
	if parentJob != nil && parentJob.planning > 0 {
		return nil, store.ErrPlanRevision
	}
	if parentJob != nil && parentJob.ctx.Err() != nil {
		return nil, parentJob.ctx.Err()
	}
	if store.Terminal(parent.Status) {
		return nil, errors.New("cannot delegate from a terminal task")
	}
	if workflowLoop(parent) {
		return nil, errWorkflowLoopOnly
	}
	var receipt *PlanReceipt
	if assessment != nil {
		if parentJob == nil || parent.Mode != core.ModeLeader {
			return nil, errors.New("assessed delegation requires an active coordinator and a member target")
		}
		id, hash := singlePlanIdentity(assignedBotID, title, description, upstreamHandoff, dependencyTaskIDs, assessment, readOnly)
		existing, err := e.store.TaskPlan(ctx, parent.ID, id)
		if err != nil {
			return nil, err
		}
		if existing != "" {
			var prior PlanReceipt
			if json.Unmarshal([]byte(existing), &prior) != nil || prior.Hash != hash || len(prior.Tasks) != 1 {
				return nil, errors.New("invalid stored single assignment")
			}
			return e.store.GetTask(ctx, prior.Tasks[0].TaskID)
		}
		receipt = &PlanReceipt{ID: id, Summary: title, Hash: hash}
	}
	target, err := e.delegationEmployeeFor(ctx, parent, parentJob, assignedBotID, false, assessment, readOnly)
	if err != nil {
		return nil, err
	}
	emp := target.Employee
	if assessment != nil && emp.Role == "leader" {
		return nil, errors.New("assessed delegation requires a member target")
	}
	children, err := e.store.ListSubtasks(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	// Assessed singles already use their persisted receipt above. For ordinary
	// singles only coalesce identical, still-live requests under this parent.
	if assessment == nil && emp.ID == assignedBotID && parent.Mode == core.ModeLeader && parent.Loop == nil {
		var planned map[string]bool
		for i := range children {
			c := &children[i]
			if c.AssignedEmployeeID != emp.ID || c.Title != title || c.Description != description || c.Kind != "" || store.Terminal(c.Status) || takeoverStopped(c.Control) {
				continue
			}
			if c.ReadOnly != readOnly || !slices.Equal(c.DependencyTaskIDs, dependencyTaskIDs) || e.jobs[c.ID] == nil || e.jobs[c.ID].ctx.Err() != nil {
				continue
			}
			if c.InputHandoff != nil || upstreamHandoff != nil {
				// Compare the actual snapshots, not just the source task IDs.
				want, wantErr := json.Marshal(upstreamHandoff)
				got, gotErr := json.Marshal(c.InputHandoff)
				if wantErr != nil || gotErr != nil || !slices.Equal(want, got) {
					continue
				}
			}
			if planned == nil {
				nodes, err := e.planNodes(ctx, parent.ID)
				if err != nil {
					return nil, err
				}
				planned = make(map[string]bool, len(nodes))
				for _, n := range nodes {
					planned[n.TaskID] = true
				}
			}
			if !planned[c.ID] {
				return e.store.GetTask(ctx, c.ID)
			}
		}
	}
	if len(children) >= 32 {
		return nil, errors.New("task delegation budget exceeded (32 children)")
	}
	if assessment != nil && assessment.Escalates != "" {
		for _, dependency := range dependencyTaskIDs {
			if dependency == assessment.Escalates {
				return nil, errors.New("an incomplete escalation source is not a successful dependency; omit it")
			}
		}
	}
	if handoff, err := e.assessmentHandoff(ctx, parent, emp, assessment, map[string]bool{}); err != nil {
		return nil, err
	} else if handoff != nil {
		if upstreamHandoff != nil {
			return nil, errors.New("escalation handoff is copied by Go; omit the model-supplied handoff")
		}
		upstreamHandoff = handoff
	}
	child := &core.Task{
		ID:                 core.NewID("task"),
		ProjectID:          parent.ProjectID,
		ParentID:           parent.ID,
		Title:              title,
		Description:        description,
		AssignedEmployeeID: emp.ID,
		Mode:               core.ModeDirect,
		Status:             core.TaskPending,
		ReadOnly:           readOnly,
		InputHandoff:       upstreamHandoff,
		DependencyTaskIDs:  dependencyTaskIDs,
	}
	var payload []byte
	if receipt != nil {
		receipt.Tasks = []PlanNode{{Key: "work", TaskID: child.ID, EmployeeID: emp.ID, Title: title, ReadOnly: readOnly, Assessment: assessment, Level: emp.TaskLevel}}
		payload, _ = json.Marshal(receipt)
	}
	err = e.store.CreateDispatchTasks(ctx, []*core.Task{child}, string(payload))
	if err != nil {
		return nil, fmt.Errorf("create child task: %w", err)
	}
	if receipt == nil {
		owner := emp.ID
		if emp.ID != assignedBotID {
			owner += " (configured fallback for " + assignedBotID + ")"
		}
		_ = e.emit(ctx, child.ID, "", "task_created", fmt.Sprintf("Delegated from %s to %s: %s", parent.ID, owner, child.Title))
	}
	childContext := context.Background()
	if parentJob != nil {
		childContext = parentJob.ctx
	}
	j := e.newJobLocked(acpChildContext(childContext, child, target.allowACP), child)
	j.submittedAt = submittedAt
	j.admitted = emp
	if parentJob != nil && parentJob.approved {
		j.barrier = parentJob.barrier
		if !emp.IsACPEmployee() {
			j.timings = &phaseClock{}
		}
	}
	if parentJob != nil {
		select {
		case parentJob.yield <- struct{}{}:
		default:
		}
	}
	go e.run(j)

	return child, nil
}

// ExecuteTask registers an existing pending task in the same dispatch fence as SubmitTask.
func (e *Engine) ExecuteTask(ctx context.Context, id string) error {
	submittedAt := time.Now()
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return ErrClosed
	}
	if _, ok := e.jobs[id]; ok {
		e.mu.Unlock()
		return errors.New("task already dispatched")
	}
	t, err := e.store.GetTask(ctx, id)
	if err != nil {
		e.mu.Unlock()
		return err
	}
	if t == nil {
		e.mu.Unlock()
		return fmt.Errorf("task %s not found", id)
	}
	if drafts, err := e.store.Drafts(ctx, id); err != nil || len(drafts) > 0 {
		e.mu.Unlock()
		return store.ErrPlanRevision
	}
	if e.chatCompactingLocked(t) {
		e.mu.Unlock()
		return ErrContextBusy
	}
	if store.Terminal(t.Status) {
		e.mu.Unlock()
		return errors.New("task is already terminal")
	}
	if e.fencedLocked(t.ProjectID, t.ConversationID) {
		e.mu.Unlock()
		return ErrProjectStopping
	}
	emp, err := e.dispatchEmployee(ctx, t.AssignedEmployeeID)
	if err == nil && workflowLoop(t) {
		err = e.store.CheckWorkflowMembers(ctx, t.Loop.Workflow)
	}
	if err != nil {
		e.mu.Unlock()
		return err
	}
	j := e.newJobLocked(ctx, t)
	j.submittedAt = submittedAt
	j.admitted = emp
	e.mu.Unlock()
	e.run(j)
	return j.err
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
func (e *Engine) CancelTask(ctx context.Context, id string) error {
	_, err := e.InterruptTask(ctx, id, InterruptRequest{})
	return err
}
func (e *Engine) beginStop(ctx context.Context, projectID, conversationID string) ([]*job, []core.Task, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, nil, ErrClosed
	}
	key := stopKey(projectID, conversationID)
	if e.fencedLocked(projectID, conversationID) {
		return nil, nil, ErrProjectStopping
	}
	p, err := e.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		return nil, nil, fmt.Errorf("project %s not found", projectID)
	}
	if err = e.pauseLoopJobsLocked(ctx, projectID, conversationID); err != nil {
		return nil, nil, err
	}
	e.stopping[key] = true
	active, err := e.store.ListActiveTasksByProject(ctx, projectID)
	if err != nil {
		delete(e.stopping, key)
		return nil, nil, err
	}
	// Team stop excludes independent direct conversations in this workspace.
	team := make([]core.Task, 0, len(active))
	list := []*job{}
	for _, task := range active {
		if task.Channel == core.ChannelDirect || (conversationID != "" && task.ConversationID != conversationID) {
			continue // other conversations of this project keep running
		}
		team = append(team, task)
		if j := e.jobs[task.ID]; j != nil {
			j.cancel()
			list = append(list, j)
		}
	}
	return list, team, nil
}
func (e *Engine) endStop(key string) {
	e.mu.Lock()
	delete(e.stopping, key)
	e.signalLocked()
	e.mu.Unlock()
}
func (e *Engine) drain(ctx context.Context, jobs []*job) error {
	var all error
	for _, j := range jobs {
		select {
		case <-ctx.Done():
			return errors.Join(all, ctx.Err())
		case <-j.done:
			all = errors.Join(all, j.err)
		}
	}
	return all
}
func (e *Engine) stop(ctx context.Context, projectID, conversationID string, keepFence bool) ([]core.HandoffContract, error) {
	jobs, tasks, err := e.beginStop(ctx, projectID, conversationID)
	if err != nil {
		return nil, err
	}
	key := stopKey(projectID, conversationID)
	err = e.drain(ctx, jobs)
	if ctx.Err() != nil {
		go func() { _ = e.drain(context.Background(), jobs); e.endStop(key) }()
		return nil, err
	}
	if !keepFence || err != nil {
		defer e.endStop(key)
	}
	wips := []core.HandoffContract{}
	for _, t := range tasks {
		latest, getErr := e.store.GetTask(ctx, t.ID)
		if getErr != nil {
			err = errors.Join(err, getErr)
			continue
		}
		if latest == nil {
			err = errors.Join(err, fmt.Errorf("stopped task %s disappeared", t.ID))
			continue
		}
		if !store.Terminal(latest.Status) {
			h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", "Cancelled before dispatch", "", nil, "", "No final output", 1)
			if getErr = e.store.FinalizeTask(ctx, t.ID, "", core.TaskCancelled, core.RunAborted, h.Summary, "cancelled", h); getErr != nil {
				err = errors.Join(err, getErr)
				continue
			}
			latest.Handoff = h
		}
		if latest.Handoff != nil {
			wips = append(wips, *latest.Handoff)
		}
	}
	if keepFence && err != nil {
		e.endStop(key)
	}
	return wips, err
}
func (e *Engine) StopAllTasks(ctx context.Context, projectID string) ([]core.HandoffContract, error) {
	return e.stop(ctx, projectID, "", false)
}

// StopConversation stops one project-chat conversation; other conversations and
// direct chats in the same project keep running.
func (e *Engine) StopConversation(ctx context.Context, projectID, conversationID string) ([]core.HandoffContract, error) {
	return e.stop(ctx, projectID, conversationID, false)
}
func (e *Engine) PivotWorkflow(ctx context.Context, projectID, newGoal string) (*core.Task, error) {
	if strings.TrimSpace(newGoal) == "" {
		return nil, errors.New("new goal required")
	}
	// Do not drain existing work for a replacement that cannot start.
	p, err := e.store.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("project %s not found", projectID)
	}
	if _, err = e.submitEmployee(ctx, p.LeaderEmployeeID, core.ModeLeader, false, remoteProject(p)); err != nil {
		return nil, err
	}
	wips, err := e.stop(ctx, projectID, "", true)
	if err != nil {
		return nil, err
	}
	defer e.endStop(projectID)
	var b strings.Builder
	b.WriteString("New user goal (preserve in full):\n" + newGoal + "\n\nPrior WIP (bounded, unverified):\n")
	budget := 16 * 1024
	for _, w := range wips {
		row := fmt.Sprintf("%s: %s\n", w.SourceTaskID, store.BoundText(w.Summary, 2048))
		if len(row) > budget {
			b.WriteString("[additional WIP omitted; inspect task_result]\n")
			break
		}
		budget -= len(row)
		b.WriteString(row)
	}
	return e.submit(ctx, SubmitTaskRequest{ProjectID: projectID, Title: "[Pivot] " + store.BoundText(newGoal, 512), Description: b.String(), Mode: core.ModeLeader}, true)
}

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

// Roots track reservations for cleanup; they are not exclusive locks.
// File operations retain their own authorization and ownership checks.
type rootLease struct {
	count int
}

// Different conversations can share a workspace subject to the global run
// limit, with priority and per-project fairness enforced by slotScheduler.
// Same-conversation ordering is enforced separately.
func (e *Engine) acquireLane(ctx context.Context, root string, onSlotWait func()) (func(), error) {
	return e.acquireLaneClass(ctx, root, "", slotInteractive, onSlotWait)
}

func (e *Engine) acquireLaneClass(ctx context.Context, root, projectID string, class slotClass, onSlotWait func()) (func(), error) {
	e.mu.Lock()
	sched := e.schedulerLocked()
	if l := e.roots[root]; l != nil {
		l.count++
	} else {
		e.roots[root] = &rootLease{count: 1}
	}
	e.mu.Unlock()
	releaseRoot := func() {
		e.mu.Lock()
		if l := e.roots[root]; l != nil {
			if l.count--; l.count <= 0 {
				delete(e.roots, root)
			}
		}
		e.signalLocked()
		e.mu.Unlock()
	}
	if err := sched.acquire(ctx, projectID, class, onSlotWait); err != nil {
		releaseRoot()
		return nil, err
	}
	if e.sem != nil {
		e.sem <- struct{}{}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if e.sem != nil {
				<-e.sem
			}
			sched.release(projectID, class)
			releaseRoot()
		})
	}, nil
}
func (e *Engine) SubscribeEvents(ch chan core.Event) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	e.subscribers[ch] = struct{}{}
}

// Caller must unsubscribe before closing its channel. The lock synchronizes sends/removal.
func (e *Engine) UnsubscribeEvents(ch chan core.Event) {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	delete(e.subscribers, ch)
}

// RecordHostEvent persists and publishes trusted host lifecycle notifications.
// It grants no runtime capability; permission authority remains in the broker.
func (e *Engine) RecordHostEvent(ctx context.Context, taskID, runID, kind, payload string) error {
	if kind == "model_observation" {
		o := parseCacheObservation(payload)
		e.prefixStagger.observeFirst(runID, o)
		e.cacheWindows.observe(runID, o, time.Now())
	}
	return e.emit(ctx, taskID, runID, kind, payload)
}
func (e *Engine) emit(ctx context.Context, taskID, runID, kind, payload string) error {
	f := e.eventFence(runID)
	if f != nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.flush != nil {
			if err := f.flush(ctx); err != nil {
				return err
			}
		}
	}
	ev, err := e.store.RecordEvent(e.performance.writes.Context(ctx), taskID, runID, kind, payload)
	if f != nil && kind == "text_delta" {
		f.textCommitted(payload, err)
	}
	if err != nil {
		return err
	}
	e.publishCommittedEvent(ev)
	return nil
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
