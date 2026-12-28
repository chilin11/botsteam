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

// Root chats retain private conversation history. Members retain one history per
// work item, Bot and model. Only an explicit, same-scope Leader continuation can
// inherit a work item; an ordinary new request never does. Idle and concurrent
// assignments still roll over or use task-private history.

type sessionKind int

const (
	sessionNone      sessionKind = iota
	sessionFresh                 // first turn: full task context
	sessionNewTurn               // continuing chat: only the new request
	sessionDelegated             // same Leader task after delegation: only deliveries
)

type sessionPlan struct {
	privateEpoch  int64
	dir, id, file string
	kind          sessionKind
	taskScope     bool // removed when the task ends
	marker        sessionMarker
	reason        string
	workItemID    string
	remote        bool
	release       func() // held through Pi teardown and event drain
}

// Delivery cursors are committed only after a settled turn, not prompt acceptance.
type sessionMarker struct {
	PiWitness           *piWitness        `json:"pi_turn_witness,omitempty"`
	PrivateEpoch        int64             `json:"private_memory_epoch,omitempty"`
	TaskID              string            `json:"task_id"`
	WorkItem            string            `json:"work_item,omitempty"` // member work item (Leader turn or retry chain) of TaskID
	SessionID           string            `json:"session_id,omitempty"`
	ACPSessionID        string            `json:"acp_session_id,omitempty"` // native history that actually received this turn
	ACPCompactedSession string            `json:"acp_compacted_session,omitempty"`
	ACPCompactedTotal   int               `json:"acp_compacted_total,omitempty"`
	TeamSHA             string            `json:"team_sha,omitempty"`
	ConfigKey           string            `json:"config_key,omitempty"`
	RulesSHA            string            `json:"rules_sha,omitempty"`
	Workflows           bool              `json:"workflows,omitempty"`         // a saved_workflows catalog is in this session
	SkillsSHA           string            `json:"skills_sha,omitempty"`        // catalog of visible custom skills this session saw
	WorkspaceMissing    bool              `json:"workspace_missing,omitempty"` // the session was last told its folder is missing
	Deliveries          map[string]string `json:"deliveries,omitempty"`
	Memory              *memoryCheckpoint `json:"memory,omitempty"` // reference delivery only, never content
	UpdatedAt           string            `json:"updated_at"`
}

const markerFile = "botsteam-turn.json"

// nextSessionMarker records what this turn's prompt actually carried. A resume
// prompt carries deliveries only, so it keeps the team/rules/workflow state the
// session already saw and the next new turn resends any change.
func nextSessionMarker(t *core.Task, plan sessionPlan, teamSHA, rulesSHA, configKey string, workflows bool) sessionMarker {
	next := sessionMarker{PrivateEpoch: plan.privateEpoch, TaskID: t.ID, WorkItem: plan.workItemID, TeamSHA: teamSHA, RulesSHA: rulesSHA, ConfigKey: configKey, Workflows: workflows}
	if plan.kind != sessionFresh && plan.marker.Memory != nil {
		cp := cloneMemoryCheckpoint(*plan.marker.Memory)
		next.Memory = &cp
	}
	if plan.kind != sessionFresh && plan.marker.TaskID == t.ID {
		next.Deliveries = plan.marker.Deliveries
	}
	if plan.kind == sessionDelegated {
		next.TeamSHA, next.RulesSHA, next.Workflows = plan.marker.TeamSHA, plan.marker.RulesSHA, plan.marker.Workflows
	}
	return next
}

// sessionRetention bounds idle member/legacy caches, never a root chat's history.
var sessionRetention = 7 * 24 * time.Hour

// Rework of the SAME work item may continue for an hour: its own unfinished
// changes matter more than the cache. A later assignment in the conversation
// continues only while the provider cache is still warm (cache_window.go).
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
	return e.planSessionForWorkspace(ctx, t, emp, false)
}

// SSH agent history now lives locally. A distinct namespace prevents reusing a
// checkpoint whose JSONL lived on the remote host. Old history is never deleted.
func (e *Engine) planLocalSSHSession(ctx context.Context, t *core.Task, emp *core.Employee) sessionPlan {
	return e.planSessionNamespace(ctx, t, emp, false, "ssh-")
}

func (e *Engine) planSessionForWorkspace(ctx context.Context, t *core.Task, emp *core.Employee, remote bool) sessionPlan {
	return e.planSessionNamespace(ctx, t, emp, remote, "")
}

func (e *Engine) planSessionNamespace(ctx context.Context, t *core.Task, emp *core.Employee, remote bool, namespace string) sessionPlan {
	load := func(key string, scope bool) sessionPlan { return e.loadPlan(namespace+key, scope, t, remote) }
	if e.opts.SessionDir == "" || emp == nil || t.Kind != "" || !safeSessionName(t.ID) {
		return sessionPlan{reason: "task_isolated", workItemID: t.ID, remote: remote}
	}
	if t.ReadOnly {
		return sessionPlan{kind: sessionFresh, reason: "read_only_isolated", workItemID: t.ID, remote: remote}
	}
	leaderTurn := emp.Role == "leader" && t.Mode == core.ModeLeader
	var system string
	if acpCoordinatorTask(t, emp) {
		system = acpCoordinatorSystem(emp, remote || namespace == "ssh-")
	} else if emp.IsACPEmployee() {
		system = acpRunSystem(emp, remote || namespace == "ssh-")
	} else {
		system = systemPrompt(emp, leaderTurn && core.AllowsToolCapability(emp.ToolCapabilities, "planning"))
	}
	key, taskScope, isolation := "", false, ""
	workItemID := t.ID
	var release func()
	switch {
	case t.ParentID != "":
		workItemID = e.memberWorkItem(ctx, t)
		// One session per conversation and Bot configuration, like a teammate who
		// remembers this chat; whether to continue it is decided below.
		key = "w-" + shortHash(t.ProjectID, memberConversationScope(t), emp.ID, emp.ProviderID, emp.ModelID, system)
		dir := filepath.Join(e.opts.SessionDir, namespace+key)
		if _, busy := e.workerSessions.LoadOrStore(dir, t.ID); busy {
			key, taskScope, isolation = "t-"+t.ID, true, "concurrent_assignment"
		} else {
			release = func() { e.workerSessions.CompareAndDelete(dir, t.ID) }
		}
	case t.Channel == core.ChannelDirect:
		p, err := e.store.GetProject(ctx, t.ProjectID)
		if err != nil {
			return sessionPlan{reason: "checkpoint_missing", workItemID: workItemID, remote: remote}
		}
		key = directSessionKey(p, t.ProjectID, emp.ID)
	case t.ConversationID != "":
		key = conversationSessionKey(t.ConversationID, emp.ID)
	case leaderTurn:
		key, taskScope = "t-"+t.ID, true
	default:
		return sessionPlan{reason: "task_isolated", workItemID: workItemID, remote: remote}
	}
	plan := load(key, taskScope)
	configKey := runCacheKey(emp, system, t, remote || namespace == "ssh-")
	if key != "t-"+t.ID {
		private := load("t-"+t.ID, true)
		// A root task's private history belongs to its Bot; model/system changes
		// continue it. Member work items stay bound to their exact configuration.
		if private.kind == sessionDelegated && (t.ParentID == "" || private.marker.ConfigKey == configKey && !private.memberExpired(time.Now())) {
			// A yielded private task must not switch into another turn's chat
			// history merely because that earlier turn has just completed.
			if release != nil {
				release()
			}
			release, isolation = nil, ""
			plan = private
		}
	}
	if plan.kind == sessionNewTurn && plan.marker.TaskID != "" {
		if prev, err := e.store.GetTask(ctx, plan.marker.TaskID); err != nil || (prev != nil && !store.Terminal(prev.Status)) {
			plan = load("t-"+t.ID, true)
			isolation = "previous_turn_active"
		}
	}
	if t.ParentID != "" && plan.taskScope && plan.marker.ConfigKey != "" && plan.marker.ConfigKey != configKey {
		plan.id, plan.file, plan.kind, plan.marker = core.NewID("bt"), "", sessionFresh, sessionMarker{}
		plan.reason, isolation = "configuration_changed", ""
	}
	if t.ParentID != "" && plan.marker.TaskID != "" && !plan.taskScope {
		now := time.Now()
		if plan.marker.WorkItem != workItemID && plan.marker.TaskID != t.ID {
			if window := e.cacheWindows.window(cacheModelKey(emp), now); plan.idleFor(now) >= window {
				plan.id, plan.file, plan.kind, plan.marker = core.NewID("bt"), "", sessionFresh, sessionMarker{}
				plan.reason = "cache_cold"
			} else {
				plan.reason = "cache_warm"
			}
		} else if plan.memberExpired(now) {
			plan.id, plan.file, plan.kind, plan.marker = core.NewID("bt"), "", sessionFresh, sessionMarker{}
			plan.reason = "member_idle"
		}
	} else if t.ParentID != "" && plan.marker.TaskID != "" && plan.memberExpired(time.Now()) {
		plan.id, plan.file, plan.kind, plan.marker = core.NewID("bt"), "", sessionFresh, sessionMarker{}
		plan.reason = "member_idle"
	}
	if t.ParentID != "" && workItemID != t.ParentID && plan.kind == sessionNewTurn {
		plan.reason = "explicit_continuation"
	}
	if isolation != "" {
		plan.reason = isolation
	}
	// With no trusted checkpoint, never accidentally open orphaned remote history.
	if remote && plan.kind == sessionFresh {
		plan.id = core.NewID("bt")
	}
	plan.workItemID, plan.remote, plan.release = workItemID, remote, release
	return plan
}

func (e *Engine) loadPlan(key string, taskScope bool, t *core.Task, remote bool) sessionPlan {
	plan := sessionPlan{dir: filepath.Join(e.opts.SessionDir, key), id: "bt-" + key, kind: sessionFresh, taskScope: taskScope, reason: "first_turn"}
	entries, err := os.ReadDir(plan.dir)
	if err != nil {
		return plan
	}
	if raw, err := os.ReadFile(filepath.Join(plan.dir, markerFile)); err == nil {
		if json.Unmarshal(raw, &plan.marker) != nil {
			plan.marker = sessionMarker{}
			plan.reason = "checkpoint_missing"
		}
	}
	if plan.marker.SessionID != "" {
		if !safeSessionName(plan.marker.SessionID) {
			plan.id, plan.marker, plan.reason = core.NewID("bt"), sessionMarker{}, "checkpoint_missing"
			return plan
		}
		plan.id = plan.marker.SessionID
	}
	// A remote checkpoint selects a candidate; the helper must verify the exact
	// selected JSONL before Pi starts. No local history is required or trusted.
	if remote {
		if plan.marker.TaskID == "" || plan.marker.SessionID == "" || !safeSessionName(plan.marker.TaskID) {
			plan.marker, plan.reason = sessionMarker{}, "checkpoint_missing"
			return plan
		}
	} else {
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
				continue
			}
			if plan.marker.SessionID != "" && !strings.HasSuffix(entry.Name(), "_"+plan.id+".jsonl") {
				continue
			}
			plan.file = filepath.Join(plan.dir, entry.Name())
		}
		if plan.file == "" {
			if plan.marker.TaskID != "" {
				plan.id, plan.marker, plan.reason = core.NewID("bt"), sessionMarker{}, "history_missing"
			}
			return plan
		}
		if plan.marker.TaskID == "" {
			plan.id, plan.file, plan.reason = core.NewID("bt"), "", "uncheckpointed"
			return plan
		}
		// A crash/failed checkpoint may leave newer Pi history. Reference delivery
		// is then uncertain even when the old marker itself is valid JSON.
		if plan.marker.Memory != nil {
			stamp, parseErr := time.Parse(time.RFC3339Nano, plan.marker.UpdatedAt)
			info, statErr := os.Stat(plan.file)
			if parseErr != nil || statErr != nil || info.ModTime().After(stamp) {
				cp := cloneMemoryCheckpoint(*plan.marker.Memory)
				cp.Refresh, cp.Overflow = true, true
				plan.marker.Memory = &cp
			}
		}
	}
	plan.kind, plan.reason = sessionNewTurn, "same_conversation"
	if plan.marker.TaskID == t.ID {
		plan.kind, plan.reason = sessionDelegated, "same_task"
	}
	return plan
}

// lastUsed is when the session last changed: its checkpoint or later history.
func (p sessionPlan) lastUsed() (time.Time, bool) {
	lastUsed, err := time.Parse(time.RFC3339Nano, p.marker.UpdatedAt)
	if err != nil {
		return time.Time{}, false // unknown age is not evidence of a warm cache
	}
	if p.file != "" {
		info, err := os.Stat(p.file)
		if err != nil {
			return time.Time{}, false
		}
		if info.ModTime().After(lastUsed) {
			lastUsed = info.ModTime()
		}
	}
	return lastUsed, true
}

// idleFor is the session's age; unknown or future timestamps count as forever.
func (p sessionPlan) idleFor(now time.Time) time.Duration {
	at, ok := p.lastUsed()
	if !ok || at.After(now) {
		return 1<<63 - 1
	}
	return now.Sub(at)
}

func (p sessionPlan) memberExpired(now time.Time) bool {
	return p.idleFor(now) >= memberSessionIdleLimit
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
	if err := piruntime.EnsureSessionDirectory(p.dir); err != nil {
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

// pruneSessions runs at startup: finished task-private and idle member caches
// are removed. Root chat history survives Stop and arbitrary idle periods.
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
		chatName := strings.TrimPrefix(name, "ssh-")
		if strings.HasPrefix(chatName, "c-") || strings.HasPrefix(chatName, "d-") {
			continue // a conversation is durable history, not an expiring cache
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
	if prompt.workflows != nil { // absent catalogs keep existing session hashes unchanged
		w, _ := json.Marshal(prompt.workflows)
		t = append(t, w...)
	}
	r, _ := json.Marshal(prompt.instructions)
	return shortHash(string(t)), shortHash(string(r))
}

// A prior turn's valid checkpoint cannot stand in for this task after dispatch.
func (e *Engine) preparePiLeaderResume(ctx context.Context, plan *sessionPlan, taskID string, firstAttempt bool) error {
	if plan.kind == sessionNewTurn {
		reentry := !firstAttempt
		if !reentry {
			var err error
			reentry, err = e.store.PiLeaderReentry(ctx, taskID)
			if err != nil {
				return err
			}
		}
		if reentry {
			plan.coldPiSession()
		}
	}
	plan.confirmPiResume(taskID)
	return nil
}

// A checkpoint alone is not history. Never send just a delegation update
// to a missing, mismatched or header-only Pi session.
func (plan *sessionPlan) confirmPiResume(taskID string) {
	if plan.kind != sessionDelegated {
		return
	}
	if plan.marker.TaskID == taskID && plan.marker.SessionID == plan.id && plan.id != "" && plan.hasPiHistory() {
		return
	}
	plan.coldPiSession()
}

// resumePromptSince is the only new input of a resumed Leader session: child
// statuses and bounded deliveries, without repeating the original task context.
// A nil cursor treats every finished child as unseen.
func (e *Engine) resumePromptSince(ctx context.Context, task *core.Task, cursor map[string]string) (string, map[string]string, error) {
	return e.resumeWithReads(ctx, task, cursor, "")
}

func (e *Engine) resumeWithReads(ctx context.Context, task *core.Task, cursor map[string]string, readRoot string) (string, map[string]string, error) {
	rows, err := e.store.ResumeChildren(ctx, task.ID, cursor)
	if err != nil {
		return "", nil, err
	}
	deliveries, omitted, next := readyDeliveriesSince(rows, cursor)
	children, err := e.deliveryStates(ctx, task, rows, cursor, next)
	if err != nil {
		return "", nil, err
	}
	return e.renderResume(ctx, task, rows, children, deliveries, omitted, next, readRoot)
}
func (e *Engine) renderResume(ctx context.Context, task *core.Task, rows []core.Task, children []childState, deliveries []childDelivery, omitted []string, next map[string]string, readRoot string) (string, map[string]string, error) {
	control, err := e.store.TaskControl(ctx, task.ID)
	if err != nil {
		return "", nil, err
	}
	takeovers, omittedTakeovers, err := e.takeoverPacket(ctx, rows, control)
	if err != nil {
		return "", nil, err
	}
	// The matching session already saw these titles. Keep IDs, owners and
	// evidence scope; never abbreviate review, changed or controlled work.
	for i, st := range children {
		if st.PriorDelivery == "reuse_if_still_applicable" && st.Verdict == "" && st.Control == nil && st.Applicability == "" {
			children[i].Title = ""
		}
	}
	data, err := json.Marshal(struct {
		Children          []childState      `json:"delegated_task_statuses"`
		Deliveries        []childDelivery   `json:"ready_child_deliveries,omitempty"`
		OmittedDeliveries []string          `json:"omitted_delivery_task_ids,omitempty"`
		Takeovers         []leaderTakeover  `json:"leader_takeover_tasks,omitempty"`
		OmittedTakeovers  []string          `json:"omitted_takeover_task_ids,omitempty"`
		Control           *core.TaskControl `json:"task_control,omitempty"`
		*leaderReadHint
	}{children, deliveries, omitted, takeovers, omittedTakeovers, control, leaderReadBatch(readRoot, children, deliveries)})
	if err != nil {
		return "", nil, err
	}
	return resumeInstruction + "\n\nDelegation update (JSON):\n" + string(data) + "\n", next, nil
}

// newTurnPrompt continues a chat session with only what is new: the request and
// its task identity, plus team directory / project rules only when they changed.
func newTurnPrompt(task *core.Task, prompt promptPayload, team []teamMember, reviewGate string, control *core.TaskControl, marker sessionMarker) string {
	teamSHA, rulesSHA := contextHashes(prompt, team)
	update := struct {
		Team               []teamMember           `json:"team_directory,omitempty"`
		ReviewGate         string                 `json:"review_gate_member_id,omitempty"`
		Workflows          *workflowCatalog       `json:"saved_workflows,omitempty"`
		Instructions       *[]instructionSnapshot `json:"project_instruction_snapshots,omitempty"`
		BatchSharedContext string                 `json:"batch_shared_context,omitempty"`
		TaskID             string                 `json:"task_id"`
		InputVersion       int                    `json:"input_version"`
		ParentTaskID       string                 `json:"parent_task_id,omitempty"`
		DeliveryOffset     int                    `json:"delivery_offset_v1,omitempty"`
		OwnedPaths         []string               `json:"owned_paths,omitempty"`
		ParallelSiblings   []siblingScope         `json:"parallel_siblings,omitempty"`
		Assignment         *assignmentContext     `json:"assignment"`
		Handoff            *core.HandoffContract  `json:"upstream_handoff"`
		Control            *core.TaskControl      `json:"task_control,omitempty"`
		Workspace          string                 `json:"workspace_status,omitempty"`
		Skills             *[]store.SkillMetadata `json:"available_skills,omitempty"`
		SkillsNote         string                 `json:"available_skills_note,omitempty"`
		Invoked            *invokedSkill          `json:"invoked_skill,omitempty"`
		*leaderReadHint
	}{BatchSharedContext: prompt.batchSharedContext, TaskID: task.ID, ParentTaskID: task.ParentID, InputVersion: task.InputVersion, OwnedPaths: prompt.ownedPaths, ParallelSiblings: prompt.parallelSiblings, Assignment: prompt.assignment, Handoff: task.InputHandoff, Control: control}
	update.DeliveryOffset = deliveryOffset(task, prompt.dependencies)
	update.leaderReadHint = prompt.dispatchHint
	if len(team) > 0 && teamSHA != marker.TeamSHA {
		update.Team, update.ReviewGate, update.Workflows = team, reviewGate, prompt.workflows // membership or workflows changed
		if prompt.workflows == nil && marker.Workflows {
			update.Workflows = &workflowCatalog{Note: workflowCatalogNote, Workflows: []workflowCard{}} // all removed: revoke the earlier list
		}
	}
	update.Invoked = prompt.skills.invoked
	if prompt.skills.sha != marker.SkillsSHA {
		catalog := prompt.skills.catalog
		if catalog == nil {
			catalog = []store.SkillMetadata{} // all removed: revoke the earlier list
		}
		update.Skills, update.SkillsNote = &catalog, prompt.skills.note
		if len(catalog) == 0 {
			update.SkillsNote = "No custom skills are available any more; do not use previously listed ones."
		}
	}
	if prompt.workspaceMissing != "" {
		update.Workspace = missingWorkspaceNote(prompt.workspaceMissing)
	} else if marker.WorkspaceMissing {
		update.Workspace = "The project directory is available again; workspace tools work normally in this run."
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
	return instruction + "\n\nTask-local update (JSON):\n" + string(data) + "\n\n" + assignmentBrief(task, prompt.dependencies)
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
