package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

// Token economy (modelled on PI-Desktop: one long-lived Pi session per chat).
//
// Before this, every user message and every Leader resume started a brand-new
// ephemeral Pi session: the model re-read the project and its prompt-cache prefix
// was cold. Root work now continues ONE private persisted Pi session per chat:
//   - project conversation: conversation + member + model
//   - direct Bot chat:      project + member + model
//   - Leader turn without a conversation: the task itself (removed when done)
// Each later turn only appends the new request, so the whole earlier history is
// a cached prefix. Delegated members keep fresh isolated sessions by design.

type sessionKind int

const (
	sessionNone      sessionKind = iota
	sessionFresh                 // first turn: full task context
	sessionNewTurn               // continuing chat: only the new request
	sessionDelegated             // same Leader task after delegation: only deliveries
)

type sessionPlan struct {
	dir, id, file string
	kind          sessionKind
	taskScope     bool // removed when the task ends
	marker        sessionMarker
}

// sessionMarker remembers what the session already contains so a new turn can
// skip unchanged context (team directory, project rules).
type sessionMarker struct {
	TaskID    string `json:"task_id"`
	TeamSHA   string `json:"team_sha,omitempty"`
	RulesSHA  string `json:"rules_sha,omitempty"`
	UpdatedAt string `json:"updated_at"`
}

const markerFile = "botsteam-turn.json"

// sessionRetention bounds how long an idle chat session is kept on disk.
var sessionRetention = 7 * 24 * time.Hour

func shortHash(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:10])
}

func safeSessionName(id string) bool {
	if id == "" || len(id) > 60 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func (e *Engine) planSession(ctx context.Context, t *core.Task, emp *core.Employee) sessionPlan {
	if e.opts.SessionDir == "" || emp == nil || t.ParentID != "" || t.Kind != "" {
		return sessionPlan{}
	}
	leaderTurn := emp.Role == "leader" && t.Mode == core.ModeLeader
	key, taskScope := "", false
	switch {
	case t.Channel == core.ChannelDirect:
		key = "d-" + shortHash(t.ProjectID, emp.ID, emp.ProviderID, emp.ModelID)
		if p, err := e.store.GetProject(ctx, t.ProjectID); err != nil {
			return sessionPlan{} // fail fresh, never reconnect an unverified generation
		} else if core.IsDirectorylessProject(p) {
			key = "d-" + shortHash(t.ProjectID, emp.ID, emp.ProviderID, emp.ModelID, core.DirectorylessSessionGeneration(p))
		}
	case t.ConversationID != "":
		key = "c-" + shortHash(t.ConversationID, emp.ID, emp.ProviderID, emp.ModelID)
	case leaderTurn && safeSessionName(t.ID):
		key, taskScope = "t-"+t.ID, true
	default:
		return sessionPlan{}
	}
	plan := e.loadPlan(key, taskScope, t)
	// A previous turn of this chat still waiting for its members owns the shared
	// session; this turn must not interleave with it, so it gets its own session.
	if plan.kind == sessionNewTurn && plan.marker.TaskID != "" {
		if prev, err := e.store.GetTask(ctx, plan.marker.TaskID); err == nil && prev != nil && !store.Terminal(prev.Status) && safeSessionName(t.ID) {
			plan = e.loadPlan("t-"+t.ID, true, t)
		}
	}
	return plan
}

func (e *Engine) loadPlan(key string, taskScope bool, t *core.Task) sessionPlan {
	plan := sessionPlan{dir: filepath.Join(e.opts.SessionDir, key), id: "bt-" + key, kind: sessionFresh, taskScope: taskScope}
	entries, err := os.ReadDir(plan.dir)
	if err != nil {
		return plan
	}
	sessionFile := ""
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".jsonl") {
			sessionFile = filepath.Join(plan.dir, entry.Name())
		}
	}
	if sessionFile == "" {
		return plan
	}
	if raw, err := os.ReadFile(filepath.Join(plan.dir, markerFile)); err == nil {
		_ = json.Unmarshal(raw, &plan.marker)
	}
	if plan.marker.TaskID == "" {
		// A session that never received a full first turn cannot be continued.
		_ = os.RemoveAll(plan.dir)
		return plan
	}
	plan.file = sessionFile
	plan.kind = sessionNewTurn
	if plan.marker.TaskID == t.ID {
		plan.kind = sessionDelegated
	}
	return plan
}

func (p sessionPlan) writeMarker(m sessionMarker) {
	if p.dir == "" {
		return
	}
	m.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	raw, _ := json.Marshal(m)
	_ = os.WriteFile(filepath.Join(p.dir, markerFile), raw, 0o600)
}

// pruneSessions runs at startup: task-scoped sessions of finished tasks and chat
// sessions idle longer than sessionRetention are removed.
func (e *Engine) pruneSessions(ctx context.Context) {
	if e.opts.SessionDir == "" {
		return
	}
	entries, err := os.ReadDir(e.opts.SessionDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !safeSessionName(name) {
			continue
		}
		dir := filepath.Join(e.opts.SessionDir, name)
		if taskID, ok := strings.CutPrefix(name, "t-"); ok {
			task, err := e.store.GetTask(ctx, taskID)
			if err == nil && (task == nil || store.Terminal(task.Status)) {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > sessionRetention {
			_ = os.RemoveAll(dir)
		}
	}
}

// promptCacheKey is stable per member, model and fixed system prompt, so every
// run of that member shares the cached tools+system prefix instead of starting
// cold with a per-session key. It never contains task or project data.
func promptCacheKey(emp *core.Employee, system string) string {
	return "bt-" + shortHash(emp.ID, emp.ProviderID, emp.ModelID, system)
}

func contextHashes(prompt promptPayload, team []teamMember) (teamSHA, rulesSHA string) {
	t, _ := json.Marshal(team)
	r, _ := json.Marshal(prompt.instructions)
	return shortHash(string(t)), shortHash(string(r))
}

const resumeInstruction = `Delegated work has settled. This continues your same session: everything you already inspected and decided is above. Integrate the deliveries below. Do not re-read files you already read or re-explore the project; open a file only if a delivery changed it AND a final check needs its exact content. Run only the relevant final checks, then report. Never repeat, replace or re-delegate interrupted work unless the user asks.`

const newTurnInstruction = `New user request in this same conversation. Your earlier turns, the files you inspected and your decisions are above: reuse them, inspect only what may have changed since, and do not re-explore the project. Earlier turns' delegated work is already settled.`

// resumePrompt is the only new input of a resumed Leader session: child
// statuses and bounded deliveries, without repeating the original task context.
func (e *Engine) resumePrompt(ctx context.Context, task *core.Task) (string, error) {
	rows, err := e.childrenWithDeliveries(ctx, task.ID)
	if err != nil {
		return "", err
	}
	deliveries, omitted := readyDeliveries(rows)
	children := []childState{}
	for _, child := range rows {
		children = append(children, childState{child.ID, child.AssignedEmployeeID, child.Status, child.Title, child.Control})
	}
	control, err := e.store.TaskControl(ctx, task.ID)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(struct {
		Children          []childState      `json:"delegated_task_statuses"`
		Deliveries        []childDelivery   `json:"ready_child_deliveries,omitempty"`
		OmittedDeliveries []string          `json:"omitted_delivery_task_ids,omitempty"`
		Control           *core.TaskControl `json:"task_control,omitempty"`
	}{children, deliveries, omitted, control})
	if err != nil {
		return "", err
	}
	return resumeInstruction + "\n\nDelegation update (JSON):\n" + string(data) + "\n", nil
}

// newTurnPrompt continues a chat session with only what is new: the request and
// its task identity, plus team directory / project rules only when they changed.
func newTurnPrompt(task *core.Task, prompt promptPayload, team []teamMember, reviewGate string, control *core.TaskControl, marker sessionMarker) string {
	teamSHA, rulesSHA := contextHashes(prompt, team)
	update := struct {
		Team         []teamMember          `json:"team_directory,omitempty"`
		ReviewGate   string                `json:"review_gate_member_id,omitempty"`
		Instructions []instructionSnapshot `json:"project_instruction_snapshots,omitempty"`
		TaskID       string                `json:"task_id"`
		InputVersion int                   `json:"input_version"`
		Handoff      *core.HandoffContract `json:"upstream_handoff,omitempty"`
		Control      *core.TaskControl     `json:"task_control,omitempty"`
	}{TaskID: task.ID, InputVersion: task.InputVersion, Handoff: task.InputHandoff, Control: control}
	if len(team) > 0 && teamSHA != marker.TeamSHA {
		update.Team, update.ReviewGate = team, reviewGate // membership changed since the session began
	}
	if rulesSHA != marker.RulesSHA {
		update.Instructions = prompt.instructions // project rule files changed
		if update.Instructions == nil {
			update.Instructions = []instructionSnapshot{}
		}
	}
	data, _ := json.Marshal(update)
	return newTurnInstruction + "\n\nTask-local update (JSON):\n" + string(data) + "\n\n" + fmt.Sprintf("Task goal: %s\n%s\n", task.Title, task.Description)
}

// runStats reports only this run's usage when the session was continued.
func (e *Engine) runStats(runID string, stats *piruntime.SessionStats) *piruntime.SessionStats {
	if base, ok := e.baselines.Load(runID); ok {
		return subtractBaseline(stats, base.(piruntime.TokenCounts))
	}
	return stats
}

// subtractBaseline makes per-run usage exclude earlier turns of a continued session.
func subtractBaseline(stats *piruntime.SessionStats, base piruntime.TokenCounts) *piruntime.SessionStats {
	if stats == nil || base == (piruntime.TokenCounts{}) {
		return stats
	}
	out := *stats
	sub := func(a, b int) int {
		if a < b {
			return 0
		}
		return a - b
	}
	out.Tokens = piruntime.TokenCounts{Input: sub(stats.Tokens.Input, base.Input), Output: sub(stats.Tokens.Output, base.Output), CacheRead: sub(stats.Tokens.CacheRead, base.CacheRead), CacheWrite: sub(stats.Tokens.CacheWrite, base.CacheWrite), Total: sub(stats.Tokens.Total, base.Total)}
	return &out
}
