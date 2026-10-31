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

// Root chats keep one private persisted Pi session per conversation/direct Bot.
// Delegated members only share history within one Leader task, Bot and model;
// rework can reuse that prefix while it is recent. A new Leader task, changed
// system prompt or hour of inactivity starts fresh instead of cold-writing a
// previous round's full tool history. Concurrent assignments stay task-private.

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

	release func() // shared member history is exclusively owned until Pi teardown
}

// sessionMarker remembers what the session already contains so a new turn can
// skip unchanged context (team directory, project rules).
type sessionMarker struct {
	TaskID    string `json:"task_id"`
	SessionID string `json:"session_id,omitempty"`
	TeamSHA   string `json:"team_sha,omitempty"`
	RulesSHA  string `json:"rules_sha,omitempty"`
	UpdatedAt string `json:"updated_at"`
}

const markerFile = "botsteam-turn.json"

// sessionRetention bounds how long an idle chat session is kept on disk.
var sessionRetention = 7 * 24 * time.Hour

// This is a local reuse ceiling, not a guarantee of a provider cache hit.
const memberSessionIdleLimit = time.Hour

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
	if e.opts.SessionDir == "" || emp == nil || t.Kind != "" || !safeSessionName(t.ID) {
		return sessionPlan{}
	}
	leaderTurn := emp.Role == "leader" && t.Mode == core.ModeLeader
	key, taskScope := "", false
	var release func()
	switch {
	case t.ParentID != "":
		if !safeSessionName(t.ID) {
			return sessionPlan{}
		}
		leading := leaderTurn && core.AllowsToolCapability(emp.ToolCapabilities, "planning")
		key = "w-" + shortHash(t.ProjectID, t.ConversationID, t.ParentID, emp.ID, emp.ProviderID, emp.ModelID, systemPrompt(emp, leading))
		dir := filepath.Join(e.opts.SessionDir, key)
		// Claim BEFORE loadPlan: a second worker must never remove/read a half-
		// initialized shared session or append to the same JSONL concurrently.
		if _, busy := e.workerSessions.LoadOrStore(dir, t.ID); busy {
			key, taskScope = "t-"+t.ID, true
		} else {
			release = func() { e.workerSessions.CompareAndDelete(dir, t.ID) }
		}
	case t.Channel == core.ChannelDirect:
		key = "d-" + shortHash(t.ProjectID, emp.ID, emp.ProviderID, emp.ModelID)
		if p, err := e.store.GetProject(ctx, t.ProjectID); err != nil {
			return sessionPlan{}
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
	// A previous unfinished turn still owns its history, even across a Leader yield.
	if plan.kind == sessionNewTurn && plan.marker.TaskID != "" {
		if prev, err := e.store.GetTask(ctx, plan.marker.TaskID); err != nil || (prev != nil && !store.Terminal(prev.Status)) {
			plan = e.loadPlan("t-"+t.ID, true, t)
		}
	}
	if t.ParentID != "" && plan.marker.TaskID != "" && plan.memberExpired(time.Now()) {
		// Keep previous JSONL files for inspection. A different ID also starts a
		// new history on remote hosts, without deleting or rewriting their files.
		plan.id, plan.file, plan.kind, plan.marker = core.NewID("bt"), "", sessionFresh, sessionMarker{}
	}
	plan.release = release
	return plan
}

func (e *Engine) loadPlan(key string, taskScope bool, t *core.Task) sessionPlan {
	plan := sessionPlan{dir: filepath.Join(e.opts.SessionDir, key), id: "bt-" + key, kind: sessionFresh, taskScope: taskScope}
	entries, err := os.ReadDir(plan.dir)
	if err != nil {
		return plan
	}
	if raw, err := os.ReadFile(filepath.Join(plan.dir, markerFile)); err == nil {
		_ = json.Unmarshal(raw, &plan.marker)
	}
	if plan.marker.SessionID != "" {
		if !safeSessionName(plan.marker.SessionID) {
			plan.id, plan.marker = core.NewID("bt"), sessionMarker{}
			return plan
		}
		plan.id = plan.marker.SessionID
	}
	sessionFile := ""
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		if plan.marker.SessionID != "" && !strings.HasSuffix(entry.Name(), "_"+plan.id+".jsonl") {
			continue // rolled-over histories must never be selected again
		}
		sessionFile = filepath.Join(plan.dir, entry.Name())
	}
	if sessionFile == "" {
		// Remote sessions only have a local checkpoint, but still need their ID
		// and activity time to select/expire the remote history correctly.
		return plan
	}
	if plan.marker.TaskID == "" {
		// An uncheckpointed history may be incomplete; preserve it, start anew.
		plan.id = core.NewID("bt")
		return plan
	}
	plan.file = sessionFile
	plan.kind = sessionNewTurn
	if plan.marker.TaskID == t.ID {
		plan.kind = sessionDelegated
	}
	return plan
}

func (p sessionPlan) memberExpired(now time.Time) bool {
	lastUsed, err := time.Parse(time.RFC3339Nano, p.marker.UpdatedAt)
	if err != nil {
		return true // unknown age is not evidence of a warm cache
	}
	if p.file != "" {
		info, err := os.Stat(p.file)
		if err != nil {
			return true
		}
		if info.ModTime().After(lastUsed) {
			lastUsed = info.ModTime()
		}
	}
	return lastUsed.After(now) || now.Sub(lastUsed) >= memberSessionIdleLimit
}

func (p sessionPlan) writeMarker(m sessionMarker) error {
	if p.dir == "" {
		return nil
	}
	m.SessionID = p.id
	m.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(p.dir, ".turn-*") // private 0600, replace atomically
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err = file.Write(raw); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(p.dir, markerFile))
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
		if info, err := entry.Info(); err == nil {
			lastUsed, err := sessionLastActivity(dir, info.ModTime())
			if err == nil && time.Since(lastUsed) > sessionRetention {
				_ = os.RemoveAll(dir)
			}
		}
	}
}

// Rewriting an existing JSONL does not touch its parent's mtime. Prefer the
// newest checkpoint/history activity, retaining unreadable or malformed history.
func sessionLastActivity(dir string, lastUsed time.Time) (time.Time, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return lastUsed, err
	}
	for _, entry := range entries {
		if entry.Name() != markerFile && !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		if !entry.Type().IsRegular() {
			return lastUsed, fmt.Errorf("unexpected session file type")
		}
		info, err := entry.Info()
		if err != nil {
			return lastUsed, err
		}
		if info.ModTime().After(lastUsed) {
			lastUsed = info.ModTime()
		}
		if entry.Name() == markerFile {
			raw, err := os.ReadFile(filepath.Join(dir, markerFile))
			var marker sessionMarker
			if err != nil {
				return lastUsed, err
			}
			if err = json.Unmarshal(raw, &marker); err != nil {
				return lastUsed, err
			}
			if marker.UpdatedAt != "" {
				updated, err := time.Parse(time.RFC3339Nano, marker.UpdatedAt)
				if err != nil {
					return lastUsed, err
				}
				if updated.After(lastUsed) {
					lastUsed = updated
				}
			}
		}
	}
	return lastUsed, nil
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
	takeovers, omittedTakeovers, err := e.takeoverPacket(ctx, rows, control)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(struct {
		Children          []childState      `json:"delegated_task_statuses"`
		Deliveries        []childDelivery   `json:"ready_child_deliveries,omitempty"`
		OmittedDeliveries []string          `json:"omitted_delivery_task_ids,omitempty"`
		Takeovers         []leaderTakeover  `json:"leader_takeover_tasks,omitempty"`
		OmittedTakeovers  []string          `json:"omitted_takeover_task_ids,omitempty"`
		Control           *core.TaskControl `json:"task_control,omitempty"`
	}{children, deliveries, omitted, takeovers, omittedTakeovers, control})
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
		Team         []teamMember           `json:"team_directory,omitempty"`
		ReviewGate   string                 `json:"review_gate_member_id,omitempty"`
		Instructions *[]instructionSnapshot `json:"project_instruction_snapshots,omitempty"`
		TaskID       string                 `json:"task_id"`
		InputVersion int                    `json:"input_version"`
		ParentTaskID string                 `json:"parent_task_id,omitempty"`
		Assignment   *assignmentContext     `json:"assignment"`
		Dependencies []dependencyOutcome    `json:"dependency_deliveries"`
		Handoff      *core.HandoffContract  `json:"upstream_handoff"`
		Control      *core.TaskControl      `json:"task_control,omitempty"`
	}{TaskID: task.ID, ParentTaskID: task.ParentID, InputVersion: task.InputVersion, Assignment: prompt.assignment, Dependencies: prompt.dependencies, Handoff: task.InputHandoff, Control: control}
	if len(team) > 0 && teamSHA != marker.TeamSHA {
		update.Team, update.ReviewGate = team, reviewGate // membership changed since the session began
	}
	if rulesSHA != marker.RulesSHA {
		instructions := prompt.instructions
		if instructions == nil {
			instructions = []instructionSnapshot{}
		}
		update.Instructions = &instructions // non-nil empty slice must serialize as []
	}
	data, _ := json.Marshal(update)
	instruction := newTurnInstruction
	if task.ParentID != "" {
		instruction = memberTurnInstruction
	}
	return instruction + "\n\nTask-local update (JSON):\n" + string(data) + "\n\n" + fmt.Sprintf("Task goal: %s\n%s\n", task.Title, task.Description)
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
