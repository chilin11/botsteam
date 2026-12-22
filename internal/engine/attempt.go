package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"time"
)

// attemptRun is the state of one Engine.attempt: a single Run from its durable
// record to confirmed process cleanup. The steps run in the order attempt lists
// them, on one goroutine; teardown always runs last and reads what they reached.
type attemptRun struct {
	e                              *Engine
	j                              *job
	t                              *core.Task
	p                              *core.Project
	emp                            *core.Employee
	root                           string
	clock                          *attemptClock
	runID                          string
	started                        time.Time
	waitBeforeSnap, stopBeforeSnap func() // the pre-turn workspace snapshot

	remote, nativeACP, coordinatingACP, leaderTurn, coldPi bool

	attemptPromptPlan
	plan        sessionPlan
	missing     *missingSession
	nextMarker  sessionMarker // committed only after a settled turn and confirmed cleanup
	run         *core.Run
	workflowRan int

	setup     RunSetup
	proof     *planningProof
	config    piruntime.Config
	client    *piruntime.Client
	effective *piruntime.EffectiveSettings // the model and session the engine confirmed
	observed  *observedChanges

	includeAttachments bool
	attachmentErrors   map[string]string // attachments that could not be saved, by name
	baseline           string            // usage before this Run: not_needed, unknown or known

	finishEvents            func() (string, error)
	stopRefresh, stopNudges func()
	detector                *StuckDetector
	stuck                   <-chan struct{}

	acceptedPi                             piAcceptedInput
	confirmedPi                            bool
	remoteReserved, remoteStarted          bool
	retainSession                          bool // an unknown remote process may still append to its history
	prompted, promptAccepted, usageSettled bool
	yielded                                bool
	finalText, loopFailure                 string
}

func (e *Engine) attempt(j *job, t *core.Task, p *core.Project, emp *core.Employee, root string, coldPi bool, clock *attemptClock) (result error) {
	e.mu.Lock()
	compacting := e.chatCompactingLocked(t)
	firstAttempt := j.runID == ""
	e.mu.Unlock()
	if compacting {
		return ErrContextBusy
	}
	attemptStarted := time.Now()
	if err := e.store.UpdateTaskStatus(j.ctx, t.ID, core.TaskRunning); err != nil {
		return err
	}
	waitBeforeSnap, stopBeforeSnap := func() {}, func() {}
	if firstAttempt && j.planning == 0 && !j.approved {
		// Even a failed first capture must not be replaced by a post-delegation baseline.
		waitBeforeSnap, stopBeforeSnap = startTurnSnapshot(j.ctx, e.store, p, t, root, "before")
		defer stopBeforeSnap()
	}
	runID := core.NewID("run")
	// Root chat work continues one persisted Pi session; later turns send only what is new.
	remote := remoteProject(p)
	a := &attemptRun{e: e, j: j, t: t, p: p, emp: emp, root: root, clock: clock, runID: runID, started: attemptStarted, waitBeforeSnap: waitBeforeSnap, stopBeforeSnap: stopBeforeSnap, remote: remote}
	if remote {
		a.plan = e.planLocalSSHSession(j.ctx, t, emp)
	} else {
		a.plan = e.planSession(j.ctx, t, emp)
	}
	namespace := ""
	if remote {
		namespace = "ssh-"
	}
	var err error
	if a.plan, err = e.prepareMainHandover(j.ctx, t, p, emp, a.plan, namespace); err != nil {
		return err
	}
	if err = e.validateForkPlan(j.ctx, t, emp, a.plan); err != nil {
		return err
	}
	if emp.IsACPEmployee() && a.plan.dir == "" && a.plan.id == "" {
		// Correlate this isolated run with the account it opened on. An empty
		// directory still prevents creating or resuming ACP history.
		a.plan.id = runID
	}
	if a.plan.release != nil {
		defer func() {
			if !a.retainSession {
				a.plan.release() // after Pi close/event drain/terminal persistence below
			}
		}()
	}
	// Registered before the teardown defer below: rebinds history after Pi closes.
	missing := &missingSession{root: j.missingRoot, cwd: j.missingRoot}
	a.missing = missing
	defer missing.restore(&a.plan, t.ID)
	leaderTurn := emp.Role == "leader" && t.Mode == core.ModeLeader
	if a.plan.kind == sessionDelegated && !leaderTurn {
		a.plan.kind = sessionNewTurn // only a Leader resumes after delegation
	}
	nativeACP := emp.IsACPEmployee()
	coordinatingACP := acpCoordinatorTask(t, emp)
	a.leaderTurn, a.nativeACP, a.coordinatingACP, a.coldPi = leaderTurn, nativeACP, coordinatingACP, coldPi
	if leaderTurn && !nativeACP {
		if coldPi {
			a.plan.coldPiSession()
		} else if err = e.preparePiLeaderResume(j.ctx, &a.plan, t.ID, firstAttempt); err != nil {
			return err
		}
	}
	a.attemptPromptPlan, err = e.prepareAttemptPrompt(j.ctx, j.missingRoot, t, p, emp, root, a.plan, leaderTurn, coordinatingACP, remote)
	if err != nil {
		return err
	}
	// A continued session's first call tests whether the provider cache stayed warm.
	if a.plan.kind != sessionFresh && a.plan.marker.ConfigKey == runCacheKey(emp, a.prompt.system, t, remote) {
		if at, ok := a.plan.lastUsed(); ok {
			e.cacheWindows.expect(runID, cacheModelKey(emp), at)
			defer e.cacheWindows.forget(runID)
		}
	}
	if err = a.composePrompt(); err != nil {
		return err
	}
	a.nextMarker = nextSessionMarker(t, a.plan, a.teamSHA, a.rulesSHA, runCacheKey(emp, a.prompt.system, t, remote), a.prompt.workflows != nil)
	a.nextMarker.WorkspaceMissing, a.nextMarker.SkillsSHA = a.prompt.workspaceMissing != "", a.prompt.skills.sha
	if a.plan.kind == sessionDelegated { // a resume prompt carries no workspace status or skills catalog
		a.nextMarker.WorkspaceMissing, a.nextMarker.SkillsSHA = a.plan.marker.WorkspaceMissing, a.plan.marker.SkillsSHA
	}
	// Pi and ACP share one memory contract: the same startup recall, reference
	// pins, invalidation and recheck notices at each Go-controlled prompt.
	e.beginMemoryContext(j, a.plan)
	a.run = &core.Run{ID: runID, TaskID: t.ID, EmployeeID: emp.ID, ModelID: emp.ModelID, ThinkingLevel: emp.ThinkingLevel, Status: core.RunStarting, InputPrompt: runInput(t, a.prompt, a.refs, a.plan)}
	e.mu.Lock()
	if j.ctx.Err() != nil {
		e.mu.Unlock()
		return j.ctx.Err()
	}
	err = e.createBoundRun(j.ctx, a.run, j.target)
	if err == nil {
		j.runID = runID
		j.runProvider = emp.ProviderID
		j.phase = "starting"
		j.questionsClosed = false
	}
	e.mu.Unlock()
	if err != nil {
		return err
	}
	e.runFences.Store(runID, &runEventFence{clock: clock})
	defer e.runFences.Delete(runID)
	defer e.cancelRunQuestions(t.ID, runID)
	observed := attemptObserved(j, root)
	observed.unsupported = observed.unsupported || nativeACP || remote || missing.root != "" || core.IsDirectorylessProject(p)
	a.observed = observed
	if a.plan.kind == sessionNewTurn || a.plan.kind == sessionDelegated {
		e.usageUncertain.Store(runID, true) // cleared only after a confirmed baseline
	}
	// All terminal writes use a timeout created inside, after the attempt has ended.
	defer func() { result = a.teardown(result) }()
	for _, step := range []func() error{a.prepareRuntime, a.configureRuntime, a.startClient, a.confirmSession, a.beginTurn} {
		if err := step(); err != nil {
			return err
		}
	}
	return a.runRounds()
}

// composePrompt turns the prepared context into what this session still needs to be told.
func (a *attemptRun) composePrompt() (err error) {
	e, j, t, root, runID, remote, nativeACP, coordinatingACP, leaderTurn := a.e, a.j, a.t, a.root, a.runID, a.remote, a.nativeACP, a.coordinatingACP, a.leaderTurn
	switch {
	case coordinatingACP && a.plan.kind == sessionDelegated:
		// Full reconstruction is deferred to lazyRebuild until agy proves it
		// could not reopen its matching native session. Preserve later user steers.
		a.prompt.full = ""
	case nativeACP: // full coordinator packet or the ordinary native member brief
		if coordinatingACP && len(a.prompt.deliveryCursor) != 0 {
			a.prompt.full += "\n\n" + resumeInstruction // missing engine checkpoint after yield
		}
		a.prompt.full += acpSkillsBrief(a.prompt.skills, a.plan, coordinatingACP)
	case a.plan.kind == sessionDelegated:
		resume := e.resumePromptSince
		if t.PlanFirst {
			resume = e.structuredResume
		}
		if a.prompt.full, a.prompt.deliveryCursor, err = resume(j.ctx, t, a.plan.marker.Deliveries); err != nil {
			return err
		}
	case a.plan.kind == sessionNewTurn:
		control, controlErr := e.store.TaskControl(j.ctx, t.ID)
		if controlErr != nil {
			return controlErr
		}
		notice := ""
		if !remote && !nativeACP {
			notice, err = e.piWorkspaceChange(j.ctx, t, &a.plan, j.target, root)
			if err != nil {
				return err
			}
		}
		a.prompt.full, a.prompt.deliveryCursor = newTurnPrompt(t, a.prompt, a.team, a.reviewGate, control, a.plan.marker)+notice, nil
	}
	a.prompt.full = acpRotationPrompt(j, e.fallbackTurnPrompt(j, t, a.plan, leaderTurn, a.prompt.full))
	loopSuffix, workflowRan, err := e.loopTurn(j.ctx, t)
	if err != nil {
		return err
	}
	a.workflowRan = workflowRan
	a.prompt.full += loopSuffix
	if j.planning > 0 {
		a.prompt.full += "\n\nPLAN FIRST: This is a read-only proposal, not execution. Inspect only with read/ls/find/grep, team_list and read-only history, skill or memory tools. Call delegate_tasks once to submit a complete DAG for user confirmation. Do not execute work, use workflow_run or delegate_task, or finish with plain text. Previous drafts have no authority.\n" + j.revisionInput
	}
	if j.approved {
		a.prompt.full += "\nThe user approved the initial plan. The listed tasks were dispatched. Resume normal coordination from their actual deliveries; do not repeat the proposal."
	}
	if t.ParentID == "" {
		a.prompt.full, err = e.appendQueuedSteers(j.ctx, t.ID, runID, a.prompt.full)
		if err != nil {
			return err
		}
	}
	return nil
}
