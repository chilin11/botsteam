package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

var errMainHandover = errors.New("cannot verify the previous conversation history; start a new conversation to avoid losing context")

// Session forks rebind the header, not the body. Compare the entire history
// across preflight, process shutdown and the later handover, not just its size.
func (plan sessionPlan) recoveryDigest() string {
	if plan.file != "" {
		if base := plan.beforeCompact(); base != nil {
			return base.digest
		}
	}
	return ""
}

// Validate on rejection only: an unchanged but malformed or empty log is
// not evidence that the previous context can be restored.
func (plan sessionPlan) validRecoveryHistory() bool {
	f, header, end := plan.piHistory()
	if f == nil {
		return false
	}
	defer f.Close()
	reader := bufio.NewReader(io.NewSectionReader(f, header, end-header))
	user := false
	for {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			return len(line) == 0 && user
		}
		if err != nil || !json.Valid(line) {
			return false
		}
		if !user && piEntryDigest(line) != "" {
			user = true
		}
	}
}

const portablePiReason = "acp_to_pi"

// Checkpoints from before native IDs were recorded are recognized by agy's own
// sidecar beside a header-only JSONL, never by the missing ID alone: a Pi log
// cut down to its header must still fail closed.
func (plan sessionPlan) acpHistory() bool {
	if plan.marker.ACPSessionID != "" {
		return true
	}
	f, header, end := plan.piHistory()
	if f == nil {
		return false
	}
	defer f.Close()
	if end != header || plan.marker.PiWitness != nil {
		return false
	}
	entries, err := os.ReadDir(plan.dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), filepath.Base(f.Name())+".") && strings.HasSuffix(entry.Name(), ".acp.json") {
			return true
		}
	}
	return false
}

// ACP creates a JSONL session header too. Its actual history lives in agy,
// not in that file. Only a matching, checked ACP checkpoint proves the switch.
func crossRuntimePlan(plan, source sessionPlan, toACP bool) (sessionPlan, error) {
	f, header, end := source.piHistory()
	if f == nil {
		return plan, errors.New("invalid native handover checkpoint")
	}
	defer f.Close()
	if toACP {
		if end <= header || source.marker.PiWitness != nil && !source.hasPiHistory() {
			return plan, errors.New("previous Pi history is unavailable")
		}
	} else if source.marker.SessionID != source.id || source.marker.PiWitness != nil || end != header {
		return plan, errors.New("ambiguous native history at ACP handover")
	}
	plan.coldPiSession()
	plan.reason = "pi_to_acp"
	if !toACP {
		plan.reason = portablePiReason
	}
	return plan, nil
}

// prepareMainHandover branches only the latest settled root chat's Pi history,
// never a member's work-item history. It runs after root-turn and workspace
// fences have acquired exclusive ownership. Histories are Bot-scoped, so a
// Provider/model switch keeps the same Bot history; a legacy model-scoped
// history is copied into the Bot location once and left untouched.
func (e *Engine) prepareMainHandover(ctx context.Context, t *core.Task, p *core.Project, emp *core.Employee, plan sessionPlan, namespace string) (sessionPlan, error) {
	epoch := e.privateMemoryEpoch(ctx, t.ProjectID)
	if epoch != 0 {
		plan = isolateMemoryHistory(plan, epoch)
		if plan.kind != sessionNewTurn {
			return plan, nil
		}
	}
	if e.opts.SessionDir == "" || t.ParentID != "" || t.Kind != "" || t.ReadOnly || plan.taskScope {
		return plan, nil
	}
	direct := t.Channel == core.ChannelDirect
	if !direct && (t.Channel != core.ChannelProject || t.ConversationID == "") {
		return plan, nil
	}
	// A yielded Leader resumes its own current task, not an older root.
	if plan.marker.TaskID == t.ID {
		return plan, nil
	}
	priors, err := e.store.PriorTurns(ctx, t, 64)
	if err != nil {
		return plan, err
	}
	var recovery store.RejectedPrompt
	var previous *core.Task
	var source sessionPlan
	for _, prior := range priors {
		candidate, getErr := e.store.GetTask(ctx, prior.TaskID)
		if getErr != nil {
			return plan, getErr
		}
		sameChat := candidate != nil && candidate.ConversationID == t.ConversationID
		if direct {
			sameChat = candidate != nil && candidate.Channel == core.ChannelDirect && candidate.AssignedEmployeeID == t.AssignedEmployeeID
		}
		if candidate == nil || candidate.ParentID != "" || candidate.ProjectID != t.ProjectID || !sameChat || !store.Terminal(candidate.Status) {
			return plan, errors.New("previous main conversation turn is unavailable")
		}
		// A read-only continuation is an isolated root. Its prompt was sent,
		// but it deliberately has no main-session history to hand over.
		if candidate.ReadOnly || (epoch != 0 && candidate.AssignedEmployeeID != t.AssignedEmployeeID) {
			continue
		}
		run, getErr := e.store.GetLatestRunByTask(ctx, candidate.ID)
		if getErr != nil {
			return plan, getErr
		}
		if run == nil {
			continue
		}
		// A turn none of whose Runs confirmed Pi startup (e.g. its provider was
		// deleted, or it was stopped while starting) sent no prompt and wrote no
		// history; inheriting it would wedge the chat. Any started Run — even an
		// earlier one of a yielded task — keeps the turn as the source.
		started, getErr := e.store.TaskStartedPi(ctx, candidate.ID)
		if getErr != nil {
			return plan, getErr
		}
		if !started {
			continue
		}
		if plan.marker.TaskID == candidate.ID && plan.file != "" {
			if recovery.History != "" && (candidate.ID != recovery.PreviousTask || plan.recoveryDigest() != recovery.History) {
				return plan, errMainHandover
			}
			if epoch == 0 && plan.acpHistory() != emp.IsACPEmployee() {
				return crossRuntimePlan(plan, plan, emp.IsACPEmployee())
			}
			return plan, nil
		}
		// A private epoch can resume only its own Bot's exact checkpoint. Still
		// verify every intervening failed turn, but never search legacy histories.
		found := false
		if epoch == 0 {
			candidateEmployee, getErr := e.store.GetEmployee(ctx, candidate.AssignedEmployeeID)
			if getErr != nil {
				return plan, getErr
			}
			if candidateEmployee == nil {
				return plan, errors.New("previous main Bot is unavailable; its session cannot be safely inherited")
			}
			// History lookup is not dispatch. The former Bot may be disabled or no
			// longer configured; findRootHistory also probes snapshots and recorded Runs.
			source, found, getErr = e.findRootHistory(ctx, namespace, candidate, p, candidateEmployee)
			if getErr != nil {
				return plan, getErr
			}
		}
		if !found {
			unsent, proof, readErr := e.store.UnsentTurn(ctx, candidate.ID)
			if readErr != nil {
				return plan, readErr
			}
			if unsent && candidate.Status != core.TaskCompleted && candidate.Status != core.TaskInterrupted {
				if proof.History != "" {
					if recovery.History != "" && recovery != proof {
						return plan, errMainHandover
					}
					recovery = proof
				}
				continue
			}
			return plan, errMainHandover
		}
		if recovery.History != "" && (candidate.ID != recovery.PreviousTask || source.recoveryDigest() != recovery.History) {
			return plan, errMainHandover
		}
		if source.acpHistory() != emp.IsACPEmployee() {
			return crossRuntimePlan(plan, source, emp.IsACPEmployee())
		}
		previous = candidate
		break
	}
	if previous == nil {
		if epoch != 0 || recovery.History != "" || len(priors) == 64 {
			return plan, errMainHandover
		}
		return plan, nil
	}
	if err = e.forkMainSession(source, plan.dir); err != nil {
		return plan, fmt.Errorf("main conversation handover: %w", err)
	}
	plan = e.loadPlan(namespace+rootSessionKey(t, p, emp.ID), false, t, false)
	if plan.kind != sessionNewTurn || plan.marker.TaskID != previous.ID || plan.file == "" {
		return plan, errors.New("main conversation handover checkpoint is unavailable")
	}
	plan.reason = "main_handover"
	return plan, nil
}

func (e *Engine) forkMainSession(source sessionPlan, destination string) error {
	in, err := os.Open(source.file)
	if err != nil {
		return err
	}
	defer in.Close()
	reader := bufio.NewReaderSize(in, 64*1024)
	header, err := reader.ReadSlice('\n')
	if err != nil {
		return errors.New("invalid source session header")
	}
	var fields map[string]json.RawMessage
	var identity struct{ Type, ID string }
	if json.Unmarshal(header, &fields) != nil || json.Unmarshal(header, &identity) != nil || identity.Type != "session" || identity.ID != source.id {
		return errors.New("source session identity mismatch")
	}
	newID := core.NewID("bt")
	fields["id"], _ = json.Marshal(newID)
	encoded, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(destination, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(destination, ".handover-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(append(encoded, '\n')); err == nil {
		_, err = io.Copy(tmp, reader)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	file := filepath.Join(destination, "history_"+newID+".jsonl")
	if err = os.Rename(tmp.Name(), file); err != nil {
		return err
	}
	checkpoint := sessionPlan{dir: destination, id: newID}
	if err = checkpoint.writeMarker(source.marker); err != nil {
		return err
	}
	return nil
}
