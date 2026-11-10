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
// fences have acquired exclusive ownership; legacy files are left untouched.
func (e *Engine) prepareMainHandover(ctx context.Context, t *core.Task, p *core.Project, emp *core.Employee, plan sessionPlan, namespace string) (sessionPlan, error) {
	if e.opts.SessionDir == "" || t.ParentID != "" || t.Kind != "" || t.Channel != core.ChannelProject || t.ConversationID == "" || plan.taskScope {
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
	for _, prior := range priors {
		candidate, getErr := e.store.GetTask(ctx, prior.TaskID)
		if getErr != nil {
			return plan, getErr
		}
		if candidate == nil || candidate.ParentID != "" || candidate.ProjectID != t.ProjectID || candidate.ConversationID != t.ConversationID || !store.Terminal(candidate.Status) {
			return plan, errors.New("previous main conversation turn is unavailable")
		}
		run, getErr := e.store.GetLatestRunByTask(ctx, candidate.ID)
		if getErr != nil {
			return plan, getErr
		}
		if run != nil {
			previous = candidate
			break
		}
	}
	if previous == nil {
		return plan, nil
	}
	if plan.marker.TaskID == previous.ID && plan.file != "" {
		return plan, nil
	}
	previousEmployee, err := e.store.GetEmployee(ctx, previous.AssignedEmployeeID)
	if err != nil {
		return plan, err
	}
	if previousEmployee == nil {
		return plan, errors.New("previous main Bot is unavailable; its session cannot be safely inherited")
	}
	previousEmployee, err = e.resolveTaskEmployeeModel(ctx, p, previousEmployee, previous)
	if err != nil {
		return plan, err
	}
	key := "c-" + shortHash(previous.ConversationID, previousEmployee.ID, previousEmployee.ProviderID, previousEmployee.ModelID)
	source := e.loadPlan(namespace+key, false, previous, false)
	if source.marker.TaskID != previous.ID || source.file == "" || source.kind != sessionDelegated {
		return plan, errors.New("previous main conversation history is unavailable; start a new conversation rather than silently losing context")
	}
	if err = e.forkMainSession(source, plan.dir); err != nil {
		return plan, fmt.Errorf("main conversation handover: %w", err)
	}
	plan = e.loadPlan(namespace+"c-"+shortHash(t.ConversationID, emp.ID, emp.ProviderID, emp.ModelID), false, t, false)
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
