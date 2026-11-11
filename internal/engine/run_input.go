package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"botsteam/internal/core"
)

func runInput(t *core.Task, prompt promptPayload, refs []core.InputReference, plan sessionPlan) string {
	systemHash, taskHash := sha256.Sum256([]byte(prompt.system)), sha256.Sum256([]byte(prompt.full))
	instructions := append([]instructionSnapshot(nil), prompt.instructions...)
	for i := range instructions {
		instructions[i].Content = ""
	}
	input, _ := json.Marshal(struct {
		Version       int                   `json:"version"`
		TaskID        string                `json:"task_id"`
		InputVersion  int                   `json:"input_version"`
		References    []core.InputReference `json:"references"`
		ContextBytes  int                   `json:"context_bytes"`
		SystemSHA256  string                `json:"system_sha256"`
		TaskSHA256    string                `json:"task_sha256"`
		Instructions  []instructionSnapshot `json:"instruction_snapshots"`
		SessionMode   string                `json:"session_mode"`
		SessionReason string                `json:"session_reason"`
		WorkItemID    string                `json:"work_item_id"`
		PromptBytes   int                   `json:"prompt_bytes"`
	}{2, t.ID, t.InputVersion, refs, len(prompt.context), fmt.Sprintf("%x", systemHash), fmt.Sprintf("%x", taskHash), instructions, plan.mode(), plan.reason, plan.workItemID, len(prompt.full)})
	return string(input)
}

func (e *Engine) emitPromptInput(ctx context.Context, taskID, runID string, round int, prompt string, refs []core.InputReference) error {
	hash := sha256.Sum256([]byte(prompt))
	data, _ := json.Marshal(struct {
		Round      int                   `json:"round"`
		SHA        string                `json:"task_sha256"`
		Bytes      int                   `json:"prompt_bytes"`
		References []core.InputReference `json:"references"`
	}{round, fmt.Sprintf("%x", hash), len(prompt), refs})
	return e.emit(ctx, taskID, runID, "run_prompt_input", string(data))
}
