package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// RunSetup binds a task-scoped extension/environment. Cleanup runs after the process exits.
type RunSetup struct {
	ExtensionPath string
	WorkDir       string // private local CWD when project tools execute over SSH
	Env           map[string]string
	MCPSnapshot   json.RawMessage
	Cleanup       func()
	// SSH targets use the SAME local Client and model configuration. The factory
	// binds remote tools without exporting Provider credentials. RemoteEpoch and
	// CleanupProof fence and confirm the remote Shell session. RemoteFence, when
	// set, returns the CURRENT fence: a lost connection may be replaced by a new
	// tool session after the old one's cleanup receipt was confirmed.
	ClientFactory func(piruntime.Config, RemoteSession) (*piruntime.Client, error)
	RemoteEpoch   string
	RemoteFence   func() string
	CleanupProof  func(context.Context) (json.RawMessage, error)
}

// remoteFence is the fence to settle: the current one after any rebind.
func (s RunSetup) remoteFence() string {
	if s.RemoteFence != nil {
		if fence := s.RemoteFence(); fence != "" {
			return fence
		}
	}
	return s.RemoteEpoch
}

// RemoteSession names private remote Pi history using the same local planning
// (key, exclusivity, IDs). MustExist is set when resuming a yielded Leader.
type RemoteSession struct {
	Key, ID   string
	MustExist bool
}
type Options struct {
	MaxConcurrentRuns int
	PiPath            string
	AgentDir          string // read-only template; each Pi client owns a private snapshot
	SkillDir          string // deprecated/ignored: Skills are DB-only, never materialized
	PrepareRun        func(context.Context, *core.Task, *core.Project, *core.Employee, string) (RunSetup, error)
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
	taskID, projectID               string
	admitted                        *core.Employee // model snapshot at dispatch, retained across waits/yields
	ctx                             context.Context
	cancel                          context.CancelFunc
	done                            chan struct{}
	yield                           chan struct{}
	err                             error
	runID, phase                    string
	questionsClosed                 bool           // guarded by Engine.mu; closed before attempt teardown
	loopAdmission                   *loopAdmission // interval's non-blocking first execution reservation
	steerMu                         sync.Mutex     // fences RPC sends against attempt teardown
	steerWorker                     bool           // guarded by Engine.mu
	steerBlocked                    bool           // guarded by Engine.mu
	steerBlockedID, steerBlockedRun string         // uncertain RPC; guarded by Engine.mu
	memory                          *memoryState   // reference checkpoints; guarded by Engine.mu
	missingRoot                     string         // unavailable local project folder for the current attempt
}
type Engine struct {
	store                  *store.Store
	opts                   Options
	sem                    chan struct{}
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
	e := &Engine{store: s, opts: opts, sem: make(chan struct{}, opts.MaxConcurrentRuns), jobs: map[string]*job{}, activeRuns: map[string]*piruntime.Client{}, stopping: map[string]bool{}, roots: map[string]*rootLease{}, changed: make(chan struct{}), subscribers: map[chan core.Event]struct{}{}}
	e.remoteReservations = map[string]func(){}
	e.cacheWindows = newCacheWindows(opts.SessionDir)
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
		e.initErr = s.RebaseLoopSchedules(ctx, time.Now().UTC())
	}
	go e.loopScheduler()
	return e
}
func (e *Engine) signalLocked() { close(e.changed); e.changed = make(chan struct{}) }
func (e *Engine) newJobLocked(parent context.Context, t *core.Task) *job {
	ctx, cancel := context.WithCancel(parent)
	j := &job{taskID: t.ID, projectID: t.ProjectID, ctx: ctx, cancel: cancel, done: make(chan struct{}), yield: make(chan struct{}, 1)}
	e.jobs[t.ID] = j
	return j
}
func (e *Engine) run(j *job) {
	err := e.execute(j)
	cleanup, stop := e.cleanupContext()
	err = errors.Join(err, e.failOutstandingSteers(cleanup, j.taskID))
	stop()
	e.releaseLoopAdmission(j)
	e.mu.Lock()
	j.err = err
	delete(e.jobs, j.taskID)
	delete(e.activeRuns, j.taskID)
	j.cancel()
	close(j.done)
	e.signalLocked()
	e.mu.Unlock()
}

type SubmitTaskRequest struct {
	ProjectID          string             `json:"project_id"`
	Title              string             `json:"title"`
	Description        string             `json:"description"`
	Channel            string             `json:"channel,omitempty"`
	Mode               core.ExecutionMode `json:"mode,omitempty"`
	AssignedEmployeeID string             `json:"assigned_employee_id,omitempty"`
	ParentTaskID       string             `json:"parent_task_id,omitempty"`
	ConversationID     string             `json:"conversation_id,omitempty"` // project chat thread; empty uses the latest
	Loop               *core.LoopConfig   `json:"loop,omitempty"`
	AttachmentIDs      []string           `json:"attachment_ids,omitempty"`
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
	if strings.TrimSpace(req.ProjectID) == "" || strings.TrimSpace(req.Title) == "" {
		return nil, errors.New("project_id and title required")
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
	if core.IsDirectorylessProject(p) && (channel != core.ChannelDirect || req.Mode == core.ModeLeader || req.AssignedEmployeeID != p.DefaultEmployeeID || req.ConversationID != "") {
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
	emp, err := e.dispatchEmployee(ctx, id)
	if err != nil {
		return nil, err
	}
	if mode == core.ModeLeader && (emp.Role != "leader" || emp.ID != p.LeaderEmployeeID) {
		return nil, errors.New("team mode requires the project's configured coordinator")
	}
	if req.Loop, err = e.freezeLoop(ctx, req, mode, channel, emp, false); err != nil {
		return nil, err
	}
	t := &core.Task{ID: core.NewID("task"), ProjectID: p.ID, Title: req.Title, Description: req.Description, AssignedEmployeeID: id, Mode: mode, Channel: channel, ConversationID: req.ConversationID, Status: core.TaskPending, Loop: req.Loop}
	t.AttachmentIDs = append([]string(nil), req.AttachmentIDs...)
	if e.chatCompactingLocked(t) {
		return nil, ErrContextBusy
	}
	if err = e.store.CreateDispatchTasks(ctx, []*core.Task{t}, ""); err != nil {
		return nil, err
	}
	if err = e.emit(ctx, t.ID, "", "task_created", t.Title); err != nil {
		cleanup, cancel := e.cleanupContext()
		defer cancel()
		return nil, errors.Join(err, e.store.FinalizeTask(cleanup, t.ID, "", core.TaskFailed, core.RunFailed, "Task creation audit failed", err.Error(), nil))
	}
	j := e.newJobLocked(context.Background(), t)
	j.admitted = emp
	go e.run(j)
	return t, nil
}
func (e *Engine) DelegateSubtask(ctx context.Context, parentTaskID, assignedBotID, title, description string, upstreamHandoff *core.HandoffContract, dependencyTaskIDs ...string) (*core.Task, error) {
	return e.delegateSubtask(ctx, parentTaskID, assignedBotID, title, description, upstreamHandoff, nil, dependencyTaskIDs...)
}

func (e *Engine) delegateSubtask(ctx context.Context, parentTaskID, assignedBotID, title, description string, upstreamHandoff *core.HandoffContract, assessment *WorkAssessment, dependencyTaskIDs ...string) (*core.Task, error) {
	if err := assessment.validate(); err != nil {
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
	if parentJob != nil && parentJob.ctx.Err() != nil {
		return nil, parentJob.ctx.Err()
	}
	if store.Terminal(parent.Status) {
		return nil, errors.New("cannot delegate from a terminal task")
	}
	if workflowLoop(parent) {
		return nil, errWorkflowLoopOnly
	}
	emp, err := e.dispatchEmployee(ctx, assignedBotID)
	if err != nil {
		return nil, err
	}
	var receipt *PlanReceipt
	if assessment != nil {
		if parentJob == nil || parent.Mode != core.ModeLeader || emp.Role == "leader" {
			return nil, errors.New("assessed delegation requires an active coordinator and a member target")
		}
		id, hash := singlePlanIdentity(assignedBotID, title, description, upstreamHandoff, dependencyTaskIDs, assessment)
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
	children, err := e.store.ListSubtasks(ctx, parent.ID)
	if err != nil {
		return nil, err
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
		AssignedEmployeeID: assignedBotID,
		Mode:               core.ModeDirect,
		Status:             core.TaskPending,
		InputHandoff:       upstreamHandoff,
		DependencyTaskIDs:  dependencyTaskIDs,
	}
	var payload []byte
	if receipt != nil {
		receipt.Tasks = []PlanNode{{Key: "work", TaskID: child.ID, EmployeeID: emp.ID, Title: title, Assessment: assessment, Level: emp.TaskLevel}}
		payload, _ = json.Marshal(receipt)
	}
	err = e.store.CreateDispatchTasks(ctx, []*core.Task{child}, string(payload))
	if err != nil {
		return nil, fmt.Errorf("create child task: %w", err)
	}
	if receipt == nil {
		_ = e.emit(ctx, child.ID, "", "task_created", fmt.Sprintf("Delegated from %s to %s: %s", parent.ID, child.AssignedEmployeeID, child.Title))
	}
	childContext := context.Background()
	if parentJob != nil {
		childContext = parentJob.ctx
	}
	j := e.newJobLocked(childContext, child)
	j.admitted = emp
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
func (e *Engine) ConcurrencyLimit() int { return cap(e.sem) }

// RuntimeActivity distinguishes live local work from reserved cleanup fences.
// ActiveCount remains the scheduler reservation count for existing callers.
func (e *Engine) RuntimeActivity() (runs, jobs, cleanup int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.activeRuns), len(e.jobs) + len(e.compactions), len(e.remoteReservations)
}

// LiveProjectIDs lists projects with registered local work (queued, running or
// waiting tasks and context compactions), so the sidebar can mark projects
// whose Bots are busy. Cleanup-only reservations are not live work.
func (e *Engine) LiveProjectIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := map[string]bool{}
	out := []string{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, j := range e.jobs {
		add(j.projectID)
	}
	for _, c := range e.compactions {
		if c != nil && c.task != nil {
			add(c.task.ProjectID)
		}
	}
	sort.Strings(out)
	return out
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
	if _, err = e.dispatchEmployee(ctx, p.LeaderEmployeeID); err != nil {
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
			<-e.loopDone // no scheduler may touch SQLite after it closes
			err := e.drain(context.Background(), jobs)
			for _, c := range compactions {
				<-c.done // includes Pi teardown and host cleanup
				if errors.Is(c.err, piruntime.ErrCleanupUnknown) {
					err = errors.Join(err, c.err)
				}
			}
			err = errors.Join(err, e.store.Close())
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

func (e *Engine) acquire(ctx context.Context, root string) (func(), error) {
	return e.acquireLane(ctx, root, "", nil)
}

// Different conversations can share a workspace subject to the global run
// limit. Same-conversation ordering is enforced separately.
func (e *Engine) acquireLane(ctx context.Context, root, _ string, onSlotWait func()) (func(), error) {
	e.mu.Lock()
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
	select {
	case e.sem <- struct{}{}:
	default:
		if onSlotWait != nil {
			onSlotWait()
		}
		select {
		case <-ctx.Done():
			releaseRoot()
			return nil, ctx.Err()
		case e.sem <- struct{}{}:
		}
	}
	if err := ctx.Err(); err != nil {
		<-e.sem
		releaseRoot()
		return nil, err
	}
	return func() { <-e.sem; releaseRoot() }, nil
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
		e.cacheWindows.observe(runID, payload, time.Now())
	}
	return e.emit(ctx, taskID, runID, kind, payload)
}
func (e *Engine) emit(ctx context.Context, taskID, runID, kind, payload string) error {
	ev, err := e.store.RecordEvent(ctx, taskID, runID, kind, payload)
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

// decodeArgs disallows unknown fields so scripts/paths/owner overrides fail closed.
func decodeArgs(raw json.RawMessage, v any) error {
	if len(raw) > 32*1024 {
		return errors.New("tool arguments exceed 32KB")
	}
	if !strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		return errors.New("tool arguments must be an object")
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
