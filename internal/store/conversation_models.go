package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"botsteam/internal/core"
)

var ErrConversationModelRevision = errors.New("conversation model settings changed; reload before saving")
var ErrConversationModelReadOnly = errors.New("archived or Loop conversations cannot change model settings")
var ErrInvalidModelSelection = errors.New("invalid conversation model selection")

func validateModelSelection(selection *core.ModelSelection) error {
	if selection == nil {
		return nil
	}
	values := []string{selection.ProviderID, selection.ModelID}
	if selection.ThinkingLevel != "" {
		values = append(values, selection.ThinkingLevel)
	}
	for _, value := range values {
		if value == "" || len(value) > 1024 || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00\r\n") {
			return ErrInvalidModelSelection
		}
	}
	return nil
}

// UpdateConversationModel changes one root Bot's override, not its global profile.
// A nil selection restores inheritance. The returned revision is the exact commit.
func (s *Store) UpdateConversationModel(ctx context.Context, id, projectID, employeeID string, revision int, selection *core.ModelSelection) (*core.Conversation, error) {
	if employeeID == "" || len(employeeID) > 128 || revision < 0 {
		return nil, ErrInvalidModelSelection
	}
	if selection != nil && selection.ThinkingLevel == "" {
		return nil, ErrInvalidModelSelection
	}
	if err := validateModelSelection(selection); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	c, err := scanConversation(tx.QueryRowContext(ctx, `SELECT `+conversationColumns+conversationStats+` FROM conversations c WHERE c.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && c.ProjectID != projectID {
		return nil, ErrConversationNotFound
	}
	if err != nil {
		return nil, err
	}
	if c.Archived || c.LoopID != "" {
		return nil, ErrConversationModelReadOnly
	}
	if c.ModelRevision != revision {
		return nil, ErrConversationModelRevision
	}
	// Clearing a stale override remains possible. A new override is a model
	// preference of an already dispatchable Bot, not a way to enable one.
	if selection != nil {
		if _, err := dispatchEmployee(ctx, tx, employeeID); err != nil {
			return nil, err
		}
	}
	var isolated bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_execution WHERE conversation_id=? AND mode='managed_worktree')`, id).Scan(&isolated); err != nil {
		return nil, err
	}
	if isolated {
		if err = checkExecutionModel(ctx, tx, employeeID, "", selection); err != nil {
			return nil, err
		}
	}
	if c.ModelOverrides == nil {
		c.ModelOverrides = map[string]core.ModelSelection{}
	}
	if selection == nil {
		delete(c.ModelOverrides, employeeID)
	} else {
		c.ModelOverrides[employeeID] = *selection
	}
	if len(c.ModelOverrides) > 256 {
		return nil, ErrInvalidModelSelection
	}
	raw, err := json.Marshal(c.ModelOverrides)
	if err != nil {
		return nil, err
	}
	c.ModelRevision++
	if _, err = tx.ExecContext(ctx, `INSERT INTO conversation_model_settings(conversation_id,models_json,revision) VALUES(?,?,?) ON CONFLICT(conversation_id) DO UPDATE SET models_json=excluded.models_json,revision=excluded.revision`, id, string(raw), c.ModelRevision); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return c, nil
}

// Snapshot in the task-creation transaction. Members never inherit the Leader's
// override, and later conversation edits cannot switch an existing task's model.
func freezeConversationModelTx(ctx context.Context, tx *sql.Tx, task *core.Task) error {
	if task.ParentID != "" || task.Channel != core.ChannelProject || task.ConversationID == "" {
		return nil
	}
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT models_json FROM conversation_model_settings WHERE conversation_id=?`, task.ConversationID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var selections map[string]core.ModelSelection
	if err = json.Unmarshal([]byte(raw), &selections); err != nil {
		return err
	}
	selection, ok := selections[task.AssignedEmployeeID]
	if !ok {
		return nil
	}
	if err = validateModelSelection(&selection); err != nil {
		return err
	}
	if selection.FastMode == nil {
		var emp core.Employee
		if err := tx.QueryRowContext(ctx, `SELECT provider_id, model_id, service_tier='fast' FROM employees WHERE id=?`, task.AssignedEmployeeID).Scan(&emp.ProviderID, &emp.ModelID, &emp.FastMode); err != nil {
			return err
		}
		selection.FastMode = new(selection.EffectiveFastMode(&emp))
	}
	data, err := json.Marshal(selection)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO task_model_snapshots(task_id,selection_json) VALUES(?,?)`, task.ID, string(data))
	return err
}

func (s *Store) TaskModelSelection(ctx context.Context, taskID string) (*core.ModelSelection, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT selection_json FROM task_model_snapshots WHERE task_id=?`, taskID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var selection core.ModelSelection
	if err = json.Unmarshal([]byte(raw), &selection); err != nil {
		return nil, err
	}
	return &selection, validateModelSelection(&selection)
}
