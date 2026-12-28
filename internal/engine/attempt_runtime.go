package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// prepareRuntime lets the host register permissions, bridges and roots for this Run.
// setup is kept even on failure: teardown owns its Cleanup.
func (a *attemptRun) prepareRuntime() (err error) {
	e, j, t, p, emp, root, runID, remote, nativeACP, missing := a.e, a.j, a.t, a.p, a.emp, a.root, a.runID, a.remote, a.nativeACP, a.missing
	if e.opts.PrepareRun != nil || j.target != nil {
		// Hosts register permission/MCP roots through PrepareRun. Give them the
		// actual private CWD, never an empty path that resolves to the app source.
		runtimeProject := *p
		if core.IsDirectorylessProject(p) || missing.root != "" {
			runtimeProject.RootPath = root
		}
		prepareCtx := WithMissingWorkspace(j.ctx, missing.root)
		if j.planning > 0 {
			a.proof = newPlanningProof()
			marker := planningRun{root: t.ID, run: runID, revision: j.planning, proof: a.proof}
			if !remote {
				if missing.root != "" {
					return store.ErrPlanStale
				}
				marker.directory, err = planningDirectory(root)
				if err != nil {
					return err
				}
			}
			prepareCtx = context.WithValue(prepareCtx, planningKey{}, marker)
		}
		if t.ParentID != "" {
			prepareCtx = context.WithValue(prepareCtx, preparedScopeKey{}, preparedScope{t.ID, t.ParentID, a.prompt.ownedPaths})
		}
		if j.target != nil {
			target, resolveErr := e.ResolveRunTarget(prepareCtx, runID)
			if resolveErr != nil || target == nil || *target != *j.target {
				return store.ErrExecutionLease
			}
			prepareCtx = context.WithValue(prepareCtx, executionTargetKey{}, *target)
			a.setup, err = e.opts.PrepareManagedRun(prepareCtx, t, &runtimeProject, emp, runID, *target)
		} else {
			a.setup, err = e.opts.PrepareRun(prepareCtx, t, &runtimeProject, emp, runID)
		}
		if t.ReadOnly || core.IsDirectorylessProject(p) || missing.root != "" {
			a.setup.MCPSnapshot = nil
		}
		if err != nil {
			return fmt.Errorf("prepare run: %w", err)
		}
	}
	if j.planning > 0 && (a.setup.ExtensionPath == "" || a.setup.Env["BOTSTEAM_BRIDGE_URL"] == "" || a.setup.Env["BOTSTEAM_RUN_TOKEN"] == "") {
		return store.ErrPlanReadonly
	}
	if t.Kind == core.TaskKindReview && !nativeACP && (a.setup.ExtensionPath == "" || a.setup.Env["BOTSTEAM_BRIDGE_URL"] == "" || a.setup.Env["BOTSTEAM_RUN_TOKEN"] == "") {
		return errors.New("automatic review requires the read-only Pi control extension")
	}
	return nil
}

// configureRuntime builds the engine process configuration and rechecks the run target.
func (a *attemptRun) configureRuntime() (err error) {
	e, j, t, p, emp, root, runID, remote, nativeACP, coordinatingACP, missing := a.e, a.j, a.t, a.p, a.emp, a.root, a.runID, a.remote, a.nativeACP, a.coordinatingACP, a.missing
	env := map[string]string{}
	for k, v := range a.setup.Env {
		env[k] = v
	}
	applyFastModeEnv(env, e.opts.AgentDir, emp)
	applyRunCacheEnv(env, t, emp, a.prompt.system, a.plan, remote, runID)
	caps, err := json.Marshal(emp.ToolCapabilities)
	if err != nil {
		return err
	}
	env["BOTSTEAM_TOOL_CAPABILITIES"] = string(caps)
	if emp.Role == "leader" && t.Mode == core.ModeLeader && t.ParentID == "" && core.AllowsToolCapability(emp.ToolCapabilities, "planning") {
		env["BOTSTEAM_TOOLSET"] = "leader" // only team Leaders may delegate (enforced in Go too)
	}
	if core.LoopToolsAvailable(t, p) {
		env["BOTSTEAM_LOOP_TOOLS"] = "1" // main Bot may schedule Loops (rechecked in Go)
	}
	if core.IsDirectorylessProject(p) || missing.root != "" {
		missing.remember(a.plan.file)
	}
	a.config = piruntime.Config{PiPath: e.opts.PiPath, WorkDir: root, AgentDir: e.opts.AgentDir, SystemPrompt: a.prompt.system, ExtensionPath: a.setup.ExtensionPath, Env: env, MCPSnapshot: a.setup.MCPSnapshot, ProviderID: emp.ProviderID, ModelID: emp.ModelID, ThinkingLevel: emp.ThinkingLevel, AutoCompaction: &emp.AutoCompact, SessionDir: a.plan.dir, SessionID: a.plan.id, SessionFile: a.plan.file}
	a.config.OnStartupPhase = func(phase string) {
		raw, _ := json.Marshal(map[string]string{"phase": phase})
		_ = e.emit(j.ctx, t.ID, runID, "startup_phase", string(raw))
	}
	if nativeACP && !remote {
		a.config.ACPFileDiff, a.config.ACPAsk = a.setup.ACPFileDiff, e.acpAsker(t.ID, runID)
		if !t.ReadOnly && !core.IsDirectorylessProject(p) && missing.root == "" && core.AllowsToolCapability(emp.ToolCapabilities, "shell") {
			a.config.ACPHostShellSocket = a.setup.ACPHostShellSocket
		}
		a.config.ACPBrowserSocket = a.setup.ACPBrowserSocket
		a.config.ACPBrowserDisabled = a.setup.ACPBrowserDisabled || core.IsDirectorylessProject(p) || missing.root != ""
	}
	if coordinatingACP {
		if a.setup.ACPCoordinatorSocket == "" {
			return errors.New("Antigravity coordinator MCP binding missing")
		}
		a.config.ACPCoordinatorSocket = a.setup.ACPCoordinatorSocket
	} else if nativeACP {
		a.config.ACPDeliverySocket = a.setup.ACPDeliverySocket
	}
	// Native Pi retries transient model failures within this Run; it never replays tools.
	a.config.TransientRetry = true
	a.config.RotateWorkBuddy = true
	// Automatic reviews use only the fixed inspection catalog.
	a.config.Codemode = t.Kind != core.TaskKindReview && j.planning == 0
	if j.planning > 0 {
		env["BOTSTEAM_READ_ONLY"] = "1"
		env["BOTSTEAM_CODEMODE"] = "0"
		a.config.PlanningReady = a.proof.ready
		env["BOTSTEAM_PLAN_CHALLENGE"] = a.proof.challenge
		delete(env, "BOTSTEAM_LOOP_TOOLS")
	}
	if a.setup.WorkDir != "" {
		a.config.WorkDir = a.setup.WorkDir
	}
	if j.target != nil {
		if a.config.WorkDir != j.target.Root {
			return store.ErrExecutionChanged
		}
		if target, err := e.ResolveRunTarget(j.ctx, runID); err != nil || target == nil || *target != *j.target {
			return store.ErrExecutionLease
		}
	}
	if err = verifyRunSession(emp, &a.config); err != nil {
		return err
	}
	return nil
}

// startClient starts the engine process, fencing remote executions before they can exist.
func (a *attemptRun) startClient() (err error) {
	e, j, t, p, emp, clock, runID, remote := a.e, a.j, a.t, a.p, a.emp, a.clock, a.runID, a.remote
	e.applyACP(&a.config, emp, remote)
	if remote {
		if a.client, err = a.setup.remoteClient(a.config); err != nil {
			return err
		}
		// Persist the fenced execution BEFORE any remote process can exist.
		if err = e.store.ReserveRemoteExecution(j.ctx, store.RemoteExecution{RunID: runID, TaskID: t.ID, ProjectID: p.ID, AuthorityID: p.Workspace.AuthorityID, Epoch: a.setup.RemoteEpoch, Workspace: *p.Workspace}); err != nil {
			a.client = nil
			return err
		}
		a.remoteReserved = true
	} else if a.client, err = piruntime.NewClient(a.config); err != nil {
		return err
	}
	a.client.SetRunObserver(clock.observer())
	if err = a.client.Start(j.ctx); err != nil {
		if remote && errors.Is(err, piruntime.ErrCleanupUnknown) {
			a.remoteStarted = true // the remote start outcome is uncertain: never assume not started
		}
		return fmt.Errorf("start pi: %w", err)
	}
	if remote {
		a.remoteStarted = true
		if err = e.markRemoteReady(j.ctx, runID, a.setup); err != nil {
			return err
		}
	}
	e.mu.Lock()
	e.activeRuns[t.ID] = a.client
	e.mu.Unlock()
	return nil
}

// confirmSession reads back the model and session the engine really opened.
func (a *attemptRun) confirmSession() (err error) {
	e, j, t, emp, clock, runID, nativeACP, leaderTurn, coldPi := a.e, a.j, a.t, a.emp, a.clock, a.runID, a.nativeACP, a.leaderTurn, a.coldPi
	startedAt := time.Now()
	if err = e.emit(j.ctx, t.ID, runID, "run_starting", emp.ID); err != nil {
		return err
	}
	a.config.OnStartupPhase("confirming_model")
	a.effective, err = a.client.ConfirmStartup(j.ctx)
	if err != nil {
		return fmt.Errorf("model configuration: %w", err)
	}
	if a.effective == nil {
		return errors.New("model configuration returned no confirmed settings")
	}
	if !nativeACP && !a.remote && t.ParentID == "" && a.plan.kind == sessionNewTurn && (a.plan.id == "" || a.effective.SessionID != a.plan.id) {
		a.discardClient = true
		return errors.New("resumed Pi session identity mismatch; stopped before sending conversation context")
	}
	if leaderTurn && !nativeACP && a.plan.dir != "" {
		a.confirmedPi = a.effective.SessionID != "" && a.effective.SessionID == a.plan.id
		if a.plan.kind == sessionDelegated && (!a.confirmedPi || !a.plan.hasPiHistory()) {
			// No prompt has been sent. Drain this client, return claimed input to
			// the queue and rebuild on a fresh, independently confirmed session.
			a.yielded = true
			return errPiHistoryLost
		}
		if coldPi && !a.confirmedPi {
			return errors.New("fresh Pi session identity mismatch")
		}
	}
	if err = a.restoreSwitchedInputs(); err != nil {
		return err
	}
	if !nativeACP && a.plan.reason == portablePiReason {
		if err = a.refitPiHandoff(); err != nil {
			return err
		}
	}
	coldACP := nativeACP && !acpContextContinued(a.plan, a.effective)
	if coldACP {
		// agy opened a new native context: nothing listed in the old memory
		// cursor reached it, so recall starts over as for a fresh session.
		e.resetMemoryContext(j)
		a.nextMarker.Deliveries = nil
		a.restoreSkillCatalog()
	}
	if nativeACP {
		a.nextMarker.ACPSessionID = a.effective.SessionID
	}
	if nativeACP && t.ParentID == "" {
		if err = e.restoreACPRootWith(j.ctx, t, &a.plan, &a.prompt, a.effective, "", a.lazyRebuild, a.briefEnd); err != nil {
			return err
		}
		if a.coordinatingACP {
			a.prompt.full = acpRotationPrompt(j, a.prompt.full)
		}
		if coldACP && a.lazyRebuild != nil {
			a.teamSHA, a.rulesSHA = contextHashes(a.prompt, a.prompt.team)
			a.nextMarker.TeamSHA, a.nextMarker.RulesSHA = a.teamSHA, a.rulesSHA
			a.nextMarker.Workflows = a.prompt.workflows != nil
			a.nextMarker.WorkspaceMissing, a.nextMarker.SkillsSHA = a.prompt.workspaceMissing != "", a.prompt.skills.sha
		}
	}
	if err = e.store.UpdateRunEffectiveState(j.ctx, runID, a.effective.ModelID, a.effective.ThinkingLevel); err != nil {
		return err
	}
	ready, _ := json.Marshal(map[string]int64{"setup_ms": startedAt.Sub(a.started).Milliseconds(), "configuration_ms": time.Since(startedAt).Milliseconds(), "total_ms": time.Since(a.started).Milliseconds()})
	if err = e.emit(j.ctx, t.ID, runID, "run_ready", string(ready)); err != nil {
		return err
	}
	clock.ready = time.Now()
	return nil
}

// The brief skipped an unchanged catalog on the expectation that agy would
// reopen the session that already has it. A new session needs it again.
func (a *attemptRun) restoreSkillCatalog() {
	s := a.prompt.skills
	if a.coordinatingACP || a.plan.kind == sessionFresh || s.sha != a.plan.marker.SkillsSHA {
		return
	}
	s.invoked = nil
	catalog := acpSkillsBrief(s, sessionPlan{kind: sessionFresh}, false)
	a.prompt.full = a.prompt.full[:a.briefEnd] + catalog + a.prompt.full[a.briefEnd:]
	a.briefEnd += len(catalog)
}

// Replace only the generated packet immediately after the complete assignment.
// Later steers, fallback notices and planning instructions must survive the refit.
func (a *attemptRun) refitPiHandoff() error {
	ctx := a.j.ctx
	base := a.portableBase
	if base == "" {
		return ErrContextUnavailable
	}
	before, rest, ok := strings.Cut(a.prompt.full, base)
	if !ok {
		return ErrContextUnavailable
	}
	if strings.HasPrefix(rest, strings.TrimSuffix(handoffPrefix(0), "\n")) {
		_, body, ok := strings.Cut(rest, "\n[")
		if !ok {
			return ErrContextUnavailable
		}
		body = "[" + body
		decoder := json.NewDecoder(strings.NewReader(body))
		var packet json.RawMessage
		if decoder.Decode(&packet) != nil {
			return ErrContextUnavailable
		}
		rest = body[decoder.InputOffset():]
	}
	prompt := a.prompt
	prompt.full = before + base + rest
	recap, err := a.e.portableChatHandoff(ctx, a.t, prompt, *a.effective)
	if err != nil {
		return err
	}
	a.prompt.full = before + base + recap + rest
	return nil
}

// beginTurn settles everything that must precede the first prompt: threshold
// compaction, the pre-turn snapshot, attachments and the usage baseline.
func (a *attemptRun) beginTurn() error {
	e, j, t, p, emp, root, runID, remote, nativeACP := a.e, a.j, a.t, a.p, a.emp, a.root, a.runID, a.remote, a.nativeACP
	e.setPhase(j, "running")
	if thresholdCompactionBoundary(a.plan, t.ID, nativeACP, a.effective) {
		// Use the already-open session, before making it eligible for Steer or
		// taking the usage baseline. Never send task content as part of /compact.
		acpSessionID := ""
		if nativeACP {
			acpSessionID = a.effective.SessionID
		}
		compacting := false
		compacted, compactErr := e.compactBeforePrompt(j.ctx, a.client, t.ID, runID, emp, acpSessionID, a.plan.marker, func() error {
			if !nativeACP && t.ParentID == "" && !a.plan.taskScope && a.plan.kind == sessionNewTurn {
				a.compactBase = a.plan.beforeCompact()
				if a.compactBase == nil {
					return errors.New("Pi auto-compaction stopped: cannot verify original session history")
				}
			}
			compacting = true
			e.setPhase(j, "compacting")
			return nil
		})
		if compactErr != nil {
			a.discardClient = !nativeACP
			return compactErr
		}
		if compacted {
			e.markMemoryRefresh(t.ID, runID)
			e.cacheWindows.forget(runID) // rewritten history misses the cache whatever the gap
		}
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
		if compacting {
			e.setPhase(j, "running")
		}
	}
	// Join the pre-turn Git snapshot before attachments or prompts can mutate the workspace.
	a.waitBeforeSnap()
	// Attachments become real project files (local or SSH) before the prompt
	// that refers to them; the same rule as promptWithAttachments' include.
	a.includeAttachments = j.planning == 0 && a.plan.kind != sessionDelegated && !(remote && emp.IsACPEmployee())
	if a.includeAttachments {
		a.attachmentErrors = e.saveTaskAttachments(j, t, p, root)
		if j.ctx.Err() != nil {
			return j.ctx.Err()
		}
	}
	e.enableSteers(j)
	a.baseline = "not_needed"
	if a.plan.kind == sessionNewTurn || a.plan.kind == sessionDelegated {
		a.baseline = "unknown"
		// Usage of this run excludes earlier turns already in the continued session.
		if base, statsErr := a.client.GetSessionStats(j.ctx); statsErr == nil && base != nil {
			e.baselines.Store(runID, base.Tokens)
			e.usageUncertain.Delete(runID)
			a.baseline = "known"
		}
	}
	return nil
}
