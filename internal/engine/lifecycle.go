package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (e *Engine) execute(j *job) (result error) {
	// Load on a fresh context so even cancellation before the goroutine starts is durable.
	load, cancel := e.cleanupContext()
	t, err := e.store.GetTask(load, j.taskID)
	cancel()
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("task %s not found", j.taskID)
	}
	defer func() {
		if result == nil && j.ctx.Err() == nil {
			return
		}
		cleanup, cancel := e.cleanupContext()
		defer cancel()
		status, rs := core.TaskFailed, core.RunFailed
		summary := "Execution failed before a final result"
		reason := ""
		if result != nil {
			reason = result.Error()
		}
		if j.ctx.Err() != nil {
			status, rs = core.TaskCancelled, core.RunAborted
			summary = "[WIP] Cancelled before execution or while queued; no verified final result"
			reason = j.ctx.Err().Error()
			if errors.Is(result, j.ctx.Err()) {
				result = nil
			}
		}
		h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", summary, "", nil, "", "Inspect workspace; test results not verified", 1)
		result = errors.Join(result, e.store.FinalizeTask(cleanup, t.ID, "", status, rs, summary, reason, h))
	}()
	for {
		if err = j.ctx.Err(); err != nil {
			return err
		}
		if err = e.waitDependencies(j.ctx, t); err != nil {
			return err
		}
		p, getErr := e.store.GetProject(j.ctx, t.ProjectID)
		if getErr != nil {
			return getErr
		}
		if p == nil {
			return fmt.Errorf("project %s not found", t.ProjectID)
		}
		emp, getErr := e.store.GetEmployee(j.ctx, t.AssignedEmployeeID)
		if getErr != nil {
			return getErr
		}
		if emp == nil {
			return fmt.Errorf("employee %s not found", t.AssignedEmployeeID)
		}
		root, getErr := filepath.Abs(p.RootPath)
		if getErr != nil {
			return getErr
		}
		root, getErr = filepath.EvalSymlinks(root)
		if getErr != nil {
			return fmt.Errorf("workspace: %w", getErr)
		}
		info, getErr := os.Stat(root)
		if getErr != nil {
			return getErr
		}
		if !info.IsDir() {
			return errors.New("workspace is not a directory")
		}
		release, getErr := e.acquire(j.ctx, root)
		if getErr != nil {
			return getErr
		}
		attemptErr := e.attempt(j, t, p, emp, root)
		release() // process close and event drain have completed before root/slot release
		if !errors.Is(attemptErr, errYield) {
			return attemptErr
		}
		if err = e.waitChildren(j.ctx, t.ID); err != nil {
			return err
		}
	}
}
func (e *Engine) waitDependencies(ctx context.Context, t *core.Task) error {
	for {
		e.mu.Lock()
		changed := e.changed
		e.mu.Unlock()
		ready := true
		for _, id := range t.DependencyTaskIDs {
			dep, err := e.store.GetTask(ctx, id)
			if err != nil {
				return err
			}
			if dep == nil || dep.ProjectID != t.ProjectID || dep.ParentID != t.ParentID {
				return errors.New("dependency owner mismatch or missing")
			}
			if store.Terminal(dep.Status) && dep.Status != core.TaskCompleted {
				return fmt.Errorf("dependency %s did not complete successfully", id)
			}
			if dep.Status != core.TaskCompleted {
				ready = false
			}
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
func (e *Engine) waitChildren(ctx context.Context, parentID string) error {
	for {
		e.mu.Lock()
		changed := e.changed
		e.mu.Unlock()
		children, err := e.store.ListSubtasks(ctx, parentID)
		if err != nil {
			return err
		}
		ready := true
		for _, child := range children {
			if !store.Terminal(child.Status) {
				ready = false
				break
			}
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
func (e *Engine) attempt(j *job, t *core.Task, p *core.Project, emp *core.Employee, root string) (result error) {
	if err := e.store.UpdateTaskStatus(j.ctx, t.ID, core.TaskRunning); err != nil {
		return err
	}
	runID := core.NewID("run")
	prompt, _, refs, err := e.assemble(j.ctx, t, p, emp, root)
	if err != nil {
		return err
	}
	systemHash, taskHash := sha256.Sum256([]byte(prompt.system)), sha256.Sum256([]byte(prompt.full))
	instructionRefs := append([]instructionSnapshot(nil), prompt.instructions...)
	for i := range instructionRefs {
		instructionRefs[i].Content = ""
	}
	input, _ := json.Marshal(struct {
		Version      int                   `json:"version"`
		TaskID       string                `json:"task_id"`
		InputVersion int                   `json:"input_version"`
		References   []core.InputReference `json:"references"`
		ContextBytes int                   `json:"context_bytes"`
		SystemSHA256 string                `json:"system_sha256"`
		TaskSHA256   string                `json:"task_sha256"`
		Instructions []instructionSnapshot `json:"instruction_snapshots"`
	}{2, t.ID, t.InputVersion, refs, len(prompt.context), fmt.Sprintf("%x", systemHash[:]), fmt.Sprintf("%x", taskHash[:]), instructionRefs})
	run := &core.Run{ID: runID, TaskID: t.ID, EmployeeID: emp.ID, ModelID: emp.ModelID, ThinkingLevel: emp.ThinkingLevel, Status: core.RunStarting, InputPrompt: string(input)}
	if err = e.store.CreateRun(j.ctx, run); err != nil {
		return err
	}
	var client *piruntime.Client
	var setup RunSetup
	var finishEvents func() (string, error)
	finalText := ""
	yielded := false
	// All terminal writes use a timeout created HERE, after the attempt has ended.
	defer func() {
		cleanup, cancel := e.cleanupContext()
		defer cancel()
		var cleanupErr error
		if client != nil {
			if result != nil || j.ctx.Err() != nil || yielded {
				abortErr := client.Abort(cleanup)
				if abortErr != nil && cleanup.Err() != nil {
					cleanupErr = errors.Join(cleanupErr, abortErr)
				}
			}
			cleanupErr = errors.Join(cleanupErr, client.Close())
		}
		wip := ""
		if finishEvents != nil {
			var streamErr error
			wip, streamErr = finishEvents()
			cleanupErr = errors.Join(cleanupErr, streamErr)
		}
		if setup.Cleanup != nil {
			setup.Cleanup()
		}
		e.mu.Lock()
		delete(e.activeRuns, t.ID)
		e.mu.Unlock()
		if yielded && j.ctx.Err() == nil && cleanupErr == nil {
			if err := e.store.FinishRun(cleanup, runID, core.RunAborted, 130, "leader yielded; subprocess closed before worker dispatch"); err != nil {
				result = err
				return
			}
			if err := e.store.UpdateTaskStatus(cleanup, t.ID, core.TaskPending); err != nil {
				result = err
				return
			}
			result = errYield
			return
		}
		status, rs := core.TaskCompleted, core.RunSettled
		reason := ""
		summary := store.BoundText(strings.TrimSpace(finalText), 8192)
		if result != nil || cleanupErr != nil {
			status, rs = core.TaskFailed, core.RunFailed
			reason = fmt.Sprint(errors.Join(result, cleanupErr))
			summary = store.BoundText("Execution failed: "+reason, 8192)
		}
		if j.ctx.Err() != nil {
			status, rs = core.TaskCancelled, core.RunAborted
			reason = j.ctx.Err().Error()
			summary = store.BoundText("[WIP; unverified streaming preview]\n"+wip, 8192)
			if strings.TrimSpace(wip) == "" {
				summary = "[WIP] Cancelled; no streamed text was observed. Inspect workspace before retry."
			}
			result = nil
		}
		unresolved := "Test evidence is model-reported only; engine did not run or verify tests."
		h := outputHandoff(t.ID, emp.ID, summary)
		if status != core.TaskCompleted {
			h.UnresolvedIssues = store.BoundText(unresolved+" "+reason, 2048)
		}
		persistErr := e.store.FinalizeTask(cleanup, t.ID, runID, status, rs, summary, reason, h)
		// FinalizeTask persists the terminal event atomically with task/run/handoff.
		result = errors.Join(result, cleanupErr, persistErr)
	}()
	if e.opts.PrepareRun != nil {
		setup, err = e.opts.PrepareRun(j.ctx, t, p, emp, runID)
		if err != nil {
			return fmt.Errorf("prepare run: %w", err)
		}
	}
	client, err = piruntime.NewClient(piruntime.Config{PiPath: e.opts.PiPath, WorkDir: root, AgentDir: e.opts.AgentDir, SystemPrompt: prompt.system, ExtensionPath: setup.ExtensionPath, Env: setup.Env})
	if err != nil {
		return err
	}
	if err = client.Start(j.ctx); err != nil {
		return fmt.Errorf("start pi: %w", err)
	}
	e.mu.Lock()
	e.activeRuns[t.ID] = client
	e.mu.Unlock()
	if err = e.emit(j.ctx, t.ID, runID, "run_starting", emp.ID); err != nil {
		return err
	}
	effective, err := client.SetModelAndThinking(j.ctx, emp.ProviderID, emp.ModelID, emp.ThinkingLevel)
	if err != nil {
		return fmt.Errorf("model configuration: %w", err)
	}
	if effective == nil {
		return errors.New("model configuration returned no confirmed settings")
	}
	if err = e.store.UpdateRunEffectiveState(j.ctx, runID, effective.ModelID, effective.ThinkingLevel); err != nil {
		return err
	}
	_ = client.SetAutoCompaction(j.ctx, emp.AutoCompact)
	finishEvents = e.streamEvents(client, t.ID, runID, emp)
	disposition, err := client.Prompt(j.ctx, prompt.full)
	if err != nil {
		return err
	}
	if disposition != "accepted" {
		return fmt.Errorf("unexpected prompt disposition %q", disposition)
	}
	waitCtx, waitCancel := context.WithCancel(j.ctx)
	defer waitCancel()
	settled := make(chan error, 1)
	go func() { settled <- client.WaitSettled(waitCtx) }()
	select {
	case <-j.ctx.Done():
		waitCancel()
		<-settled
		return j.ctx.Err()
	case <-j.yield:
		yielded = true
		waitCancel()
		<-settled
		return errYield
	case err = <-settled:
		if err != nil {
			return err
		}
	}
	// A delegate may have arrived with the settle event; it wins over completion.
	select {
	case <-j.yield:
		yielded = true
		return errYield
	default:
	}
	if stats, err := client.GetSessionStats(waitCtx); err == nil && stats != nil && stats.ContextUsage != nil {
		statsPayload, _ := json.Marshal(stats)
		_ = e.emit(waitCtx, t.ID, runID, "context_usage", string(statsPayload))
	}
	finalText, err = client.FinalResult(j.ctx)
	if err != nil {
		return fmt.Errorf("final result: %w", err)
	}
	if strings.TrimSpace(finalText) == "" {
		return errors.New("empty final result")
	}
	return nil
}

// The pump owns WIP text. Its closure joins the goroutine before reading it; deltas
// never feed finalText. UI channels are lossy notifications; SQLite events are replayable.
func (e *Engine) streamEvents(client *piruntime.Client, taskID, runID string, emp *core.Employee) func() (string, error) {
	ch := make(chan piruntime.EventRecord, 256)
	client.SubscribeEvents(ch)
	done := make(chan struct{})
	var wip strings.Builder
	var streamErr error
	go func() {
		defer close(done)
		for rec := range ch {
			kind, payload := "", ""
			if rec.Type == "message_update" {
				var update struct {
					AssistantMessageEvent struct {
						Type  string `json:"type"`
						Delta string `json:"delta"`
					} `json:"assistantMessageEvent"`
				}
				if json.Unmarshal(rec.Raw, &update) == nil && update.AssistantMessageEvent.Type == "text_delta" {
					kind, payload = "text_delta", update.AssistantMessageEvent.Delta
					if wip.Len() < 7800 {
						wip.WriteString(store.BoundText(payload, 7800-wip.Len()))
					}
				}
			} else if rec.Type == "tool_execution_start" || rec.Type == "tool_execution_end" {
				kind, payload = rec.Type, store.BoundText(string(rec.Raw), 8192)
				if rec.Type == "tool_execution_end" {
					go func() {
						statCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
						defer cancel()
						stats, err := client.GetSessionStats(statCtx)
						if err == nil && stats != nil && stats.ContextUsage != nil {
							threshold := 75
							if emp != nil && emp.CompactThreshold > 0 {
								threshold = emp.CompactThreshold
							}
							if emp != nil && emp.AutoCompact && stats.ContextUsage.Percent != nil && *stats.ContextUsage.Percent >= float64(threshold) {
								if res, err := client.Compact(statCtx, "Auto-compact context due to threshold limit"); err == nil && res != nil {
									if b, err := json.Marshal(res); err == nil {
										_ = e.emit(statCtx, taskID, runID, "context_compacted", string(b))
									}
									if fresh, err := client.GetSessionStats(statCtx); err == nil && fresh != nil {
										stats = fresh
									}
								}
							}
							if b, err := json.Marshal(stats); err == nil {
								_ = e.emit(statCtx, taskID, runID, "context_usage", string(b))
							}
						}
					}()
				}
			}
			if kind != "" {
				ctx, cancel := e.cleanupContext()
				err := e.emit(ctx, taskID, runID, kind, payload)
				cancel()
				if err != nil {
					streamErr = errors.Join(streamErr, err)
				}
			}
		}
	}()
	return func() (string, error) {
		client.UnsubscribeEvents(ch)
		close(ch)
		<-done
		return wip.String(), streamErr
	}
}
