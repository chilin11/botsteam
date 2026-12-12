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

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// prepareMainHandover branches only the latest settled root chat's Pi history,
// never a member's work-item history. It runs after root-turn and workspace
// fences have acquired exclusive ownership. Histories are Bot-scoped, so a
// Provider/model switch keeps the same Bot history; a legacy model-scoped
// history is copied into the Bot location once and left untouched.
func (e *Engine) prepareMainHandover(ctx context.Context, t *core.Task, p *core.Project, emp *core.Employee, plan sessionPlan, namespace string) (sessionPlan, error) {
	if epoch := e.privateMemoryEpoch(ctx, t.ProjectID); epoch != 0 {
		return isolateMemoryHistory(plan, epoch), nil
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
		if candidate.ReadOnly {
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
			return plan, nil
		}
		candidateEmployee, getErr := e.store.GetEmployee(ctx, candidate.AssignedEmployeeID)
		if getErr != nil {
			return plan, getErr
		}
		if candidateEmployee == nil {
			return plan, errors.New("previous main Bot is unavailable; its session cannot be safely inherited")
		}
		// History lookup is not dispatch. The former Bot may be disabled or no
		// longer configured; findRootHistory also probes snapshots and recorded Runs.
		found := false
		source, found, getErr = e.findRootHistory(ctx, namespace, candidate, p, candidateEmployee)
		if getErr != nil {
			return plan, getErr
		}
		if !found {
			// Pi started but was stopped before any prompt reached it (for example
			// during pre-prompt threshold compaction): no checkpoint and no history
			// exist, so the earlier turn still owns the conversation.
			sent, sentErr := e.store.TaskSentPrompt(ctx, candidate.ID)
			if sentErr != nil {
				return plan, sentErr
			}
			if !sent {
				continue
			}
			if direct {
				// A standalone Direct chat has no "new conversation" escape; keep the
				// Bot's own retained history (or a fresh one) rather than wedge it.
				return plan, nil
			}
			return plan, errors.New("previous main conversation history is unavailable; start a new conversation rather than silently losing context")
		}
		previous = candidate
		break
	}
	if previous == nil {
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
